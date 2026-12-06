package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/emoji"
	"github.com/myronsi/messenger-back/internal/events"
	"github.com/myronsi/messenger-back/internal/ids"
	"github.com/myronsi/messenger-back/internal/linkpreview"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/elastic"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/redis"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

// Group is the consumer group of the indexer on the message and chat streams.
const Group = "search-indexer"

// Doc is a message as the index holds it.
type Doc struct {
	MessageID string    `json:"message_id"`
	ChatID    string    `json:"chat_id"`
	SenderID  string    `json:"sender_id,omitempty"`
	Type      string    `json:"type"`
	Content   string    `json:"content,omitempty"`
	FileName  string    `json:"file_name,omitempty"`
	Kinds     []string  `json:"media_kinds,omitempty"`
	HasLink   bool      `json:"has_link,omitempty"`
	HiddenFor []string  `json:"hidden_for,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	RootID    string    `json:"thread_root_id,omitempty"`
}

// Messages is what the indexer and the searcher read from the message store.
type Messages interface {
	Get(ctx context.Context, chatID, messageID int64) (scylla.Message, error)
	GetMany(ctx context.Context, chatID int64, messageIDs []int64) (map[int64]scylla.Message, error)
	Page(ctx context.Context, q scylla.PageQuery) (scylla.Page, error)
	Lanes(ctx context.Context, chatID int64) ([]int64, error)
	DeletedForMe(ctx context.Context, chatID int64) (map[int64][]int64, error)
	Hidden(ctx context.Context, userID, chatID, messageID int64) (bool, error)
	HiddenOf(ctx context.Context, userID, chatID int64, messageIDs []int64) (map[int64]bool, error)
}

// Attachments names the files of messages.
type Attachments interface {
	Get(ctx context.Context, id uuid.UUID) (postgres.Attachment, error)
}

// eventTimeout bounds the Elasticsearch work of one event, so a hung connection cannot stall the consumer.
const eventTimeout = 30 * time.Second

// rebuildCheck is how long an indexer trusts its knowledge of whether a rebuild runs; a rebuild waits
// rebuildSettle (longer) before it copies, so every indexer writes to the new index too by then.
const (
	rebuildCheck  = 10 * time.Second
	rebuildSettle = 15 * time.Second
)

// Indexer keeps the index in step with the messages.
type Indexer struct {
	ix    *Index
	msgs  Messages
	files Attachments
	log   *slog.Logger

	mu        sync.Mutex
	rebuild   bool // the rebuild alias exists: writes go there too
	checkedAt time.Time
	// settle is rebuildSettle, shorter in tests.
	settle    time.Duration
	deletions ChatDeletions
	polls     Polls
	grace     time.Duration
	now       func() time.Time
}

type Polls interface {
	Polls(ctx context.Context, messageIDs []int64) (map[int64]postgres.Poll, error)
}

func (in *Indexer) WithPolls(p Polls) *Indexer {
	in.polls = p
	return in
}

type ChatDeletions interface {
	SearchDropped(ctx context.Context, chatID int64) error
}

func (in *Indexer) WithDeletions(d ChatDeletions) *Indexer {
	in.deletions = d
	return in
}

// NewIndexer returns the indexer.
func NewIndexer(ix *Index, msgs Messages, files Attachments, log *slog.Logger) *Indexer {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Indexer{ix: ix, msgs: msgs, files: files, log: log, settle: rebuildSettle, now: time.Now}
}

func (in *Indexer) WithGrace(d time.Duration) *Indexer {
	in.grace = d
	return in
}

// WithSettle changes how long a rebuild waits for the other indexers to notice it (tests, or a single worker).
func (in *Indexer) WithSettle(d time.Duration) *Indexer {
	in.settle = d
	return in
}

func id(n int64) string { return strconv.FormatInt(n, 10) }

// indexable reports whether a message belongs in the index: stored, not deleted, with something to find.
func indexable(m scylla.Message) bool {
	return !m.Deleted && m.Envelope == nil && m.Type != scylla.TypeSystem && m.Type != scylla.TypeContact && (m.Content != nil || m.AttachmentID != nil)
}

func (in *Indexer) kindText(ctx context.Context, m scylla.Message) (string, bool) {
	switch m.Type {
	case scylla.TypeLocation:
		if l, ok := messages.ParseLocation(m); ok && l.Title != nil {
			return *l.Title, true
		}
		return "", true
	case scylla.TypePoll:
		if in.polls == nil {
			return "", false
		}
		found, err := in.polls.Polls(ctx, []int64{m.ID})
		if err != nil {
			in.log.WarnContext(ctx, "index poll", "error", err, "message_id", m.ID)
			return "", false
		}
		p, ok := found[m.ID]
		if !ok {
			return "", false
		}
		return strings.Join(append([]string{p.Question}, p.Options...), "\n"), true
	}
	return "", false
}

// doc builds the document of a message (hidden_for is set by the caller when it knows it).
func (in *Indexer) doc(ctx context.Context, m scylla.Message) Doc {
	d := Doc{MessageID: id(m.ID), ChatID: id(m.ChatID), Type: m.Type, CreatedAt: m.CreatedAt.UTC()}
	if m.SenderID != nil {
		d.SenderID = id(*m.SenderID)
	}
	if m.ThreadRootID != nil {
		d.RootID = id(*m.ThreadRootID)
	}
	if text, ok := in.kindText(ctx, m); ok {
		d.Content = emoji.Plain(text)
	} else if m.Content != nil {
		d.Content = emoji.Plain(*m.Content)
		d.HasLink = m.Type != scylla.TypePoll && m.Type != scylla.TypeLocation && len(linkpreview.FindURLs(*m.Content, 1)) > 0
	}
	if m.AttachmentID != nil {
		if a, err := in.files.Get(ctx, uuid.UUID(*m.AttachmentID)); err == nil {
			d.FileName = a.Filename
		}
	}
	for _, attachmentID := range m.AttachmentIDs() {
		if a, err := in.files.Get(ctx, uuid.UUID(attachmentID)); err == nil && !slices.Contains(d.Kinds, a.Kind) {
			d.Kinds = append(d.Kinds, a.Kind)
		}
	}
	return d
}

// targets are the aliases an event is written through: the live one and, while a rebuild runs, the new index.
func (in *Indexer) targets(ctx context.Context) []string {
	in.mu.Lock()
	fresh := time.Since(in.checkedAt) < rebuildCheck
	rebuilding := in.rebuild
	in.mu.Unlock()
	if !fresh {
		var out map[string]json.RawMessage
		err := in.ix.es.Do(ctx, "GET", "/_alias/"+in.ix.rebuildAlias(), nil, &out)
		rebuilding = err == nil && len(out) > 0
		if err == nil || errors.Is(err, elastic.ErrNotFound) {
			in.mu.Lock()
			in.rebuild, in.checkedAt = rebuilding, time.Now()
			in.mu.Unlock()
		}
	}
	if rebuilding {
		return []string{in.ix.alias, in.ix.rebuildAlias()}
	}
	return []string{in.ix.alias}
}

// Handle is the consumer's handler for events:messages and events:chats.
func (in *Indexer) Handle(ctx context.Context, entry redis.Entry) error {
	e, err := events.Parse(entry.Fields)
	if errors.Is(err, events.ErrMalformed) {
		in.log.WarnContext(ctx, "skipping malformed event", "entry", entry.ID)
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, eventTimeout)
	defer cancel()
	for _, target := range in.targets(ctx) {
		var err error
		switch e.Type {
		case events.MessageCreated, events.MessageEdited:
			err = in.refresh(ctx, target, e.ChatID, e.MessageID)
		case events.MessageDeleted:
			err = in.delete(ctx, target, e.MessageID)
		case events.MessageHidden:
			err = in.hide(ctx, target, e.MessageID, e.UserID)
		case events.ChatDeleted, events.EncryptionEnabled:
			err = in.dropChat(ctx, target, e.ChatID)
		case events.HistoryCleared:
			err = in.dropHistory(ctx, target, e.ChatID, e.MessageID)
		case events.HistoryImported:
			err = in.indexRange(ctx, target, e.ChatID, e.MessageID, e.UpTo)
		case events.ImportRemoved:
			err = in.dropRange(ctx, target, e.ChatID, e.MessageID, e.UpTo)
		}
		if err != nil {
			return err
		}
	}
	if e.Type == events.EncryptionEnabled && e.ChatID != 0 {
		if wait := e.At.Add(in.grace).Sub(in.now()); wait > 0 {
			return redis.RetryLater{After: wait}
		}
		return nil
	}
	if e.Type == events.ChatDeleted && e.ChatID != 0 && in.deletions != nil {
		return in.deletions.SearchDropped(ctx, e.ChatID)
	}
	return nil
}

// Writes go through aliases with require_alias, so a missing alias is an error instead of an index that
// Elasticsearch creates on its own with a guessed mapping.

// refresh writes the message's current state. The text and file are replaced; hidden_for is kept, so an
// edit does not bring a message back for users who deleted it for themselves.
func (in *Indexer) refresh(ctx context.Context, target string, chatID, messageID int64) error {
	m, err := in.msgs.Get(ctx, chatID, messageID)
	if errors.Is(err, scylla.ErrNotFound) {
		return in.delete(ctx, target, messageID) // gone (the chat was deleted meanwhile)
	}
	if err != nil {
		return err
	}
	if !indexable(m) {
		return in.delete(ctx, target, messageID)
	}
	d := in.doc(ctx, m)
	return in.ix.es.Do(ctx, "POST", "/"+target+"/_update/"+d.MessageID+"?retry_on_conflict=3&require_alias=true",
		map[string]any{"doc": d, "doc_as_upsert": true}, nil)
}

func (in *Indexer) delete(ctx context.Context, target string, messageID int64) error {
	err := in.ix.es.Do(ctx, "DELETE", "/"+target+"/_doc/"+id(messageID), nil, nil)
	if errors.Is(err, elastic.ErrNotFound) {
		return nil
	}
	return err
}

// hideScript adds params.u to hidden_for.
const hideScript = "if (ctx._source.hidden_for == null) { ctx._source.hidden_for = [params.u] } else if (!ctx._source.hidden_for.contains(params.u)) { ctx._source.hidden_for.add(params.u) }"

// hide adds the user to the message's hidden_for. When the document does not exist yet (its created event is
// still to come), a stub with only hidden_for is written, which the created event then fills; a stub has no
// chat_id, so no search ever matches it.
func (in *Indexer) hide(ctx context.Context, target string, messageID, userID int64) error {
	if userID == 0 {
		return nil
	}
	u := id(userID)
	return in.ix.es.Do(ctx, "POST", "/"+target+"/_update/"+id(messageID)+"?retry_on_conflict=3&require_alias=true", map[string]any{
		"script": map[string]any{"lang": "painless", "source": hideScript, "params": map[string]any{"u": u}},
		"upsert": map[string]any{"message_id": id(messageID), "hidden_for": []string{u}},
	}, nil)
}

func (in *Indexer) dropChat(ctx context.Context, target string, chatID int64) error {
	if err := in.ix.es.Do(ctx, "POST", "/"+target+"/_refresh", nil, nil); err != nil && !errors.Is(err, elastic.ErrNotFound) {
		return err
	}
	err := in.ix.es.Do(ctx, "POST", "/"+target+"/_delete_by_query?conflicts=proceed&refresh=false",
		map[string]any{"query": map[string]any{"term": map[string]any{"chat_id": id(chatID)}}}, nil)
	if errors.Is(err, elastic.ErrNotFound) {
		return nil
	}
	return err
}

func (in *Indexer) dropHistory(ctx context.Context, target string, chatID, upTo int64) error {
	if chatID == 0 || upTo == 0 {
		return nil
	}
	query := map[string]any{"bool": map[string]any{"filter": []any{
		map[string]any{"term": map[string]any{"chat_id": id(chatID)}},
		map[string]any{"range": map[string]any{"created_at": map[string]any{"lt": ids.Time(upTo).UTC()}}},
	}}}
	err := in.ix.es.Do(ctx, "POST", "/"+target+"/_delete_by_query?conflicts=proceed&refresh=false", map[string]any{"query": query}, nil)
	if err != nil && !errors.Is(err, elastic.ErrNotFound) {
		return err
	}
	return in.delete(ctx, target, upTo)
}

// mergeScript writes a document from the message store but keeps the users already in hidden_for: a hide
// that the stream applied a moment before the copy must not be undone by the copy's older snapshot.
const mergeScript = "def h = ctx._source.hidden_for; ctx._source.putAll(params.d); if (h != null) { for (def u : h) { if (!ctx._source.hidden_for.contains(u)) { ctx._source.hidden_for.add(u) } } }"

// bulk merges documents and removes ids in the named index (or alias) in one request.
func (in *Indexer) bulk(ctx context.Context, index string, docs []Doc, deletes []string) error {
	if len(docs) == 0 && len(deletes) == 0 {
		return nil
	}
	viaAlias := index == in.ix.alias || index == in.ix.rebuildAlias()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, d := range docs {
		meta := map[string]any{"_index": index, "_id": d.MessageID, "retry_on_conflict": 3}
		if viaAlias {
			meta["require_alias"] = true
		}
		hidden := d.HiddenFor
		if hidden == nil {
			hidden = []string{}
		}
		kinds := d.Kinds
		if kinds == nil {
			kinds = []string{}
		}
		params := map[string]any{
			"message_id": d.MessageID, "chat_id": d.ChatID, "sender_id": d.SenderID, "type": d.Type,
			"content": d.Content, "file_name": d.FileName, "hidden_for": hidden, "created_at": d.CreatedAt,
			"media_kinds": kinds, "has_link": d.HasLink,
		}
		_ = enc.Encode(map[string]any{"update": meta})
		_ = enc.Encode(map[string]any{
			"script": map[string]any{"lang": "painless", "source": mergeScript, "params": map[string]any{"d": params}},
			"upsert": params,
		})
	}
	for _, del := range deletes {
		_ = enc.Encode(map[string]any{"delete": map[string]any{"_index": index, "_id": del}})
	}
	var res struct {
		Errors bool `json:"errors"`
		Items  []map[string]struct {
			Status int `json:"status"`
			Error  *struct {
				Type   string `json:"type"`
				Reason string `json:"reason"`
			} `json:"error"`
		} `json:"items"`
	}
	if err := in.ix.es.Do(ctx, "POST", "/_bulk", buf.Bytes(), &res); err != nil {
		return err
	}
	if !res.Errors {
		return nil
	}
	for _, item := range res.Items {
		for op, r := range item {
			if r.Error != nil && (op != "delete" || r.Status != 404) {
				return fmt.Errorf("search bulk %s: %s: %s", op, r.Error.Type, r.Error.Reason)
			}
		}
	}
	return nil
}

func (in *Indexer) dropRange(ctx context.Context, target string, chatID, from, to int64) error {
	if chatID == 0 || from == 0 || to < from {
		return nil
	}
	query := map[string]any{"bool": map[string]any{"filter": []any{
		map[string]any{"term": map[string]any{"chat_id": id(chatID)}},
		map[string]any{"range": map[string]any{"created_at": map[string]any{"gte": ids.Time(from).UTC(), "lte": ids.Time(to).UTC()}}},
	}}}
	err := in.ix.es.Do(ctx, "POST", "/"+target+"/_delete_by_query?conflicts=proceed&refresh=false", map[string]any{"query": query}, nil)
	if errors.Is(err, elastic.ErrNotFound) {
		return nil
	}
	return err
}

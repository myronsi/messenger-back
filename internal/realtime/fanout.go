package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/calls"
	"github.com/myronsi/messenger-back/internal/chats"
	"github.com/myronsi/messenger-back/internal/httpapi"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/redis"
	"github.com/myronsi/messenger-back/internal/store/scylla"
	"github.com/myronsi/messenger-back/internal/users"
)

// Frame kinds on the bus. A frame wraps the client-facing event with what the receiving gateway needs to
// decide whether to forward it.
const (
	kindEvent    = "event"
	kindRemoved  = "removed"  // the user left or was removed from the chat: stop delivering it
	kindPresence = "presence" // forwarded only when newer than the last change of that user
)

// frame is what travels on user:{id}. Event is the exact JSON sent to the client.
type frame struct {
	Kind    string          `json:"k"`
	ChatID  int64           `json:"c,omitempty"`
	Subject int64           `json:"s,omitempty"`
	Version int64           `json:"v,omitempty"`
	Session *uuid.UUID      `json:"x,omitempty"`
	Event   json.RawMessage `json:"e"`
}

// control is what travels on the broadcast channel.
type control struct {
	CloseSessions []uuid.UUID     `json:"close_sessions,omitempty"`
	Notice        json.RawMessage `json:"notice,omitempty"`
}

// Publisher is the bus as the fan-out uses it.
type Publisher interface {
	PublishEach(ctx context.Context, payloads map[int64][]byte) error
	Broadcast(ctx context.Context, payload []byte) error
}

// Store is the PostgreSQL side the fan-out reads.
type Store interface {
	Attachments() postgres.AttachmentRepository
	Stickers() postgres.StickerRepository
	Social() postgres.SocialRepository
	Users() postgres.UserRepository
	Polls() postgres.PollRepository
	Chats() postgres.ChatRepository
	ChannelStats() postgres.ChannelStatsRepository
	ChannelComments() postgres.ChannelCommentRepository
}

// Fanout renders events for every recipient and publishes them. It implements messages.Notifier and is
// how presence changes and membership removals reach clients.
type Fanout struct {
	bus      Publisher
	dir      *users.Directory
	store    Store
	members  func(ctx context.Context, chatID int64) ([]int64, error)
	reacts   func(ctx context.Context, chatID int64, ids []int64) (map[int64][]scylla.Reaction, error)
	replies  ReplyLookup
	online   func(ctx context.Context, userIDs ...int64) (map[int64]bool, error)
	threads  func(ctx context.Context, chatID, rootID int64) ([]int64, error)
	ids      messages.IDSource
	basePath string
	log      *slog.Logger
	metrics  FanoutMetrics
	stats    statsQueue
}

type statsKey struct {
	chatID int64
	rootID int64
}

type statsQueue struct {
	mu     sync.Mutex
	dirty  map[statsKey]map[int64]bool
	polls  map[int64]map[int64]bool
	sealed map[int64]map[int64]bool
}

var _ messages.Notifier = (*Fanout)(nil)

type ReplyLookup interface {
	Get(ctx context.Context, chatID, messageID int64) (scylla.Message, error)
	HiddenAmong(ctx context.Context, chatID, messageID int64, userIDs []int64) (map[int64]bool, error)
}

// FanoutDeps are the collaborators of the fan-out.
type FanoutDeps struct {
	Bus       Publisher
	Directory *users.Directory
	Store     Store
	// Members returns the members of a chat (cached).
	Members func(ctx context.Context, chatID int64) ([]int64, error)
	// Reactions loads the reactions of messages (for edit events).
	Reactions func(ctx context.Context, chatID int64, ids []int64) (map[int64][]scylla.Reaction, error)
	Replies   ReplyLookup
	Online    func(ctx context.Context, userIDs ...int64) (map[int64]bool, error)
	Threads   func(ctx context.Context, chatID, rootID int64) ([]int64, error)
	// IDs numbers the events (event_id).
	IDs      messages.IDSource
	BasePath string
	Log      *slog.Logger
	Metrics  FanoutMetrics
}

type FanoutMetrics interface {
	FanoutPublished(recipients int, d time.Duration)
	FanoutRendered(event string, d time.Duration)
}

type noFanoutMetrics struct{}

func (noFanoutMetrics) FanoutPublished(int, time.Duration)   {}
func (noFanoutMetrics) FanoutRendered(string, time.Duration) {}

// NewFanout returns the fan-out.
func NewFanout(d FanoutDeps) *Fanout {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.Metrics == nil {
		d.Metrics = noFanoutMetrics{}
	}
	return &Fanout{bus: d.Bus, dir: d.Directory, store: d.Store, members: d.Members, reacts: d.Reactions, replies: d.Replies, online: d.Online, threads: d.Threads, ids: d.IDs, basePath: d.BasePath, log: d.Log, metrics: d.Metrics}
}

// eventID numbers an event; without an id source (Redis lost the node lease) the event still goes out.
func (f *Fanout) eventID() string {
	if f.ids == nil {
		return "0"
	}
	id, err := f.ids.Next()
	if err != nil {
		return "0"
	}
	return idString(id)
}

func (f *Fanout) encode(typ string, chatID int64, data any, clientTempID string) (json.RawMessage, error) {
	ev := serverEvent{Type: typ, EventID: f.eventID(), ChatID: chatRef(chatID), Data: data}
	if clientTempID != "" {
		ev.ClientTempID = &clientTempID
	}
	return json.Marshal(ev)
}

func (f *Fanout) publish(ctx context.Context, frames map[int64]frame) {
	payloads := make(map[int64][]byte, len(frames))
	for uid, fr := range frames {
		b, err := json.Marshal(fr)
		if err != nil {
			f.log.ErrorContext(ctx, "encode frame", "error", err)
			return
		}
		payloads[uid] = b
	}
	// Delivery outlives the request that caused it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	start := time.Now()
	if err := f.bus.PublishEach(ctx, payloads); err != nil {
		f.log.WarnContext(ctx, "publish events", "error", err, "recipients", len(payloads))
	}
	f.metrics.FanoutPublished(len(payloads), time.Since(start))
}

// same sends one event to all recipients.
func (f *Fanout) same(ctx context.Context, typ string, chatID int64, data any, recipients []int64) {
	frames := make(map[int64]frame, len(recipients))
	for _, uid := range recipients {
		raw, err := f.encode(typ, chatID, data, "")
		if err != nil {
			f.log.ErrorContext(ctx, "encode event", "error", err, "type", typ)
			return
		}
		frames[uid] = frame{Kind: kindEvent, ChatID: chatID, Event: raw}
	}
	f.publish(ctx, frames)
}

// renderMessage renders m for every recipient: the sender as each of them may see them, and the attachment.
func (f *Fanout) renderMessage(ctx context.Context, m scylla.Message, recipients []int64, reactions []scylla.Reaction, clientTempID string) map[int64]httpapi.Message {
	var senders map[int64]users.View
	if m.SenderID != nil {
		var err error
		if senders, err = f.dir.ToViewers(ctx, *m.SenderID, recipients, false); err != nil {
			f.log.WarnContext(ctx, "render sender", "error", err)
			senders = nil
		}
	}
	var att *postgres.Attachment
	var album []postgres.Attachment
	for _, id := range m.AttachmentIDs() {
		a, err := f.store.Attachments().Get(ctx, uuid.UUID(id))
		if err == nil {
			if len(m.AlbumIDs) > 0 {
				album = append(album, a)
			} else {
				att = &a
			}
		} else if !errors.Is(err, postgres.ErrNotFound) {
			f.log.WarnContext(ctx, "render attachment", "error", err)
		}
	}
	drawings := f.drawings(ctx, m)
	sticker := f.sticker(ctx, m)
	replies := f.replyOrigins(ctx, m, recipients)
	var links map[int64]bool
	if m.Forwarded != nil && m.Forwarded.SenderID != nil {
		var err error
		if links, err = f.dir.ForwardLinkViewers(ctx, *m.Forwarded.SenderID, recipients); err != nil {
			f.log.WarnContext(ctx, "render forward link", "error", err)
		}
	}
	withKind := f.kindParts(ctx, m, recipients)
	out := make(map[int64]httpapi.Message, len(recipients))
	for _, uid := range recipients {
		parts := httpapi.MessageParts{Attachment: att, Album: album, Reactions: reactions, BasePath: f.basePath, Reply: replies[uid], Drawings: drawings, Sticker: sticker, ForwardLink: links[uid], Viewer: uid}
		withKind(uid, &parts)
		if m.SenderID != nil {
			v, ok := senders[uid]
			if !ok {
				// Without the directory the sender is at least identified.
				v = users.View{ID: *m.SenderID, Username: "unknown", DisplayName: "…"}
			}
			parts.Sender = &v
			if uid == *m.SenderID {
				parts.ClientTempID = clientTempID
			}
		}
		out[uid] = httpapi.PresentMessage(m, parts)
	}
	return out
}

func (f *Fanout) drawings(ctx context.Context, m scylla.Message) map[uuid.UUID][]byte {
	if len(m.AttachmentIDs()) == 0 {
		return nil
	}
	found, err := f.store.Attachments().Drawings(ctx, m.ChatID, []int64{m.ID})
	if err != nil {
		f.log.WarnContext(ctx, "render drawings", "error", err)
		return nil
	}
	return httpapi.GroupDrawings(found)[m.ID]
}

func (f *Fanout) replyOrigins(ctx context.Context, m scylla.Message, recipients []int64) map[int64]*httpapi.ReplyOrigin {
	if f.replies == nil || m.ReplyTo == nil || m.Deleted {
		return nil
	}
	o, err := f.replies.Get(ctx, m.ChatID, *m.ReplyTo)
	if err != nil {
		if !errors.Is(err, scylla.ErrNotFound) {
			f.log.WarnContext(ctx, "render reply", "error", err)
		}
		return nil
	}
	hidden, err := f.replies.HiddenAmong(ctx, m.ChatID, o.ID, recipients)
	if err != nil {
		f.log.WarnContext(ctx, "render reply", "error", err)
		return nil
	}
	var senders map[int64]users.View
	if o.SenderID != nil {
		if senders, err = f.dir.ToViewers(ctx, *o.SenderID, recipients, false); err != nil {
			f.log.WarnContext(ctx, "render reply sender", "error", err)
		}
	}
	var att *postgres.Attachment
	var drawing []byte
	if o.AttachmentID != nil && !o.Deleted {
		if a, err := f.store.Attachments().Get(ctx, uuid.UUID(*o.AttachmentID)); err == nil {
			att = &a
			drawing = f.drawings(ctx, o)[a.ID]
		}
	}
	out := make(map[int64]*httpapi.ReplyOrigin, len(recipients))
	for _, uid := range recipients {
		if hidden[uid] {
			continue
		}
		origin := &httpapi.ReplyOrigin{Message: o, Attachment: att, Drawing: drawing}
		if v, ok := senders[uid]; ok {
			origin.Sender = &v
		}
		out[uid] = origin
	}
	return out
}

func (f *Fanout) messageEvent(ctx context.Context, typ string, m scylla.Message, recipients []int64, reactions []scylla.Reaction, clientTempID string) {
	start := time.Now()
	rendered := f.renderMessage(ctx, m, recipients, reactions, clientTempID)
	f.metrics.FanoutRendered(typ, time.Since(start))
	frames := make(map[int64]frame, len(rendered))
	for uid, msg := range rendered {
		ctid := ""
		if msg.ClientTempId != nil {
			ctid = *msg.ClientTempId
		}
		raw, err := f.encode(typ, m.ChatID, map[string]any{"message": msg}, ctid)
		if err != nil {
			f.log.ErrorContext(ctx, "encode event", "error", err, "type", typ)
			return
		}
		frames[uid] = frame{Kind: kindEvent, ChatID: m.ChatID, Event: raw}
	}
	f.publish(ctx, frames)
}

// MessageCreated implements messages.Notifier.
func (f *Fanout) MessageCreated(ctx context.Context, m scylla.Message, recipients []int64, clientTempID string) {
	f.messageEvent(ctx, "message", m, recipients, nil, clientTempID)
}

const (
	onlineChunk = 1000
	stranger    = int64(0)
)

func (f *Fanout) onlineAmong(ctx context.Context, userIDs []int64) []int64 {
	if f.online == nil {
		return userIDs
	}
	out := make([]int64, 0, len(userIDs))
	for start := 0; start < len(userIDs); start += onlineChunk {
		chunk := userIDs[start:min(start+onlineChunk, len(userIDs))]
		on, err := f.online(ctx, chunk...)
		if err != nil {
			f.log.WarnContext(ctx, "online subscribers", "error", err)
			return userIDs
		}
		for _, uid := range chunk {
			if on[uid] {
				out = append(out, uid)
			}
		}
	}
	return out
}

func (f *Fanout) ChannelPostCreated(ctx context.Context, m scylla.Message, recipients []int64, clientTempID string) {
	sender := stranger
	if m.SenderID != nil {
		sender = *m.SenderID
	}
	start := time.Now()
	shared, ok := f.renderMessage(ctx, m, []int64{stranger}, nil, "")[stranger]
	f.metrics.FanoutRendered("channel_post", time.Since(start))
	if !ok {
		return
	}
	commentsOn := true
	chat, chatErr := f.store.Chats().Get(ctx, m.ChatID)
	if chatErr == nil {
		commentsOn = chat.CommentsEnabled
		signPost(&shared, chat, m)
	}
	withNewPostStats(&shared, m, commentsOn)
	raw, err := f.encode("message", m.ChatID, map[string]any{"message": shared}, "")
	if err != nil {
		f.log.ErrorContext(ctx, "encode event", "error", err, "type", "message")
		return
	}
	others := make([]int64, 0, len(recipients))
	for _, uid := range f.onlineAmong(ctx, recipients) {
		if uid != sender {
			others = append(others, uid)
		}
	}
	f.publishSame(ctx, frame{Kind: kindEvent, ChatID: m.ChatID, Event: raw}, others)
	if sender == stranger || !slices.Contains(recipients, sender) {
		return
	}
	own, ok := f.renderMessage(ctx, m, []int64{sender}, nil, clientTempID)[sender]
	if !ok {
		return
	}
	withNewPostStats(&own, m, commentsOn)
	if chatErr == nil && chat.SignPosts {
		own.Signature = signatureOf(own)
	}
	ownRaw, err := f.encode("message", m.ChatID, map[string]any{"message": own}, clientTempID)
	if err != nil {
		f.log.ErrorContext(ctx, "encode event", "error", err, "type", "message")
		return
	}
	f.publishSame(ctx, frame{Kind: kindEvent, ChatID: m.ChatID, Event: ownRaw}, []int64{sender})
}

func signatureOf(msg httpapi.Message) *string {
	if msg.Sender == nil {
		return nil
	}
	name := msg.Sender.DisplayName
	return &name
}

func signPost(msg *httpapi.Message, chat postgres.Chat, m scylla.Message) {
	if m.ThreadRootID != nil || m.Type == scylla.TypeSystem {
		return
	}
	if chat.SignPosts {
		msg.Signature = signatureOf(*msg)
		return
	}
	msg.Sender = nil
}

func withNewPostStats(msg *httpapi.Message, m scylla.Message, commentsOn bool) {
	if m.Type == scylla.TypeSystem || m.Deleted {
		return
	}
	views, counts, comments := 0, []httpapi.ReactionCount{}, 0
	msg.ViewCount, msg.ReactionCounts, msg.CommentCount, msg.CommentsEnabled = &views, &counts, &comments, &commentsOn
}

func (f *Fanout) channelEdit(ctx context.Context, m scylla.Message, recipients []int64) {
	shared, ok := f.renderMessage(ctx, m, []int64{stranger}, nil, "")[stranger]
	if !ok {
		return
	}
	if chat, err := f.store.Chats().Get(ctx, m.ChatID); err == nil {
		signPost(&shared, chat, m)
	}
	if !m.Deleted {
		stats, err := f.store.ChannelStats().Stats(ctx, m.ChatID, []int64{m.ID})
		if err != nil {
			f.log.WarnContext(ctx, "post stats", "error", err)
		} else if st, ok := stats[m.ID]; ok {
			views, counts := int(st.Views), httpapi.PresentReactionCounts(st.Reactions)
			shared.ViewCount, shared.ReactionCounts = &views, &counts
		}
	}
	raw, err := f.encode("edit", m.ChatID, map[string]any{"message": shared}, "")
	if err != nil {
		f.log.ErrorContext(ctx, "encode event", "error", err, "type", "edit")
		return
	}
	f.publishSame(ctx, frame{Kind: kindEvent, ChatID: m.ChatID, Event: raw}, f.onlineAmong(ctx, recipients))
}

const PostStatsEvery = 10 * time.Second

func (f *Fanout) PostStatsChanged(ctx context.Context, chatID int64, messageIDs []int64) {
	f.CommentStatsChanged(ctx, chatID, 0, messageIDs)
}

func (f *Fanout) CommentStatsChanged(_ context.Context, chatID, rootID int64, messageIDs []int64) {
	if len(messageIDs) == 0 {
		return
	}
	f.stats.mu.Lock()
	defer f.stats.mu.Unlock()
	if f.stats.dirty == nil {
		f.stats.dirty = map[statsKey]map[int64]bool{}
	}
	key := statsKey{chatID: chatID, rootID: rootID}
	ids := f.stats.dirty[key]
	if ids == nil {
		ids = map[int64]bool{}
		f.stats.dirty[key] = ids
	}
	for _, id := range messageIDs {
		ids[id] = true
	}
}

func (f *Fanout) RunPostStats(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f.FlushPostStats(ctx)
		}
	}
}

func (f *Fanout) FlushPostStats(ctx context.Context) {
	f.stats.mu.Lock()
	dirty, polls, sealed := f.stats.dirty, f.stats.polls, f.stats.sealed
	f.stats.dirty, f.stats.polls, f.stats.sealed = nil, nil, nil
	f.stats.mu.Unlock()
	for key, set := range dirty {
		f.publishStats(ctx, key, sortedIDs(set))
	}
	for chatID, set := range polls {
		f.publishPollCounts(ctx, chatID, sortedIDs(set))
	}
	for chatID, set := range sealed {
		f.publishSealedPolls(ctx, chatID, sortedIDs(set))
	}
}

type postStatsItem struct {
	MessageID       string                  `json:"message_id"`
	ViewCount       int                     `json:"view_count"`
	ReactionCounts  []httpapi.ReactionCount `json:"reaction_counts"`
	CommentCount    int                     `json:"comment_count"`
	CommentsEnabled *bool                   `json:"comments_enabled,omitempty"`
}

func (f *Fanout) publishStats(ctx context.Context, key statsKey, ids []int64) {
	chatID := key.chatID
	var recipients []int64
	if key.rootID == 0 {
		if f.members == nil {
			return
		}
		members, err := f.members(ctx, chatID)
		if err != nil {
			f.log.WarnContext(ctx, "post stats members", "error", err, "chat_id", chatID)
			return
		}
		recipients = f.onlineAmong(ctx, members)
	} else {
		recipients = f.threadViewers(ctx, chatID, key.rootID)
	}
	if len(recipients) == 0 {
		return
	}
	stats, err := f.store.ChannelStats().Stats(ctx, chatID, ids)
	if err != nil {
		f.log.WarnContext(ctx, "post stats", "error", err, "chat_id", chatID)
		return
	}
	comments := f.store.ChannelComments()
	counts, err := comments.Counts(ctx, chatID, ids)
	if err != nil {
		f.log.WarnContext(ctx, "comment counts", "error", err, "chat_id", chatID)
		return
	}
	var off map[int64]bool
	if key.rootID == 0 {
		if off, err = comments.PostsWithoutComments(ctx, chatID, ids); err != nil {
			f.log.WarnContext(ctx, "post comments", "error", err, "chat_id", chatID)
			return
		}
	}
	items := make([]postStatsItem, 0, len(ids))
	for _, id := range ids {
		st := stats[id]
		item := postStatsItem{MessageID: idString(id), ViewCount: int(st.Views), ReactionCounts: httpapi.PresentReactionCounts(st.Reactions), CommentCount: int(counts[id])}
		if key.rootID == 0 {
			enabled := !off[id]
			item.CommentsEnabled = &enabled
		}
		items = append(items, item)
	}
	raw, err := f.encode("post_stats", chatID, map[string]any{"items": items}, "")
	if err != nil {
		f.log.ErrorContext(ctx, "encode event", "error", err, "type", "post_stats")
		return
	}
	f.publishSame(ctx, frame{Kind: kindEvent, ChatID: chatID, Event: raw}, recipients)
}

func (f *Fanout) threadViewers(ctx context.Context, chatID, rootID int64) []int64 {
	if f.threads == nil {
		return nil
	}
	viewers, err := f.threads(ctx, chatID, rootID)
	if err != nil {
		f.log.WarnContext(ctx, "thread viewers", "error", err, "chat_id", chatID)
		return nil
	}
	return viewers
}

func (f *Fanout) publishSame(ctx context.Context, fr frame, recipients []int64) {
	if len(recipients) == 0 {
		return
	}
	b, err := json.Marshal(fr)
	if err != nil {
		f.log.ErrorContext(ctx, "encode frame", "error", err)
		return
	}
	payloads := make(map[int64][]byte, len(recipients))
	for _, uid := range recipients {
		payloads[uid] = b
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	start := time.Now()
	if err := f.bus.PublishEach(ctx, payloads); err != nil {
		f.log.WarnContext(ctx, "publish events", "error", err, "recipients", len(payloads))
	}
	f.metrics.FanoutPublished(len(payloads), time.Since(start))
}

// MessageEdited implements messages.Notifier.
func (f *Fanout) MessageEdited(ctx context.Context, m scylla.Message, recipients []int64) {
	if chat, err := f.store.Chats().Get(ctx, m.ChatID); err == nil && chat.IsChannel() {
		f.channelEdit(ctx, m, recipients)
		return
	}
	var reactions []scylla.Reaction
	if f.reacts != nil {
		if rx, err := f.reacts(ctx, m.ChatID, []int64{m.ID}); err == nil {
			reactions = rx[m.ID]
		}
	}
	f.messageEvent(ctx, "edit", m, recipients, reactions, "")
}

// MessageDeleted implements messages.Notifier.
func (f *Fanout) MessageDeleted(ctx context.Context, chatID, messageID int64, scope string, recipients []int64) {
	f.same(ctx, "delete", chatID, map[string]any{"message_id": idString(messageID), "scope": scope}, recipients)
}

func (f *Fanout) MessageRemoved(ctx context.Context, m scylla.Message, recipients []int64) {
	frames := make(map[int64]frame, len(recipients))
	for _, uid := range recipients {
		data := map[string]any{"message_id": idString(m.ID), "scope": "everyone", "removed_by_moderation": true}
		if m.Moderation != nil && m.SenderID != nil && *m.SenderID == uid {
			data["moderation_reason"] = httpapi.PresentModerationReason(*m.Moderation)
		}
		raw, err := f.encode("delete", m.ChatID, data, "")
		if err != nil {
			f.log.ErrorContext(ctx, "encode event", "error", err, "type", "delete")
			return
		}
		frames[uid] = frame{Kind: kindEvent, ChatID: m.ChatID, Event: raw}
	}
	f.publish(ctx, frames)
}

// ReactionChanged implements messages.Notifier.
func (f *Fanout) ReactionChanged(ctx context.Context, chatID, messageID int64, r scylla.Reaction, added bool, recipients []int64) {
	typ := "reaction_remove"
	if added {
		typ = "reaction_add"
	}
	f.same(ctx, typ, chatID, map[string]any{"message_id": idString(messageID), "reaction": httpapi.PresentReaction(r)}, recipients)
}

func (f *Fanout) ReactionEnvelopeChanged(ctx context.Context, chatID, messageID int64, r scylla.EnvelopeReaction, added bool, recipients []int64) {
	if added {
		f.same(ctx, "reaction_add", chatID, map[string]any{"message_id": idString(messageID), "encrypted_reaction": httpapi.PresentEncryptedReaction(r)}, recipients)
		return
	}
	f.same(ctx, "reaction_remove", chatID, map[string]any{"message_id": idString(messageID), "reaction_id": idString(r.ReactionID), "user_id": idString(r.UserID)}, recipients)
}

// Read implements messages.Notifier.
func (f *Fanout) Read(ctx context.Context, chatID, userID, messageID int64, at time.Time, recipients []int64) {
	f.same(ctx, "read", chatID, map[string]any{"message_id": idString(messageID), "user_id": idString(userID), "read_at": at.UTC()}, recipients)
}

// Typing implements messages.Notifier.
func (f *Fanout) Typing(ctx context.Context, chatID, userID int64, typing bool, action string, recipients []int64) {
	f.same(ctx, "typing", chatID, map[string]any{"user_id": idString(userID), "is_typing": typing, "action": action}, recipients)
}

func (f *Fanout) PinChanged(ctx context.Context, c messages.PinChange, recipients []int64) {
	data := map[string]any{
		"message_id": idString(c.MessageID), "action": c.Action, "scope": c.Scope,
		"actor_id": idString(c.ActorID), "at": c.At.UTC(),
	}
	if c.Count != nil {
		data["pinned_message_count"] = *c.Count
	}
	f.same(ctx, "pin_update", c.ChatID, data, recipients)
}

// Removed tells users that they are no longer in the chat (it was deleted, they left or were removed).
// Their gateways stop delivering the chat's events from this moment, even ones published by a send that
// loaded the members just before the change.
func (f *Fanout) Removed(ctx context.Context, chatID int64, userIDs []int64) {
	frames := make(map[int64]frame, len(userIDs))
	for _, uid := range userIDs {
		raw, err := f.encode("chat_deleted", chatID, struct{}{}, "")
		if err != nil {
			return
		}
		frames[uid] = frame{Kind: kindRemoved, ChatID: chatID, Event: raw}
	}
	f.publish(ctx, frames)
}

// CloseSessions makes every instance close the sockets of the sessions (they were revoked).
func (f *Fanout) CloseSessions(ctx context.Context, sessions []uuid.UUID) {
	f.closeSessions(ctx, sessions, nil)
}

// NotifyUser sends account events only to the owning user's authenticated tabs.
func (f *Fanout) NotifyUser(ctx context.Context, uid int64, kind string, data any) {
	f.same(ctx, kind, 0, data, []int64{uid})
}

func (f *Fanout) UserEvent(ctx context.Context, kind string, chatID int64, data any, userIDs []int64) {
	f.same(ctx, kind, chatID, data, userIDs)
}

// CloseSessionsWithNotice sends the reset notice and revocation in one ordered
// control message, so a gateway can flush the notice before closing each socket.
func (f *Fanout) CloseSessionsWithNotice(ctx context.Context, sessions []uuid.UUID) {
	notice, err := f.encode("security_notice", 0, map[string]string{"type": "password_reset"}, "")
	if err != nil {
		return
	}
	f.closeSessions(ctx, sessions, notice)
}

func (f *Fanout) closeSessions(ctx context.Context, sessions []uuid.UUID, notice json.RawMessage) {
	if len(sessions) == 0 {
		return
	}
	b, err := json.Marshal(control{CloseSessions: sessions, Notice: notice})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := f.bus.Broadcast(ctx, b); err != nil {
		f.log.WarnContext(ctx, "broadcast session revocation", "error", err)
	}
}

// partners returns the users who share a chat with the user (who may see their presence).
func (f *Fanout) partners(ctx context.Context, userID int64) ([]int64, error) {
	chats, err := f.store.Social().PartnerChatIDs(ctx, userID)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{userID: true}
	var out []int64
	for _, c := range chats {
		ms, err := f.members(ctx, c)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return out, nil
}

func (f *Fanout) ProfileChanged(ctx context.Context, userID, version int64) {
	watchers, err := f.partners(ctx, userID)
	if err != nil {
		f.log.WarnContext(ctx, "profile watchers", "error", err)
		return
	}
	f.same(ctx, "user_updated", 0, map[string]any{"user_id": idString(userID), "profile_version": version}, append(watchers, userID))
}

// Presence announces a presence change to the users who share a chat with the user and may see it. An
// offline change carries the time the user was last seen.
func (f *Fanout) Presence(ctx context.Context, c redis.Change, lastSeen time.Time) {
	watchers, err := f.partners(ctx, c.UserID)
	if err != nil {
		f.log.WarnContext(ctx, "presence watchers", "error", err)
		return
	}
	visible, err := f.dir.PresenceVisibleTo(ctx, c.UserID, watchers, false)
	if err != nil {
		f.log.WarnContext(ctx, "presence visibility", "error", err)
		return
	}
	frames := make(map[int64]frame, len(watchers))
	for _, w := range watchers {
		access := visible[w]
		data := map[string]any{"user_id": idString(c.UserID), "is_online": false, "last_seen": nil}
		switch {
		case c.Online && access.Online:
			data["is_online"] = true
		case c.Online:
			continue
		case access.LastSeen:
			data["last_seen"] = lastSeen.UTC()
		case !access.Online:
			continue
		}
		raw, err := f.encode("presence", 0, data, "")
		if err != nil {
			return
		}
		frames[w] = frame{Kind: kindPresence, Subject: c.UserID, Version: c.Version, Event: raw}
	}
	f.publish(ctx, frames)
}

var _ chats.Notifier = (*Fanout)(nil)

func (f *Fanout) chatEvent(ctx context.Context, typ string, chatID int64, views map[int64]chats.View) {
	frames := make(map[int64]frame, len(views))
	for uid, v := range views {
		raw, err := f.encode(typ, chatID, map[string]any{"chat": httpapi.PresentChat(v, f.basePath)}, "")
		if err != nil {
			f.log.ErrorContext(ctx, "encode event", "error", err, "type", typ)
			return
		}
		frames[uid] = frame{Kind: kindEvent, ChatID: chatID, Event: raw}
	}
	f.publish(ctx, frames)
}

// ChatCreated implements chats.Notifier: the chat appears in the users' lists, and their gateways deliver
// its events again if they had been removed from it before.
func (f *Fanout) ChatCreated(ctx context.Context, chatID int64, views map[int64]chats.View) {
	f.chatEvent(ctx, "chat_created", chatID, views)
}

// ChatUpdated implements chats.Notifier (chat_list_update).
func (f *Fanout) ChatUpdated(ctx context.Context, chatID int64, views map[int64]chats.View) {
	f.chatEvent(ctx, "chat_list_update", chatID, views)
}

// ChatRemoved implements chats.Notifier (chat_deleted).
func (f *Fanout) ChatRemoved(ctx context.Context, chatID int64, userIDs []int64) {
	f.Removed(ctx, chatID, userIDs)
}

func (f *Fanout) ChatHidden(ctx context.Context, chatID int64, userIDs []int64) {
	f.same(ctx, "chat_deleted", chatID, struct{}{}, userIDs)
}

func (f *Fanout) HistoryCleared(ctx context.Context, chatID, beforeID int64, scope string, actorID int64, recipients []int64) {
	f.same(ctx, "history_cleared", chatID, map[string]any{"before_message_id": idString(beforeID), "scope": scope, "actor_id": idString(actorID)}, recipients)
}

// RequestCreated implements chats.Notifier: the request appears in the recipient's inbox.
func (f *Fanout) RequestCreated(ctx context.Context, r chats.RequestView) {
	raw, err := f.encode("approval_request_created", 0, map[string]any{"request": httpapi.PresentRequest(r)}, "")
	if err != nil {
		f.log.ErrorContext(ctx, "encode event", "error", err)
		return
	}
	f.publish(ctx, map[int64]frame{r.Request.RecipientID: {Kind: kindEvent, Event: raw}})
}

var _ chats.GroupNotifier = (*Fanout)(nil)

func (f *Fanout) groupEvent(ctx context.Context, typ string, chatID int64, views map[int64]chats.GroupView) {
	frames := make(map[int64]frame, len(views))
	for uid, v := range views {
		raw, err := f.encode(typ, chatID, map[string]any{"group": httpapi.PresentGroup(v, f.basePath)}, "")
		if err != nil {
			f.log.ErrorContext(ctx, "encode event", "error", err, "type", typ)
			return
		}
		frames[uid] = frame{Kind: kindEvent, ChatID: chatID, Event: raw}
	}
	f.publish(ctx, frames)
}

// GroupCreated implements chats.GroupNotifier: the users are in the group now, and their gateways deliver its
// events again if they had been removed from it before.
func (f *Fanout) GroupCreated(ctx context.Context, chatID int64, views map[int64]chats.GroupView) {
	f.groupEvent(ctx, "group_created", chatID, views)
}

// GroupUpdated implements chats.GroupNotifier.
func (f *Fanout) GroupUpdated(ctx context.Context, chatID int64, views map[int64]chats.GroupView) {
	f.groupEvent(ctx, "group_updated", chatID, views)
}

var _ calls.Notifier = (*Fanout)(nil)

func (f *Fanout) CallUpdated(ctx context.Context, c postgres.Call, recipients []int64) {
	f.same(ctx, "call_updated", c.ChatID, map[string]any{"call": httpapi.PresentCall(c)}, recipients)
}

func (f *Fanout) CallKeys(ctx context.Context, c postgres.Call, recipient int64, session uuid.UUID, envelopes []postgres.CallKeyEnvelope) {
	raw, err := f.encode("call_keys", c.ChatID, httpapi.PresentCallKeys(c, envelopes), "")
	if err != nil {
		f.log.ErrorContext(ctx, "encode event", "error", err, "type", "call_keys")
		return
	}
	f.publish(ctx, map[int64]frame{recipient: {Kind: kindEvent, ChatID: c.ChatID, Session: &session, Event: raw}})
}

func (f *Fanout) sticker(ctx context.Context, m scylla.Message) *postgres.Sticker {
	ids := httpapi.StickerIDs(m)
	if len(ids) == 0 {
		return nil
	}
	found, err := f.store.Stickers().Stickers(ctx, ids)
	if err != nil {
		f.log.WarnContext(ctx, "render sticker", "error", err)
		return nil
	}
	if st, ok := found[ids[0]]; ok {
		return &st
	}
	return nil
}

func (f *Fanout) ImportChanged(ctx context.Context, c messages.ImportChange, recipients []int64) {
	f.same(ctx, "import_update", c.ChatID, map[string]any{"import_id": idString(c.ImportID), "state": c.State}, recipients)
}

func (f *Fanout) ImportSenderChanged(ctx context.Context, c messages.ImportSenderChange, recipients []int64) {
	var name any
	if c.Sender.Name != "" {
		name = c.Sender.Name
	}
	sender := map[string]any{"key": c.Sender.Key, "name": name, "message_count": c.Sender.MessageCount, "state": c.Sender.State}
	if c.Sender.AssignedUserID != nil {
		sender["user_id"] = idString(*c.Sender.AssignedUserID)
	}
	f.same(ctx, "import_sender_update", c.ChatID, map[string]any{"import_id": idString(c.ImportID), "sender": sender}, recipients)
}

func sortedIDs(set map[int64]bool) []int64 {
	ids := make([]int64, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

const eventE2EESync = "e2ee_sync"

func (f *Fanout) E2EESessions(ctx context.Context, recipients map[uuid.UUID]int64) {
	raw, err := f.encode(eventE2EESync, 0, struct{}{}, "")
	if err != nil {
		f.log.ErrorContext(ctx, "encode event", "error", err, "type", eventE2EESync)
		return
	}
	byUser := make(map[int64][]uuid.UUID, len(recipients))
	for session, uid := range recipients {
		byUser[uid] = append(byUser[uid], session)
	}
	for round := 0; len(byUser) > 0; round++ {
		frames := make(map[int64]frame, len(byUser))
		for uid, sessions := range byUser {
			sid := sessions[round]
			frames[uid] = frame{Kind: kindEvent, Session: &sid, Event: raw}
			if round+1 == len(sessions) {
				delete(byUser, uid)
			}
		}
		f.publish(ctx, frames)
	}
}

func (f *Fanout) E2EEUsers(ctx context.Context, userIDs []int64) {
	publishToUsers(ctx, f.bus, f.log, userIDs, eventE2EESync, struct{}{})
}

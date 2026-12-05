package notifications

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gocql/gocql"
	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/emoji"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

const (
	jobsAtOnce    = 4
	jobsPerTick   = 20
	sendsAtOnce   = 8
	wideSends     = 64
	wideJob       = 500
	hiddenAtOnce  = 16
	jobTimeout    = 75 * time.Second
	jobLifetime   = 15 * time.Minute
	maxAttempts   = 8
	activityGrace = 2 * time.Second
	pruneEvery    = time.Minute
	listenRetry   = 5 * time.Second
	titleRunes    = 64
	bodyRunes     = 160
)

const (
	ContentText     = "text"
	ContentPhoto    = "photo"
	ContentVideo    = "video"
	ContentAudio    = "audio"
	ContentVoice    = "voice"
	ContentFile     = "file"
	ContentAlbum    = "album"
	ContentSticker  = "sticker"
	ContentPoll     = "poll"
	ContentContact  = "contact"
	ContentLocation = "location"
)

type Delivery interface {
	Send(context.Context, postgres.NotificationDevice, Payload) error
}
type Worker struct {
	Queue       postgres.NotificationRepository
	Chats       postgres.ChatRepository
	Social      postgres.SocialRepository
	Users       postgres.UserRepository
	Attachments postgres.AttachmentRepository
	Messages    scylla.MessageRepository
	Sender      Delivery
	Tokens      *ActionTokens
	Log         *slog.Logger
	OnResult    func(string)
}

func (w *Worker) Run(ctx context.Context) {
	wake := make(chan struct{}, jobsAtOnce)
	var wg sync.WaitGroup
	for range jobsAtOnce {
		wg.Go(func() { w.loop(ctx, wake) })
	}
	wg.Go(func() { w.listen(ctx, wake) })
	wg.Go(func() { w.prune(ctx) })
	wg.Wait()
}

func (w *Worker) loop(ctx context.Context, wake <-chan struct{}) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-wake:
		}
		for range jobsPerTick {
			if !w.next(ctx) {
				break
			}
		}
	}
}

func (w *Worker) listen(ctx context.Context, wake chan<- struct{}) {
	for {
		err := w.Queue.ListenJobs(ctx, wake)
		if ctx.Err() != nil {
			return
		}
		w.Log.WarnContext(ctx, "notification wake-up listener stopped", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(listenRetry):
		}
	}
}

func (w *Worker) next(ctx context.Context) bool {
	j, err := w.Queue.Claim(ctx)
	if errors.Is(err, postgres.ErrNotFound) {
		return false
	}
	if err != nil {
		w.result("retry")
		if ctx.Err() == nil {
			w.Log.ErrorContext(ctx, "claim notification job", "error", err)
		}
		return false
	}
	batch, cancel := context.WithTimeout(ctx, jobTimeout)
	err = w.Handle(batch, j)
	cancel()
	if err != nil {
		w.Log.WarnContext(ctx, "notification delivery deferred", "message_id", j.MessageID, "attempt", j.Attempts, "error", err)
		w.result("retry")
	}
	return true
}

func (w *Worker) prune(ctx context.Context) {
	ticker := time.NewTicker(pruneEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := w.Queue.PruneActivity(ctx); err != nil && ctx.Err() == nil {
				w.Log.WarnContext(ctx, "prune notification activity", "error", err)
			}
		}
	}
}

type delivery struct {
	device  postgres.NotificationDevice
	payload Payload
}

func (w *Worker) Handle(ctx context.Context, j postgres.NotificationJob) error {
	if time.Since(j.CreatedAt) > jobLifetime || j.Attempts > maxAttempts {
		w.result("expired")
		return w.Queue.Finish(ctx, j.MessageID)
	}
	m, err := w.Messages.Get(ctx, j.ChatID, j.MessageID)
	// The intent may precede a slow Scylla write; leave it for the next attempt.
	if err != nil {
		return errors.New("notification message not available")
	}
	if m.Deleted || m.SenderID == nil || m.Type == scylla.TypeSystem {
		return w.Queue.Finish(ctx, j.MessageID)
	}
	recipients, err := w.Queue.Recipients(ctx, j.ChatID, *m.SenderID, j.Recipients)
	if err != nil {
		return err
	}
	eligible := map[int64]postgres.NotificationRecipient{}
	ids := make([]int64, 0, len(recipients))
	for _, r := range recipients {
		read := m.ThreadRootID == nil && r.LastReadMessageID != nil && *r.LastReadMessageID >= m.ID
		if r.JoinedAt.After(m.CreatedAt) || read || r.Blocked || !r.Preferences.Enabled {
			continue
		}
		eligible[r.UserID] = r
		ids = append(ids, r.UserID)
	}
	if len(ids) == 0 {
		return w.Queue.Finish(ctx, j.MessageID)
	}
	devices, err := w.Queue.Devices(ctx, j.ChatID, j.MessageID, ids)
	if err != nil {
		return err
	}
	content, err := w.content(ctx, j, m, devices, eligible)
	if err != nil {
		return err
	}
	var activeUntil time.Time
	sends := make([]delivery, 0, len(devices))
	for _, d := range devices {
		p, ok := content.payloads[d.UserID]
		if !ok {
			continue
		}
		if d.ActiveUntil != nil {
			if !j.Deferred && d.ActiveUntil.After(activeUntil) {
				activeUntil = *d.ActiveUntil
			}
			continue
		}
		sends = append(sends, delivery{device: d, payload: w.sign(p, d, content)})
	}
	if err := w.deliver(ctx, j.MessageID, sends); err != nil {
		return err
	}
	if !activeUntil.IsZero() {
		return w.Queue.Defer(ctx, j.MessageID, activeUntil.Add(activityGrace))
	}
	return w.Queue.Finish(ctx, j.MessageID)
}

type jobContent struct {
	payloads map[int64]Payload
	senderID int64
	chatID   int64
	message  int64
	groupPic bool
	channel  bool
	image    bool
}

func (w *Worker) content(ctx context.Context, j postgres.NotificationJob, m scylla.Message, devices []postgres.NotificationDevice,
	eligible map[int64]postgres.NotificationRecipient) (jobContent, error) {
	out := jobContent{payloads: map[int64]Payload{}, senderID: *m.SenderID, chatID: j.ChatID, message: j.MessageID}
	var people []int64
	seen := map[int64]bool{}
	for _, d := range devices {
		if _, ok := eligible[d.UserID]; ok && !seen[d.UserID] {
			seen[d.UserID] = true
			people = append(people, d.UserID)
		}
	}
	hidden, err := w.hiddenFor(ctx, j.ChatID, j.MessageID, people)
	if err != nil {
		return out, err
	}
	var previewers []int64
	for _, uid := range people {
		r := eligible[uid]
		if hidden[uid] {
			continue
		}
		out.payloads[uid] = Payload{}
		if r.Preferences.Previews {
			previewers = append(previewers, uid)
		}
	}
	if len(out.payloads) == 0 {
		return out, nil
	}
	chat, err := w.Chats.Get(ctx, j.ChatID)
	if err != nil {
		return out, err
	}
	if chat.IsChannel() {
		previewers = nil
	}
	kind := w.contentType(ctx, m)
	base := Payload{
		Title: "Messenger", ChatID: fmt.Sprint(j.ChatID), MessageID: fmt.Sprint(j.MessageID), ContentType: kind,
		ChatType: string(chat.Type), ExpiresAt: m.CreatedAt.Add(jobLifetime).Unix(),
	}
	var senderName string
	names := map[int64]string{}
	if len(previewers) > 0 {
		sender, err := w.Users.Get(ctx, *m.SenderID)
		if err != nil {
			return out, err
		}
		senderName = sender.DisplayName
		if w.Social != nil {
			if names, err = w.Social.ContactNamesFor(ctx, previewers, *m.SenderID); err != nil {
				return out, err
			}
		}
	}
	var envelope json.RawMessage
	if e, ok := messages.ParseEnvelope(m.Envelope); ok {
		base.Encrypted = true
		envelope, _ = json.Marshal(e.Envelope)
	}
	out.groupPic = chat.Type == postgres.ChatGroup && chat.AvatarAttachmentID != nil
	out.channel = chat.IsChannel()
	out.image = m.Envelope == nil && HasImage(m, kind)
	for uid := range out.payloads {
		r := eligible[uid]
		p := base
		p.UserID, p.Sound = fmt.Sprint(uid), r.Preferences.Sound
		if m.MentionsAll || slices.Contains(m.Mentions, uid) {
			p.Kind = MentionKind
		}
		if r.Preferences.Previews && chat.IsChannel() {
			p.Preview = true
			if chat.Name != nil {
				p.Title = clip(emoji.Plain(*chat.Name), titleRunes)
			}
			if body := pushBody(m); body != "" {
				p.Body = clip(emoji.Plain(body), bodyRunes)
			}
		} else if r.Preferences.Previews {
			p.Preview, p.SenderID, p.Envelope = true, fmt.Sprint(*m.SenderID), envelope
			p.Title = clip(emoji.Plain(cmp.Or(names[uid], senderName)), titleRunes)
			if body := pushBody(m); body != "" {
				p.Body = clip(emoji.Plain(body), bodyRunes)
			}
			if chat.Type == postgres.ChatGroup && chat.Name != nil {
				p.ChatTitle = clip(emoji.Plain(*chat.Name), titleRunes)
			}
		}
		out.payloads[uid] = p
	}
	return out, nil
}

func (w *Worker) contentType(ctx context.Context, m scylla.Message) string {
	switch m.Type {
	case scylla.TypeVoice:
		return ContentVoice
	case scylla.TypeSticker:
		return ContentSticker
	case scylla.TypePoll:
		return ContentPoll
	case scylla.TypeContact:
		return ContentContact
	case scylla.TypeLocation:
		return ContentLocation
	}
	ids := m.AttachmentIDs()
	if len(ids) == 0 {
		return ContentText
	}
	if m.Envelope != nil {
		return w.encryptedContentType(ctx, ids)
	}
	if len(ids) > 1 {
		return ContentAlbum
	}
	if w.Attachments == nil {
		return ContentFile
	}
	a, err := w.Attachments.Get(ctx, uuid.UUID(ids[0]))
	if err != nil {
		return ContentFile
	}
	switch {
	case strings.HasPrefix(a.MimeType, "image/"):
		return ContentPhoto
	case strings.HasPrefix(a.MimeType, "video/"):
		return ContentVideo
	case strings.HasPrefix(a.MimeType, "audio/"):
		return ContentAudio
	}
	return ContentFile
}

func (w *Worker) encryptedContentType(ctx context.Context, ids []gocql.UUID) string {
	if w.Attachments == nil {
		return ContentFile
	}
	files, kind := 0, ""
	for _, id := range ids {
		a, err := w.Attachments.Get(ctx, uuid.UUID(id))
		if err != nil {
			return ContentFile
		}
		if a.Part != nil {
			break
		}
		files, kind = files+1, a.Kind
	}
	switch {
	case files > 1:
		return ContentAlbum
	case kind == "image":
		return ContentPhoto
	case kind == "video":
		return ContentVideo
	case kind == "audio":
		return ContentAudio
	}
	return ContentFile
}

func (w *Worker) sign(p Payload, d postgres.NotificationDevice, c jobContent) Payload {
	if w.Tokens == nil {
		return p
	}
	uid := d.UserID
	p.ReadToken = w.Tokens.Read(uid, d.ID, d.SessionID, c.chatID, c.message)
	if p.Preview {
		if c.groupPic {
			p.AvatarToken = w.Tokens.ChatAvatar(uid, d.ID, d.SessionID, c.chatID)
		} else if !c.channel {
			p.AvatarToken = w.Tokens.Avatar(uid, d.ID, d.SessionID, c.senderID)
		}
		if c.image {
			p.ImageToken = w.Tokens.MessageImage(uid, d.ID, d.SessionID, c.chatID, c.message)
		}
	}
	return p
}

func (w *Worker) deliver(ctx context.Context, messageID int64, sends []delivery) error {
	var (
		mu      sync.Mutex
		pending error
		wg      sync.WaitGroup
	)
	slots := make(chan struct{}, sendsFor(len(sends)))
	for _, s := range sends {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := w.deliverOne(ctx, messageID, s); err != nil {
				mu.Lock()
				pending = err
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return pending
}

func sendsFor(n int) int {
	if n > wideJob {
		return wideSends
	}
	return sendsAtOnce
}

func (w *Worker) hiddenFor(ctx context.Context, chatID, messageID int64, userIDs []int64) (map[int64]bool, error) {
	out := make(map[int64]bool, len(userIDs))
	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	slots := make(chan struct{}, hiddenAtOnce)
	for _, uid := range userIDs {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			hidden, err := w.Messages.Hidden(ctx, uid, chatID, messageID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				firstErr = err
				return
			}
			out[uid] = hidden
		})
	}
	wg.Wait()
	return out, firstErr
}

func (w *Worker) deliverOne(ctx context.Context, messageID int64, s delivery) error {
	err := w.Sender.Send(ctx, s.device, s.payload)
	switch {
	case err == nil:
		w.result("delivered")
		return w.Queue.Delivered(ctx, messageID, s.device.ID)
	case errors.Is(err, ErrUnregistered):
		w.result("unregistered")
		return w.Queue.RemoveDevice(ctx, s.device.ID)
	case errors.Is(err, ErrRejected), errors.Is(err, ErrTooLarge):
		removed, rerr := w.Queue.Rejected(ctx, messageID, s.device.ID, errors.Is(err, ErrRejected))
		if rerr != nil {
			return rerr
		}
		w.result("rejected")
		if removed {
			w.result("unregistered")
		}
		w.Log.WarnContext(ctx, "notification rejected", "message_id", messageID, "platform", s.device.Platform, "error", err)
		return nil
	}
	return err
}

func (w *Worker) result(outcome string) {
	if w.OnResult != nil {
		w.OnResult(outcome)
	}
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

func pushBody(m scylla.Message) string {
	if m.Type == scylla.TypeLocation {
		if l, ok := messages.ParseLocation(m); ok && l.Title != nil {
			return "📍 " + *l.Title
		}
		return "📍"
	}
	if m.Content == nil {
		return ""
	}
	return *m.Content
}

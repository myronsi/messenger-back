package realtime

import (
	"context"
	"slices"
	"time"

	"github.com/myronsi/messenger-back/internal/httpapi"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

func (f *Fanout) commentAudience(ctx context.Context, m scylla.Message) []int64 {
	if m.ThreadRootID == nil {
		return nil
	}
	out := f.threadViewers(ctx, m.ChatID, *m.ThreadRootID)
	if m.SenderID != nil && !slices.Contains(out, *m.SenderID) {
		out = append(out, *m.SenderID)
	}
	return out
}

func (f *Fanout) renderComment(ctx context.Context, m scylla.Message, viewer int64, clientTempID string) (httpapi.Message, bool) {
	msg, ok := f.renderMessage(ctx, m, []int64{viewer}, nil, clientTempID)[viewer]
	if !ok || m.Deleted {
		return msg, ok
	}
	stats, err := f.store.ChannelStats().Stats(ctx, m.ChatID, []int64{m.ID})
	if err != nil {
		f.log.WarnContext(ctx, "comment stats", "error", err)
		return msg, true
	}
	views, counts := int(stats[m.ID].Views), httpapi.PresentReactionCounts(stats[m.ID].Reactions)
	msg.ViewCount, msg.ReactionCounts = &views, &counts
	if m.ParentID == nil {
		replies, err := f.store.ChannelComments().Counts(ctx, m.ChatID, []int64{m.ID})
		if err == nil {
			n := int(replies[m.ID])
			msg.CommentCount = &n
		}
	}
	return msg, true
}

func (f *Fanout) CommentCreated(ctx context.Context, m scylla.Message, clientTempID string) {
	start := time.Now()
	shared, ok := f.renderComment(ctx, m, stranger, "")
	f.metrics.FanoutRendered("comment", time.Since(start))
	if !ok {
		return
	}
	raw, err := f.encode("message", m.ChatID, map[string]any{"message": shared}, "")
	if err != nil {
		f.log.ErrorContext(ctx, "encode event", "error", err, "type", "message")
		return
	}
	sender := stranger
	if m.SenderID != nil {
		sender = *m.SenderID
	}
	viewers := slices.DeleteFunc(f.commentAudience(ctx, m), func(uid int64) bool { return uid == sender })
	f.publishSame(ctx, frame{Kind: kindEvent, ChatID: m.ChatID, Event: raw}, viewers)
	if sender == stranger {
		return
	}
	own, ok := f.renderComment(ctx, m, sender, clientTempID)
	if !ok {
		return
	}
	ownRaw, err := f.encode("message", m.ChatID, map[string]any{"message": own}, clientTempID)
	if err != nil {
		f.log.ErrorContext(ctx, "encode event", "error", err, "type", "message")
		return
	}
	f.publishSame(ctx, frame{Kind: kindEvent, ChatID: m.ChatID, Event: ownRaw}, []int64{sender})
}

func (f *Fanout) CommentEdited(ctx context.Context, m scylla.Message) {
	shared, ok := f.renderComment(ctx, m, stranger, "")
	if !ok {
		return
	}
	raw, err := f.encode("edit", m.ChatID, map[string]any{"message": shared}, "")
	if err != nil {
		f.log.ErrorContext(ctx, "encode event", "error", err, "type", "edit")
		return
	}
	f.publishSame(ctx, frame{Kind: kindEvent, ChatID: m.ChatID, Event: raw}, f.commentAudience(ctx, m))
}

func (f *Fanout) CommentDeleted(ctx context.Context, m scylla.Message) {
	raw, err := f.encode("delete", m.ChatID, map[string]any{"message_id": idString(m.ID), "scope": "everyone"}, "")
	if err != nil {
		f.log.ErrorContext(ctx, "encode event", "error", err, "type", "delete")
		return
	}
	f.publishSame(ctx, frame{Kind: kindEvent, ChatID: m.ChatID, Event: raw}, f.commentAudience(ctx, m))
}

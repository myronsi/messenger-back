package realtime

import (
	"context"
	"time"

	"github.com/myronsi/messenger-back/internal/httpapi"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
	"github.com/myronsi/messenger-back/internal/users"
)

func (f *Fanout) pollViews(ctx context.Context, chatID, messageID int64, recipients []int64) map[int64]messages.PollView {
	polls, err := f.store.Polls().Polls(ctx, []int64{messageID})
	if err != nil {
		f.log.WarnContext(ctx, "render poll", "error", err)
		return nil
	}
	p, ok := polls[messageID]
	if !ok {
		return nil
	}
	var votes map[int64][]int
	var sealed map[int64]string
	if p.Encrypted {
		sealed, err = f.store.Polls().SealedVotesAmong(ctx, messageID, recipients)
	} else {
		votes, err = f.store.Polls().VotesAmong(ctx, messageID, recipients)
	}
	if err != nil {
		f.log.WarnContext(ctx, "render poll votes", "error", err)
		return nil
	}
	roles := map[int64]postgres.Role{}
	group := false
	if chat, err := f.store.Chats().Get(ctx, chatID); err == nil && chat.Type == postgres.ChatGroup {
		group = true
		if roles, err = f.store.Polls().RolesAmong(ctx, chatID, recipients); err != nil {
			f.log.WarnContext(ctx, "render poll roles", "error", err)
			roles = map[int64]postgres.Role{}
		}
	}
	now := time.Now()
	out := make(map[int64]messages.PollView, len(recipients))
	for _, uid := range recipients {
		if p.Encrypted {
			var mine *string
			if v, ok := sealed[uid]; ok {
				mine = &v
			}
			out[uid] = messages.SealedPollViewFor(p, uid, mine, roles[uid], group, now)
			continue
		}
		out[uid] = messages.PollViewFor(p, uid, votes[uid], roles[uid], group, now)
	}
	return out
}

func (f *Fanout) contactViews(ctx context.Context, m scylla.Message, recipients []int64) (map[int64]users.View, bool) {
	c, ok := messages.ParseContact(m)
	if !ok || m.Deleted {
		return nil, false
	}
	views, err := f.dir.ToViewers(ctx, c.UserID, recipients, false)
	if err != nil {
		f.log.WarnContext(ctx, "render contact", "error", err)
		return nil, true
	}
	return views, true
}

func (f *Fanout) kindParts(ctx context.Context, m scylla.Message, recipients []int64) func(uid int64, p *httpapi.MessageParts) {
	var polls map[int64]messages.PollView
	if m.Type == scylla.TypePoll && !m.Deleted {
		polls = f.pollViews(ctx, m.ChatID, m.ID, recipients)
	}
	contacts, contactLoaded := f.contactViews(ctx, m, recipients)
	return func(uid int64, p *httpapi.MessageParts) {
		if pv, ok := polls[uid]; ok {
			p.Poll = &pv
		}
		p.ContactLoaded = contactLoaded
		if v, ok := contacts[uid]; ok {
			p.Contact = &v
		}
	}
}

func (f *Fanout) PollChanged(ctx context.Context, chatID, messageID int64, recipients []int64) {
	start := time.Now()
	views := f.pollViews(ctx, chatID, messageID, recipients)
	f.metrics.FanoutRendered("poll_updated", time.Since(start))
	frames := make(map[int64]frame, len(views))
	for uid, v := range views {
		data := map[string]any{"message_id": idString(messageID)}
		if v.Poll.Encrypted {
			data["sealed_poll"] = httpapi.PresentSealedPoll(v)
		} else {
			data["poll"] = httpapi.PresentPoll(v)
		}
		raw, err := f.encode("poll_updated", chatID, data, "")
		if err != nil {
			f.log.ErrorContext(ctx, "encode event", "error", err, "type", "poll_updated")
			return
		}
		frames[uid] = frame{Kind: kindEvent, ChatID: chatID, Event: raw}
	}
	f.publish(ctx, frames)
}

func (f *Fanout) PollChangedLater(_ context.Context, chatID, messageID int64) {
	f.stats.mu.Lock()
	defer f.stats.mu.Unlock()
	if f.stats.sealed == nil {
		f.stats.sealed = map[int64]map[int64]bool{}
	}
	ids := f.stats.sealed[chatID]
	if ids == nil {
		ids = map[int64]bool{}
		f.stats.sealed[chatID] = ids
	}
	ids[messageID] = true
}

func (f *Fanout) publishSealedPolls(ctx context.Context, chatID int64, ids []int64) {
	if f.members == nil {
		return
	}
	members, err := f.members(ctx, chatID)
	if err != nil {
		f.log.WarnContext(ctx, "sealed poll members", "error", err, "chat_id", chatID)
		return
	}
	for _, id := range ids {
		f.PollChanged(ctx, chatID, id, members)
	}
}

type pollCounts struct {
	MessageID    string `json:"message_id"`
	Version      int    `json:"version"`
	TotalVoters  int    `json:"total_voters"`
	OptionCounts []int  `json:"option_counts"`
}

func (f *Fanout) PollCountsChanged(_ context.Context, chatID int64, messageIDs []int64) {
	if len(messageIDs) == 0 {
		return
	}
	f.stats.mu.Lock()
	defer f.stats.mu.Unlock()
	if f.stats.polls == nil {
		f.stats.polls = map[int64]map[int64]bool{}
	}
	ids := f.stats.polls[chatID]
	if ids == nil {
		ids = map[int64]bool{}
		f.stats.polls[chatID] = ids
	}
	for _, id := range messageIDs {
		ids[id] = true
	}
}

func (f *Fanout) publishPollCounts(ctx context.Context, chatID int64, ids []int64) {
	if f.members == nil {
		return
	}
	members, err := f.members(ctx, chatID)
	if err != nil {
		f.log.WarnContext(ctx, "poll counts members", "error", err, "chat_id", chatID)
		return
	}
	online := f.onlineAmong(ctx, members)
	if len(online) == 0 {
		return
	}
	polls, err := f.store.Polls().Polls(ctx, ids)
	if err != nil {
		f.log.WarnContext(ctx, "poll counts", "error", err, "chat_id", chatID)
		return
	}
	now := time.Now()
	for _, id := range ids {
		p, ok := polls[id]
		if !ok {
			continue
		}
		audience := online
		if !p.IsClosed(now) {
			voted, err := f.store.Polls().VotesAmong(ctx, id, online)
			if err != nil {
				f.log.WarnContext(ctx, "poll counts voters", "error", err, "chat_id", chatID)
				continue
			}
			audience = make([]int64, 0, len(voted)+1)
			for _, uid := range online {
				if len(voted[uid]) > 0 || uid == p.CreatorID {
					audience = append(audience, uid)
				}
			}
		}
		counts := make([]int, len(p.Options))
		copy(counts, p.Counts)
		raw, err := f.encode("poll_counts", chatID, pollCounts{MessageID: idString(id), Version: p.Version, TotalVoters: p.Voters, OptionCounts: counts}, "")
		if err != nil {
			f.log.ErrorContext(ctx, "encode event", "error", err, "type", "poll_counts")
			return
		}
		f.publishSame(ctx, frame{Kind: kindEvent, ChatID: chatID, Event: raw}, audience)
	}
}

package postgres

import (
	"context"
	"slices"
	"time"

	"github.com/myronsi/messenger-back/internal/store/postgres/sqlcdb"
)

type ReactionCount struct {
	Emoji string
	Count int
}

type PostStats struct {
	Views     int64
	Reactions []ReactionCount
}

type ChannelReaction struct {
	MessageID int64
	Emoji     string
	CreatedAt time.Time
}

type ChannelStatsRepository interface {
	AddReaction(ctx context.Context, chatID, messageID, userID int64, emoji string, at time.Time) (bool, error)
	RemoveReaction(ctx context.Context, chatID, messageID, userID int64, emoji string) (bool, error)
	OwnReactions(ctx context.Context, chatID, userID int64, messageIDs []int64) (map[int64][]ChannelReaction, error)
	Stats(ctx context.Context, chatID int64, messageIDs []int64) (map[int64]PostStats, error)
	AddViews(ctx context.Context, chatID int64, messageIDs []int64) error
}

type channelStatsRepo struct{ s *Store }

var _ ChannelStatsRepository = channelStatsRepo{}

func (s *Store) ChannelStats() ChannelStatsRepository { return channelStatsRepo{s} }

func (r channelStatsRepo) AddReaction(ctx context.Context, chatID, messageID, userID int64, emoji string, at time.Time) (bool, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	n, err := r.s.q.AddChannelReaction(ctx, sqlcdb.AddChannelReactionParams{ChatID: chatID, MessageID: messageID, UserID: userID, Emoji: emoji, CreatedAt: at})
	return n > 0, mapError(err)
}

func (r channelStatsRepo) RemoveReaction(ctx context.Context, chatID, messageID, userID int64, emoji string) (bool, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	n, err := r.s.q.RemoveChannelReaction(ctx, sqlcdb.RemoveChannelReactionParams{ChatID: chatID, MessageID: messageID, UserID: userID, Emoji: emoji})
	return n > 0, mapError(err)
}

func (r channelStatsRepo) OwnReactions(ctx context.Context, chatID, userID int64, messageIDs []int64) (map[int64][]ChannelReaction, error) {
	out := map[int64][]ChannelReaction{}
	if len(messageIDs) == 0 {
		return out, nil
	}
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListOwnChannelReactions(ctx, sqlcdb.ListOwnChannelReactionsParams{ChatID: chatID, UserID: userID, MessageIds: messageIDs})
	if err != nil {
		return nil, mapError(err)
	}
	for _, row := range rows {
		out[row.MessageID] = append(out[row.MessageID], ChannelReaction{MessageID: row.MessageID, Emoji: row.Emoji, CreatedAt: row.CreatedAt})
	}
	return out, nil
}

func (r channelStatsRepo) Stats(ctx context.Context, chatID int64, messageIDs []int64) (map[int64]PostStats, error) {
	out := make(map[int64]PostStats, len(messageIDs))
	if len(messageIDs) == 0 {
		return out, nil
	}
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	views, err := r.s.q.ListChannelViews(ctx, sqlcdb.ListChannelViewsParams{ChatID: chatID, MessageIds: messageIDs})
	if err != nil {
		return nil, mapError(err)
	}
	counts, err := r.s.q.ListChannelReactionCounts(ctx, sqlcdb.ListChannelReactionCountsParams{ChatID: chatID, MessageIds: messageIDs})
	if err != nil {
		return nil, mapError(err)
	}
	for _, id := range messageIDs {
		out[id] = PostStats{Reactions: []ReactionCount{}}
	}
	for _, v := range views {
		st := out[v.MessageID]
		st.Views = v.Views
		out[v.MessageID] = st
	}
	for _, c := range counts {
		st := out[c.MessageID]
		st.Reactions = append(st.Reactions, ReactionCount{Emoji: c.Emoji, Count: int(c.Count)})
		out[c.MessageID] = st
	}
	return out, nil
}

func (r channelStatsRepo) AddViews(ctx context.Context, chatID int64, messageIDs []int64) error {
	if len(messageIDs) == 0 {
		return nil
	}
	ids := slices.Clone(messageIDs)
	slices.Sort(ids)
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	return mapError(r.s.q.AddChannelViews(ctx, sqlcdb.AddChannelViewsParams{ChatID: chatID, MessageIds: slices.Compact(ids)}))
}

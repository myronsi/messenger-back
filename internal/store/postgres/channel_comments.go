package postgres

import (
	"context"
	"slices"
	"time"

	"github.com/myronsi/messenger-back/internal/store/postgres/sqlcdb"
)

var commentModerators = []Role{RoleOwner, RoleAdmin, RoleModerator}

type CommentBan struct {
	ChatID    int64
	UserID    int64
	BannedBy  *int64
	CreatedAt time.Time
}

type CommentSettings struct {
	Enabled  *bool
	SlowMode *int
}

type ChannelCommentRepository interface {
	Added(ctx context.Context, chatID int64, counted []int64) error
	Removed(ctx context.Context, chatID int64, counted []int64) error
	Counts(ctx context.Context, chatID int64, messageIDs []int64) (map[int64]int64, error)
	PostsWithoutComments(ctx context.Context, chatID int64, messageIDs []int64) (map[int64]bool, error)
	SetPostCommentsAs(ctx context.Context, chatID, actorID, messageID int64, enabled bool) error
	SetSettingsAs(ctx context.Context, chatID, actorID int64, s CommentSettings) (Chat, error)
	BanAs(ctx context.Context, chatID, actorID, userID int64) error
	UnbanAs(ctx context.Context, chatID, actorID, userID int64) (bool, error)
	BansAs(ctx context.Context, chatID, actorID int64, after *CommentBan, limit int) ([]CommentBan, error)
	Banned(ctx context.Context, chatID, userID int64) (bool, error)
	SetNotify(ctx context.Context, chatID, userID int64, notify bool) error
}

type channelCommentRepo struct{ s *Store }

var _ ChannelCommentRepository = channelCommentRepo{}

func (s *Store) ChannelComments() ChannelCommentRepository { return channelCommentRepo{s} }

func sortedUnique(ids []int64) []int64 {
	out := slices.Clone(ids)
	slices.Sort(out)
	return slices.Compact(out)
}

func (r channelCommentRepo) Added(ctx context.Context, chatID int64, counted []int64) error {
	if len(counted) == 0 {
		return nil
	}
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	return mapError(r.s.q.AddCommentCounts(ctx, sqlcdb.AddCommentCountsParams{ChatID: chatID, MessageIds: sortedUnique(counted)}))
}

func (r channelCommentRepo) Removed(ctx context.Context, chatID int64, counted []int64) error {
	if len(counted) == 0 {
		return nil
	}
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	return mapError(r.s.q.RemoveCommentCounts(ctx, sqlcdb.RemoveCommentCountsParams{ChatID: chatID, MessageIds: sortedUnique(counted)}))
}

func (r channelCommentRepo) Counts(ctx context.Context, chatID int64, messageIDs []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(messageIDs))
	if len(messageIDs) == 0 {
		return out, nil
	}
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListCommentCounts(ctx, sqlcdb.ListCommentCountsParams{ChatID: chatID, MessageIds: messageIDs})
	if err != nil {
		return nil, mapError(err)
	}
	for _, row := range rows {
		out[row.MessageID] = row.Count
	}
	return out, nil
}

func (r channelCommentRepo) PostsWithoutComments(ctx context.Context, chatID int64, messageIDs []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(messageIDs) == 0 {
		return out, nil
	}
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListPostsWithoutComments(ctx, sqlcdb.ListPostsWithoutCommentsParams{ChatID: chatID, MessageIds: messageIDs})
	if err != nil {
		return nil, mapError(err)
	}
	for _, id := range rows {
		out[id] = true
	}
	return out, nil
}

func (r channelCommentRepo) SetPostCommentsAs(ctx context.Context, chatID, actorID, messageID int64, enabled bool) error {
	return mapError(r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := actingIn(ctx, q, chatID, actorID, managers); err != nil {
			return err
		}
		if enabled {
			return q.TurnOnPostComments(ctx, sqlcdb.TurnOnPostCommentsParams{ChatID: chatID, MessageID: messageID})
		}
		return q.TurnOffPostComments(ctx, sqlcdb.TurnOffPostCommentsParams{ChatID: chatID, MessageID: messageID, TurnedOffBy: &actorID})
	}))
}

func (r channelCommentRepo) SetSettingsAs(ctx context.Context, chatID, actorID int64, s CommentSettings) (Chat, error) {
	var chat Chat
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := actingIn(ctx, q, chatID, actorID, managers); err != nil {
			return err
		}
		var slow *int32
		if s.SlowMode != nil {
			v := int32(min(max(*s.SlowMode, 0), 1<<30))
			slow = &v
		}
		row, err := q.SetCommentSettings(ctx, sqlcdb.SetCommentSettingsParams{ID: chatID, CommentsEnabled: s.Enabled, CommentSlowMode: slow})
		if err != nil {
			return err
		}
		chat = chatFrom(row)
		return nil
	})
	return chat, mapError(err)
}

func (r channelCommentRepo) BanAs(ctx context.Context, chatID, actorID, userID int64) error {
	return mapError(r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := actingIn(ctx, q, chatID, actorID, commentModerators); err != nil {
			return err
		}
		return q.BanCommenter(ctx, sqlcdb.BanCommenterParams{ChatID: chatID, UserID: userID, BannedBy: &actorID})
	}))
}

func (r channelCommentRepo) UnbanAs(ctx context.Context, chatID, actorID, userID int64) (bool, error) {
	var removed bool
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := actingIn(ctx, q, chatID, actorID, commentModerators); err != nil {
			return err
		}
		n, err := q.UnbanCommenter(ctx, sqlcdb.UnbanCommenterParams{ChatID: chatID, UserID: userID})
		removed = n > 0
		return err
	})
	return removed, mapError(err)
}

func (r channelCommentRepo) BansAs(ctx context.Context, chatID, actorID int64, after *CommentBan, limit int) ([]CommentBan, error) {
	var out []CommentBan
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := actingIn(ctx, q, chatID, actorID, commentModerators); err != nil {
			return err
		}
		p := sqlcdb.ListCommentBansParams{ChatID: chatID, MaxRows: clampLimit(limit)}
		if after != nil {
			p.AfterAt, p.AfterUser = &after.CreatedAt, &after.UserID
		}
		rows, err := q.ListCommentBans(ctx, p)
		if err != nil {
			return err
		}
		out = make([]CommentBan, len(rows))
		for i, row := range rows {
			out[i] = CommentBan{ChatID: row.ChatID, UserID: row.UserID, BannedBy: row.BannedBy, CreatedAt: row.CreatedAt}
		}
		return nil
	})
	return out, mapError(err)
}

func (r channelCommentRepo) Banned(ctx context.Context, chatID, userID int64) (bool, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	banned, err := r.s.q.IsCommentBanned(ctx, sqlcdb.IsCommentBannedParams{ChatID: chatID, UserID: userID})
	return banned, mapError(err)
}

func (r channelCommentRepo) SetNotify(ctx context.Context, chatID, userID int64, notify bool) error {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	n, err := r.s.q.SetNotifyComments(ctx, sqlcdb.SetNotifyCommentsParams{ChatID: chatID, UserID: userID, Notify: notify})
	if err != nil {
		return mapError(err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

type BlockedTag struct {
	Tag       string
	StaffRef  *string
	CreatedAt time.Time
}

type ChannelTopicRepository interface {
	SetTopicsAs(ctx context.Context, chatID, actorID int64, category *string, tags []string) (Chat, error)
	Blocked(ctx context.Context, tags []string) ([]string, error)
	Blocklist(ctx context.Context) ([]BlockedTag, error)
	Block(ctx context.Context, tag string, staffRef *string) (int64, error)
	Unblock(ctx context.Context, tag string) (bool, error)
	SetFlagsAs(ctx context.Context, chatID, actorID int64, sensitive, recommendable *bool) (Chat, error)
	SetSignPostsAs(ctx context.Context, chatID, actorID int64, sign bool) (Chat, error)
}

type channelTopicRepo struct{ s *Store }

var _ ChannelTopicRepository = channelTopicRepo{}

func (s *Store) ChannelTopics() ChannelTopicRepository { return channelTopicRepo{s} }

func (r channelTopicRepo) SetTopicsAs(ctx context.Context, chatID, actorID int64, category *string, tags []string) (Chat, error) {
	var chat Chat
	if tags == nil {
		tags = []string{}
	}
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := actingIn(ctx, q, chatID, actorID, managers); err != nil {
			return err
		}
		row, err := q.SetChannelTopics(ctx, sqlcdb.SetChannelTopicsParams{ID: chatID, Category: category, Tags: tags})
		if err != nil {
			return err
		}
		chat = chatFrom(row)
		return nil
	})
	return chat, mapError(err)
}

func (r channelTopicRepo) Blocked(ctx context.Context, tags []string) ([]string, error) {
	if len(tags) == 0 {
		return nil, nil
	}
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	out, err := r.s.q.BlockedTags(ctx, tags)
	return out, mapError(err)
}

func (r channelTopicRepo) Blocklist(ctx context.Context) ([]BlockedTag, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListTagBlocklist(ctx)
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]BlockedTag, len(rows))
	for i, row := range rows {
		out[i] = BlockedTag{Tag: row.Tag, StaffRef: row.StaffRef, CreatedAt: row.CreatedAt}
	}
	return out, nil
}

func (r channelTopicRepo) Block(ctx context.Context, tag string, staffRef *string) (int64, error) {
	var stripped int64
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := q.AddBlockedTag(ctx, sqlcdb.AddBlockedTagParams{Tag: tag, StaffRef: staffRef}); err != nil {
			return err
		}
		n, err := q.StripBlockedTag(ctx, tag)
		stripped = n
		return err
	})
	return stripped, mapError(err)
}

func (r channelTopicRepo) Unblock(ctx context.Context, tag string) (bool, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	n, err := r.s.q.RemoveBlockedTag(ctx, tag)
	return n > 0, mapError(err)
}

var owners = []Role{RoleOwner}

func (r channelTopicRepo) SetFlagsAs(ctx context.Context, chatID, actorID int64, sensitive, recommendable *bool) (Chat, error) {
	var chat Chat
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := actingIn(ctx, q, chatID, actorID, owners); err != nil {
			return err
		}
		row, err := q.SetChannelFlags(ctx, sqlcdb.SetChannelFlagsParams{ID: chatID, Sensitive: sensitive, Recommendable: recommendable})
		if err != nil {
			return err
		}
		chat = chatFrom(row)
		return nil
	})
	return chat, mapError(err)
}

func (r channelTopicRepo) SetSignPostsAs(ctx context.Context, chatID, actorID int64, sign bool) (Chat, error) {
	var chat Chat
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := actingIn(ctx, q, chatID, actorID, managers); err != nil {
			return err
		}
		row, err := q.SetSignPosts(ctx, sqlcdb.SetSignPostsParams{ID: chatID, SignPosts: sign})
		if err != nil {
			return err
		}
		chat = chatFrom(row)
		return nil
	})
	return chat, mapError(err)
}

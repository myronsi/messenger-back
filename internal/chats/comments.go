package chats

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func commentError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, postgres.ErrForbidden) {
		return fmt.Errorf("%w: only the owner, admins and moderators manage comments", ErrForbidden)
	}
	return notFoundOr(err)
}

func (s *Service) requireChannel(ctx context.Context, userID, chatID int64) error {
	if err := s.requireGroupMember(ctx, userID, chatID); err != nil {
		return err
	}
	chat, err := s.d.Store.Chats().Get(ctx, chatID)
	if err != nil {
		return notFoundOr(err)
	}
	if !chat.IsChannel() {
		return fmt.Errorf("%w: only channels have comments", ErrInvalid)
	}
	return nil
}

func (s *Service) SetCommentSettings(ctx context.Context, userID, chatID int64, enabled *bool, slowMode *int) (GroupView, error) {
	if err := s.allow(ctx, userID, moderation.ManageGroup, 0); err != nil {
		return GroupView{}, err
	}
	if slowMode != nil && !slices.Contains(messages.SlowModeIntervals, *slowMode) {
		return GroupView{}, fmt.Errorf("%w: comment_slow_mode must be one of %v", ErrInvalid, messages.SlowModeIntervals)
	}
	if err := s.requireChannel(ctx, userID, chatID); err != nil {
		return GroupView{}, err
	}
	if _, err := s.d.Store.ChannelComments().SetSettingsAs(ctx, chatID, userID, postgres.CommentSettings{Enabled: enabled, SlowMode: slowMode}); err != nil {
		return GroupView{}, groupError(err)
	}
	s.changed(ctx, chatID)
	return s.group(ctx, userID, chatID)
}

func (s *Service) SetCommentNotifications(ctx context.Context, userID, chatID int64, notify bool) error {
	if err := s.requireChannel(ctx, userID, chatID); err != nil {
		return err
	}
	return commentError(s.d.Store.ChannelComments().SetNotify(ctx, chatID, userID, notify))
}

func (s *Service) BanCommenter(ctx context.Context, userID, chatID, target int64) error {
	if err := s.requireChannel(ctx, userID, chatID); err != nil {
		return err
	}
	if _, err := s.d.Store.Users().Get(ctx, target); err != nil {
		return notFoundOr(err)
	}
	if target == userID {
		return fmt.Errorf("%w: you cannot ban yourself", ErrInvalid)
	}
	if p, err := s.d.Store.Chats().Participant(ctx, chatID, target); err == nil && (isManager(p.Role) || p.Role == postgres.RoleModerator) {
		return fmt.Errorf("%w: the owner, admins and moderators cannot be banned from commenting", ErrForbidden)
	}
	return commentError(s.d.Store.ChannelComments().BanAs(ctx, chatID, userID, target))
}

func (s *Service) UnbanCommenter(ctx context.Context, userID, chatID, target int64) error {
	if err := s.requireChannel(ctx, userID, chatID); err != nil {
		return err
	}
	_, err := s.d.Store.ChannelComments().UnbanAs(ctx, chatID, userID, target)
	return commentError(err)
}

func (s *Service) CommentBans(ctx context.Context, userID, chatID int64, after string, limit int) ([]Ban, string, error) {
	if err := s.requireChannel(ctx, userID, chatID); err != nil {
		return nil, "", err
	}
	var cursor *postgres.CommentBan
	if after != "" {
		c, err := parseBanCursor(after)
		if err != nil {
			return nil, "", ErrBadCursor
		}
		cursor = &postgres.CommentBan{ChatID: c.ChatID, UserID: c.UserID, CreatedAt: c.CreatedAt}
	}
	limit = max(1, min(limit, 100))
	rows, err := s.d.Store.ChannelComments().BansAs(ctx, chatID, userID, cursor, limit+1)
	if err != nil {
		return nil, "", commentError(err)
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		next = banCursor(postgres.ChatBan{ChatID: last.ChatID, UserID: last.UserID, CreatedAt: last.CreatedAt})
	}
	ids := make([]int64, len(rows))
	for i, b := range rows {
		ids[i] = b.UserID
	}
	views, err := s.d.Directory.ForViewer(ctx, userID, ids)
	if err != nil {
		return nil, "", unavailable(err)
	}
	out := make([]Ban, len(rows))
	for i, b := range rows {
		out[i] = Ban{Ban: postgres.ChatBan(b), User: views[b.UserID]}
	}
	return out, next, nil
}

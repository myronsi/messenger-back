package messages

import (
	"context"
	"errors"
	"fmt"

	"github.com/gocql/gocql"

	"github.com/myronsi/messenger-back/internal/publicnames"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

const PreviewPosts = 50

type Preview struct {
	ChatID int64
	Page   scylla.Page
}

func (s *Service) previewable(ctx context.Context, chatID, userID int64) (bool, error) {
	chat, err := s.d.Store.Chats().Get(ctx, chatID)
	if errors.Is(err, postgres.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !chat.IsChannel() || chat.PublicName == nil || chat.Suspended() {
		return false, nil
	}
	if ok, err := s.d.Audience.MaySee(ctx, userID, chat); err != nil || !ok {
		return false, err
	}
	banned, err := s.d.Store.Sharing().Banned(ctx, chatID, userID)
	if err != nil {
		return false, err
	}
	return !banned, nil
}

func (s *Service) PreviewChannel(ctx context.Context, userID int64, name string, limit int) (Preview, error) {
	if !publicnames.Valid(name) {
		return Preview{}, ErrNotFound
	}
	owner, err := s.d.Store.Sharing().PublicName(ctx, name)
	if errors.Is(err, postgres.ErrNotFound) {
		return Preview{}, ErrNotFound
	}
	if err != nil {
		return Preview{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if owner.ChatID == nil {
		return Preview{}, ErrNotFound
	}
	chatID := *owner.ChatID
	ok, err := s.previewable(ctx, chatID, userID)
	if err != nil {
		return Preview{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !ok {
		return Preview{}, ErrNotFound
	}
	if limit <= 0 || limit > PreviewPosts {
		limit = PreviewPosts
	}
	p, err := s.d.Messages.Page(ctx, scylla.PageQuery{ChatID: chatID, Viewer: userID, Limit: limit})
	if err != nil {
		return Preview{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	p.HasOlder, p.HasNewer = false, false
	return Preview{ChatID: chatID, Page: p}, nil
}

func (s *Service) readerPage(ctx context.Context, userID int64, q scylla.PageQuery) (scylla.Page, error) {
	p, err := s.History(ctx, userID, q)
	if !errors.Is(err, ErrNotFound) || q.Lane != 0 {
		return p, err
	}
	member, merr := s.IsMember(ctx, q.ChatID, userID)
	if merr != nil {
		return scylla.Page{}, fmt.Errorf("%w: %w", ErrUnavailable, merr)
	}
	if member {
		return p, err
	}
	ok, perr := s.previewable(ctx, q.ChatID, userID)
	if perr != nil {
		return scylla.Page{}, fmt.Errorf("%w: %w", ErrUnavailable, perr)
	}
	if !ok {
		return p, err
	}
	q.Viewer = userID
	p, err = s.d.Messages.Page(ctx, q)
	if errors.Is(err, scylla.ErrNotFound) {
		return scylla.Page{}, ErrNotFound
	}
	if err != nil {
		return scylla.Page{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return p, nil
}

func (s *Service) previewAttachment(ctx context.Context, viewerID, chatID, messageID int64, attachment gocql.UUID) (bool, error) {
	member, err := s.IsMember(ctx, chatID, viewerID)
	if err != nil || member {
		return false, err
	}
	ok, err := s.previewable(ctx, chatID, viewerID)
	if err != nil || !ok {
		return false, err
	}
	m, err := s.message(ctx, chatID, messageID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if m.Deleted || m.Lane() != 0 {
		return false, nil
	}
	for _, a := range m.AttachmentIDs() {
		if a == attachment {
			return true, nil
		}
	}
	return false, nil
}

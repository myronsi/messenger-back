package messages

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/myronsi/messenger-back/internal/store/scylla"
)

func (s *Service) appForwardSource(ctx context.Context, userID int64, ref ForwardRef) (*forwardSource, error) {
	ok, err := s.Visible(ctx, userID, ref.ChatID, ref.MessageID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !ok {
		return nil, ErrNotFound
	}
	src, err := s.message(ctx, ref.ChatID, ref.MessageID)
	if err != nil {
		return nil, err
	}
	if src.Type == scylla.TypeSystem || src.Deleted {
		return nil, invalid("this message cannot be forwarded")
	}
	origin := src.Forwarded
	if origin == nil {
		name, err := s.senderName(ctx, src.SenderID)
		if err != nil {
			return nil, err
		}
		if src.SenderID == nil && src.Import != nil {
			name = src.Import.SenderName
		}
		origin = &scylla.Forwarded{MessageID: src.ID, SenderID: src.SenderID, SenderName: name}
		if src.ThreadRootID == nil {
			if chat, err := s.d.Store.Chats().Get(ctx, ref.ChatID); err == nil && chat.IsChannel() && chat.Name != nil {
				origin.SenderID, origin.SenderName = nil, *chat.Name
				if chat.SignPosts && name != "" {
					origin.SenderName = *chat.Name + " · " + name
				}
			}
		}
	}
	return &forwardSource{msg: src, origin: origin}, nil
}

func (s *Service) switchedMeanwhile(ctx context.Context, m scylla.Message) error {
	chat, err := s.d.Store.Chats().Get(ctx, m.ChatID)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !chat.Encrypted() {
		return nil
	}
	if err := s.d.Messages.Delete(ctx, m.ChatID, m.ID); err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if err := s.unlink(ctx, m); err != nil {
		return err
	}
	return ErrChatEncrypted
}

func (s *Service) editSwitchedMeanwhile(ctx context.Context, before scylla.Message, at time.Time) error {
	chat, err := s.d.Store.Chats().Get(ctx, before.ChatID)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !chat.Encrypted() {
		return nil
	}
	old := ""
	if before.Content != nil {
		old = *before.Content
	}
	if err := s.d.Messages.Edit(ctx, before.ChatID, before.ID, old, at, before.Mentions, before.MentionsAll); err != nil && !errors.Is(err, scylla.ErrNotFound) {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return ErrChatEncrypted
}

package media

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

const (
	PurposeKeyBundle   = "key_bundle"
	MaxKeyBundle       = 100 << 20
	KeyBundleRetention = 30 * 24 * time.Hour
)

var ErrBundleTarget = fmt.Errorf("%w: a key bundle goes to another member of an end-to-end encrypted group", ErrNoAccess)

type ChatLookup interface {
	Get(ctx context.Context, id int64) (postgres.Chat, error)
}

type BundleTarget struct {
	ChatID      int64
	RecipientID int64
}

func (s *Service) checkBundleTarget(ctx context.Context, uploaderID int64, t BundleTarget) error {
	if t.ChatID <= 0 || t.RecipientID <= 0 {
		return fmt.Errorf("%w: a key bundle needs chat_id and recipient_id", ErrInvalid)
	}
	if t.RecipientID == uploaderID || s.o.Chats == nil || s.o.Membership == nil {
		return ErrBundleTarget
	}
	chat, err := s.o.Chats.Get(ctx, t.ChatID)
	if errors.Is(err, postgres.ErrNotFound) {
		return ErrBundleTarget
	}
	if err != nil {
		return err
	}
	if chat.Type != postgres.ChatGroup || chat.IsChannel() || !chat.Encrypted() {
		return ErrBundleTarget
	}
	ok, err := s.bothMembers(ctx, t.ChatID, uploaderID, t.RecipientID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrBundleTarget
	}
	return nil
}

func (s *Service) bothMembers(ctx context.Context, chatID, a, b int64) (bool, error) {
	for _, uid := range []int64{a, b} {
		ok, err := s.o.Membership.IsMember(ctx, chatID, uid)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

func (s *Service) canSeeBundle(ctx context.Context, viewerID int64, a postgres.Attachment) (bool, error) {
	if a.UploaderID == nil || a.RecipientID == nil || a.ChatID == nil || s.o.Membership == nil {
		return false, nil
	}
	if viewerID != *a.UploaderID && viewerID != *a.RecipientID {
		return false, nil
	}
	if time.Since(a.CreatedAt) > KeyBundleRetention {
		return false, nil
	}
	return s.bothMembers(ctx, *a.ChatID, *a.UploaderID, *a.RecipientID)
}

func (s *Service) collectKeyBundles(ctx context.Context, batch int) (int, error) {
	ids, err := s.o.Attachments.ExpiredKeyBundles(ctx, time.Now().Add(-KeyBundleRetention), batch)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		keys, err := s.o.Attachments.Delete(ctx, id)
		if errors.Is(err, postgres.ErrNotFound) {
			continue
		}
		if err != nil {
			return n, err
		}
		for _, k := range keys {
			if err := s.o.Storage.Delete(ctx, k); err != nil {
				s.o.Log.WarnContext(ctx, "delete key bundle object", "error", err)
			}
		}
		n++
	}
	return n, nil
}

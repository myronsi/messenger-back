package chats

import (
	"context"
	"errors"
	"fmt"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

var (
	ErrE2EEDisabled     = errors.New("end-to-end encryption is not enabled on this server")
	ErrE2EENotReady     = fmt.Errorf("%w: end-to-end encryption setup must be finished first", ErrConflict)
	ErrOnboardingClosed = errors.New("end-to-end encryption onboarding is stopped on this server")
)

type E2EEReadiness interface {
	Ready(ctx context.Context, userIDs []int64) (bool, error)
	ReadyUsers(ctx context.Context, userIDs []int64) (map[int64]bool, error)
}

type OnboardingSwitch interface {
	OnboardingStopped() bool
}

func (s *Service) onboardingStopped() bool {
	o, ok := s.d.E2EE.(OnboardingSwitch)
	return ok && o.OnboardingStopped()
}

func (s *Service) Encrypt(ctx context.Context, userID, chatID int64) (View, error) {
	if s.d.E2EE == nil {
		return View{}, ErrE2EEDisabled
	}
	chat, err := s.d.Store.Chats().Get(ctx, chatID)
	if err != nil {
		return View{}, notFoundOr(err)
	}
	ps, err := s.d.Store.Chats().Participants(ctx, chatID)
	if err != nil {
		return View{}, unavailable(err)
	}
	members := make([]int64, 0, len(ps))
	member := false
	for _, p := range ps {
		members = append(members, p.UserID)
		member = member || p.UserID == userID
	}
	if !member {
		return View{}, ErrNotFound
	}
	if chat.Type == postgres.ChatGroup {
		if err := s.encryptGroup(ctx, userID, chat); err != nil {
			return View{}, err
		}
		return s.Get(ctx, userID, chatID)
	}
	if chat.Type != postgres.ChatDirect {
		return View{}, fmt.Errorf("%w: only direct chats can be end-to-end encrypted", ErrConflict)
	}
	if chat.EncryptedSince == nil {
		if s.onboardingStopped() {
			return View{}, ErrOnboardingClosed
		}
		ready, err := s.d.E2EE.Ready(ctx, members)
		if err != nil {
			return View{}, unavailable(err)
		}
		if !ready {
			return View{}, ErrE2EENotReady
		}
	}
	chat, switched, err := s.d.Store.Chats().Encrypt(ctx, chatID)
	if errors.Is(err, postgres.ErrConflict) {
		return View{}, fmt.Errorf("%w: only direct chats can be end-to-end encrypted", ErrConflict)
	} else if err != nil {
		return View{}, notFoundOr(err)
	}
	if switched {
		s.encryptionEnabled(ctx, chat, userID, members, nil)
	}
	return s.Get(ctx, userID, chatID)
}

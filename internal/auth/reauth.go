package auth

import (
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

const ReauthGrantTTL = 5 * time.Minute

func (s *Service) Reauthenticate(ctx context.Context, uid int64, sessionID uuid.UUID, password, recoveryVerifier, code string) (time.Duration, error) {
	if err := s.recoveryChangesAllowed(ctx, uid); err != nil && !errors.Is(err, postgres.ErrNotFound) {
		return 0, err
	}
	switch {
	case password != "" && recoveryVerifier != "":
		return 0, ErrInvalidCredentials
	case recoveryVerifier != "":
		if err := s.verifyRecoveryVerifier(ctx, uid, recoveryVerifier); err != nil {
			return 0, err
		}
	default:
		if _, err := s.verifyPassword(ctx, uid, password); err != nil {
			return 0, err
		}
	}
	if err := s.reauthSecondFactor(ctx, uid, code); err != nil {
		return 0, err
	}
	if err := s.cache.Grant(ctx, sessionID, uid, ReauthGrantTTL); err != nil {
		s.log.WarnContext(ctx, "re-auth grant not stored", "err", err)
		return 0, nil
	}
	return ReauthGrantTTL, nil
}

func (s *Service) openSignInGrant(ctx context.Context, sessionID uuid.UUID, uid int64) {
	err := s.recoveryChangesAllowed(ctx, uid)
	switch {
	case errors.Is(err, ErrRecoveryLocked):
		return
	case err != nil && !errors.Is(err, postgres.ErrNotFound):
		s.log.WarnContext(ctx, "re-auth grant not opened after sign-in", "err", err)
		return
	}
	if err = s.cache.GrantSignIn(ctx, sessionID, uid, ReauthGrantTTL); err != nil {
		s.log.WarnContext(ctx, "re-auth grant not opened after sign-in", "err", err)
	}
}

func (s *Service) ReauthGranted(ctx context.Context, uid int64, sessionID uuid.UUID) (bool, error) {
	return s.cache.Granted(ctx, sessionID, uid)
}

func (s *Service) reauthSecondFactor(ctx context.Context, uid int64, code string) error {
	st, err := s.store.SecuritySettings().Get(ctx, uid)
	if err != nil {
		return err
	}
	if !st.TwoFactorEnabled {
		return nil
	}
	if strings.TrimSpace(code) == "" {
		return ErrTwoFactorRequired
	}
	attempt, err := s.allow(ctx, limitCheck{RuleTwoFAUser, fmt.Sprint(uid)})
	if err != nil {
		return err
	}
	ok, _, err := s.checkSecondFactor(ctx, uid, st, code)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidTwoFactorCode
	}
	attempt.release(ctx)
	return nil
}

func (s *Service) verifyRecoveryVerifier(ctx context.Context, uid int64, verifier string) error {
	attempt, err := s.allow(ctx, limitCheck{RuleRecoveryVerifierU, fmt.Sprint(uid)})
	if err != nil {
		return err
	}
	stored, err := s.store.RecoveryKeys().Get(ctx, uid)
	if err != nil {
		return err
	}
	want := strings.Repeat("0", 64)
	if stored.Hash != nil && stored.Kind != nil && *stored.Kind == postgres.RecoveryKeyDevice {
		want = *stored.Hash
	}
	given := s.recoveryVerifierHash(verifier)
	if !validRecoveryVerifier(verifier) || !hmac.Equal([]byte(given), []byte(want)) {
		return ErrInvalidCredentials
	}
	attempt.release(ctx)
	return nil
}

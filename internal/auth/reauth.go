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

const (
	ReauthGrantTTL         = 5 * time.Minute
	DefaultStrongFactorAge = 24 * time.Hour
)

func (s *Service) Reauthenticate(ctx context.Context, uid int64, sessionID uuid.UUID, password, recoveryVerifier, code string) (time.Duration, error) {
	if err := s.recoveryChangesAllowed(ctx, uid); err != nil && !errors.Is(err, postgres.ErrNotFound) {
		return 0, err
	}
	strong := false
	switch {
	case password != "" && recoveryVerifier != "":
		return 0, ErrInvalidCredentials
	case recoveryVerifier != "":
		keySetAt, err := s.verifyRecoveryVerifier(ctx, uid, recoveryVerifier)
		if err != nil {
			return 0, err
		}
		strong = s.oldEnough(keySetAt)
	default:
		if _, err := s.verifyPassword(ctx, uid, password); err != nil {
			return 0, err
		}
	}
	st, err := s.reauthSecondFactor(ctx, uid, code)
	if err != nil {
		return 0, err
	}
	strong = strong || s.strongTwoFactor(st)
	grant := s.cache.Grant
	if strong {
		grant = s.cache.GrantStrong
	}
	if err := grant(ctx, sessionID, uid, ReauthGrantTTL); err != nil {
		s.log.WarnContext(ctx, "re-auth grant not stored", "err", err)
		return 0, nil
	}
	return ReauthGrantTTL, nil
}

func (s *Service) oldEnough(at *time.Time) bool {
	return at != nil && !s.now().Before(at.Add(s.strongFactorAge))
}

func (s *Service) strongTwoFactor(st postgres.SecuritySettings) bool {
	return st.TwoFactorEnabled && s.oldEnough(st.TwoFactorEnabledAt)
}

func (s *Service) openSignInGrant(ctx context.Context, sessionID uuid.UUID, uid int64, strong bool) {
	err := s.recoveryChangesAllowed(ctx, uid)
	switch {
	case errors.Is(err, ErrRecoveryLocked):
		return
	case err != nil && !errors.Is(err, postgres.ErrNotFound):
		s.log.WarnContext(ctx, "re-auth grant not opened after sign-in", "err", err)
		return
	}
	if err = s.cache.GrantSignIn(ctx, sessionID, uid, strong, ReauthGrantTTL); err != nil {
		s.log.WarnContext(ctx, "re-auth grant not opened after sign-in", "err", err)
	}
}

func (s *Service) ReauthGranted(ctx context.Context, uid int64, sessionID uuid.UUID) (bool, error) {
	return s.cache.Granted(ctx, sessionID, uid)
}

func (s *Service) StrongReauthGranted(ctx context.Context, uid int64, sessionID uuid.UUID) (bool, error) {
	return s.cache.StrongGranted(ctx, sessionID, uid)
}

func (s *Service) reauthSecondFactor(ctx context.Context, uid int64, code string) (postgres.SecuritySettings, error) {
	st, err := s.store.SecuritySettings().Get(ctx, uid)
	if err != nil {
		return st, err
	}
	if !st.TwoFactorEnabled {
		return st, nil
	}
	if strings.TrimSpace(code) == "" {
		return st, ErrTwoFactorRequired
	}
	attempt, err := s.allow(ctx, limitCheck{RuleTwoFAUser, fmt.Sprint(uid)})
	if err != nil {
		return st, err
	}
	ok, _, err := s.checkSecondFactor(ctx, uid, st, code)
	if err != nil {
		return st, err
	}
	if !ok {
		return st, ErrInvalidTwoFactorCode
	}
	attempt.release(ctx)
	return st, nil
}

func (s *Service) verifyRecoveryVerifier(ctx context.Context, uid int64, verifier string) (*time.Time, error) {
	attempt, err := s.allow(ctx, limitCheck{RuleRecoveryVerifierU, fmt.Sprint(uid)})
	if err != nil {
		return nil, err
	}
	stored, err := s.store.RecoveryKeys().Get(ctx, uid)
	if err != nil {
		return nil, err
	}
	want := strings.Repeat("0", 64)
	if stored.Hash != nil && stored.Kind != nil && *stored.Kind == postgres.RecoveryKeyDevice {
		want = *stored.Hash
	}
	given := s.recoveryVerifierHash(verifier)
	if !validRecoveryVerifier(verifier) || !hmac.Equal([]byte(given), []byte(want)) {
		return nil, ErrInvalidCredentials
	}
	attempt.release(ctx)
	return stored.CreatedAt, nil
}

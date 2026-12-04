package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func (s *Service) Reauthenticate(ctx context.Context, uid int64, password, code string) error {
	if err := s.recoveryChangesAllowed(ctx, uid); err != nil && !errors.Is(err, postgres.ErrNotFound) {
		return err
	}
	if _, err := s.verifyPassword(ctx, uid, password); err != nil {
		return err
	}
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

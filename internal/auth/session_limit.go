package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

const PendingLoginTTL = 5 * time.Minute

type SessionLimitError struct {
	PendingLogin string
	ExpiresIn    time.Duration
	Sessions     []postgres.Session
}

func (e *SessionLimitError) Error() string { return "session limit reached" }

type sessionEvent struct {
	Type    string         `json:"type"`
	Details map[string]any `json:"details,omitempty"`
}

type qrCompletion struct {
	IDHash   string `json:"id_hash"`
	PollHash string `json:"poll_hash"`
}

type sessionStart struct {
	UserID           int64                       `json:"user_id"`
	Proof            string                      `json:"proof,omitempty"`
	RecoveryCodeHash string                      `json:"recovery_code_hash,omitempty"`
	Passkey          *postgres.PasskeyLoginProof `json:"passkey,omitempty"`
	QR               *qrCompletion               `json:"qr,omitempty"`
	Events           []sessionEvent              `json:"events,omitempty"`
	DeviceKey        string                      `json:"device_key,omitempty"`
	Deadline         time.Time                   `json:"deadline"`
	uncapped         bool
}

func (s *Service) openSession(ctx context.Context, c Client, u postgres.User, st sessionStart, replace *uuid.UUID) (*TokenSet, error) {
	settings, err := s.store.SecuritySettings().Get(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	refresh, hash, err := newRefreshToken()
	if err != nil {
		return nil, err
	}
	n := postgres.NewSession{
		Passkey:             st.Passkey,
		PasswordFingerprint: st.Proof, RecoveryCodeHash: st.RecoveryCodeHash, UserID: u.ID, RefreshTokenHash: hash, UserAgent: c.agentPtr(), IP: c.ipPtr(), Location: s.geo.Lookup(c.IP),
		DeviceKeyThumbprint: c.deviceKeyThumbprint(),
		ExpiresAt:           s.now().Add(time.Duration(settings.SessionDurationDays) * 24 * time.Hour),
		Replace:             replace,
	}
	if !st.uncapped {
		n.MaxActive = s.maxSessions
	}
	sess, err := s.store.Sessions().Create(ctx, n)
	switch {
	case errors.Is(err, postgres.ErrSessionLimit):
		return nil, s.sessionLimit(ctx, c, st)
	case errors.Is(err, postgres.ErrConflict):
		return nil, ErrInvalidCredentials
	case errors.Is(err, postgres.ErrNotFound) && st.RecoveryCodeHash != "":
		return nil, ErrInvalidTwoFactorCode
	case err != nil:
		return nil, err
	}
	access, accessExp, err := s.accessToken(sess.ID, u.ID)
	if err != nil {
		return nil, err
	}
	for _, e := range st.Events {
		s.event(ctx, u.ID, e.Type, c, e.Details)
	}
	return &TokenSet{
		AccessToken: access, AccessExpiresAt: accessExp,
		RefreshToken: refresh, RefreshExpiresAt: sess.ExpiresAt,
		SessionID: sess.ID, User: u,
	}, nil
}

func (s *Service) pendingLoginKey(token string) string {
	return s.ns + ":pendinglogin:" + digest(token)
}

func (s *Service) sessionLimit(ctx context.Context, c Client, st sessionStart) error {
	sessions, err := s.store.Sessions().ListActive(ctx, st.UserID)
	if err != nil {
		return err
	}
	if st.Deadline.IsZero() {
		st.Deadline = s.now().Add(PendingLoginTTL)
	}
	ttl := st.Deadline.Sub(s.now())
	if ttl <= 0 {
		return ErrInvalidChallenge
	}
	st.DeviceKey = c.deviceKeyThumbprint()
	token, err := randomToken(32)
	if err != nil {
		return err
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err = s.proofs.Set(ctx, s.pendingLoginKey(token), data, ttl).Err(); err != nil {
		return fmt.Errorf("store pending login: %w", err)
	}
	s.event(ctx, st.UserID, "session_limit_reached", c, nil)
	return &SessionLimitError{PendingLogin: token, ExpiresIn: ttl, Sessions: sessions}
}

func (s *Service) ResolveSessionLimit(ctx context.Context, c Client, pending string, revoke uuid.UUID) (*TokenSet, error) {
	if err := s.take(ctx, RuleSessionLimitIP, c.ipString()); err != nil {
		return nil, err
	}
	if len(pending) < 32 || len(pending) > 128 {
		return nil, ErrInvalidChallenge
	}
	data, err := s.proofs.GetDel(ctx, s.pendingLoginKey(pending)).Bytes()
	if errors.Is(err, goredis.Nil) {
		return nil, ErrInvalidChallenge
	}
	if err != nil {
		return nil, fmt.Errorf("read pending login: %w", err)
	}
	var st sessionStart
	if err = json.Unmarshal(data, &st); err != nil || !st.Deadline.After(s.now()) || st.DeviceKey != c.deviceKeyThumbprint() {
		return nil, ErrInvalidChallenge
	}
	u, err := s.store.Users().Get(ctx, st.UserID)
	if err != nil {
		return nil, err
	}
	var ts *TokenSet
	if st.QR != nil {
		ts, err = s.completeQRLogin(ctx, c, u, st, &revoke)
	} else {
		ts, err = s.openSession(ctx, c, u, st, &revoke)
	}
	if err != nil {
		return nil, err
	}
	replaced, err := s.store.Sessions().Get(ctx, revoke)
	if err != nil || replaced.UserID != u.ID || replaced.RevokedAt == nil {
		return ts, nil
	}
	if err = s.revokeInCache(ctx, revoke); err != nil {
		s.log.WarnContext(ctx, "replaced session not revoked in the cache", "err", err)
	}
	s.event(ctx, u.ID, "session_revoked", c, map[string]any{"session_id": revoke, "reason": "session_limit"})
	return ts, nil
}

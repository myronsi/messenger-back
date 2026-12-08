package auth

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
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
	IDHash    string    `json:"id_hash"`
	PollHash  string    `json:"poll_hash"`
	ExpiresAt time.Time `json:"expires_at"`
}

type sessionStart struct {
	UserID           int64                       `json:"user_id"`
	Proof            string                      `json:"proof,omitempty"`
	RecoveryCodeHash string                      `json:"recovery_code_hash,omitempty"`
	Passkey          *postgres.PasskeyLoginProof `json:"passkey,omitempty"`
	QR               *qrCompletion               `json:"qr,omitempty"`
	Events           []sessionEvent              `json:"events,omitempty"`
	DeviceKey        string                      `json:"device_key,omitempty"`
	Reauth           bool                        `json:"reauth,omitempty"`
	StrongReauth     bool                        `json:"strong_reauth,omitempty"`
	Deadline         time.Time                   `json:"deadline"`
	uncapped         bool
	qrPoll           string
}

var errNoQRLimit = errors.New("no QR session limit answer")

func qrLimitSealer(pollToken string) (*Sealer, error) {
	key, err := hkdf.Key(sha256.New, []byte(pollToken), nil, "qr-session-limit", 32)
	if err != nil {
		return nil, err
	}
	return NewSealer(key)
}

func (s *Service) qrSessionLimit(ctx context.Context, c Client, st sessionStart) error {
	key := s.qrLimitKey(st.QR.IDHash)
	if err := s.repeatQRSessionLimit(ctx, key, st); !errors.Is(err, errNoQRLimit) {
		return err
	}
	err := s.pendingLogin(ctx, c, st)
	var limit *SessionLimitError
	if !errors.As(err, &limit) {
		return err
	}
	sealer, err := qrLimitSealer(st.qrPoll)
	var sealed string
	if err == nil {
		sealed, err = sealer.Seal(limit.PendingLogin, st.QR.IDHash)
	}
	first := false
	if err == nil {
		first, err = s.proofs.SetNX(ctx, key, sealed, max(limit.ExpiresIn, time.Second)).Result()
	}
	if err == nil && first {
		s.event(ctx, st.UserID, "session_limit_reached", c, nil)
		return limit
	}
	if delErr := s.proofs.Del(ctx, s.pendingLoginKey(limit.PendingLogin)).Err(); delErr != nil {
		s.log.WarnContext(ctx, "unanswered pending login not removed", "err", delErr)
	}
	if err != nil {
		return fmt.Errorf("mark QR session limit: %w", err)
	}
	if err = s.repeatQRSessionLimit(ctx, key, st); errors.Is(err, errNoQRLimit) {
		return ErrInvalidChallenge
	}
	return err
}

func (s *Service) repeatQRSessionLimit(ctx context.Context, key string, st sessionStart) error {
	sealed, err := s.proofs.Get(ctx, key).Result()
	if errors.Is(err, goredis.Nil) {
		return errNoQRLimit
	}
	if err != nil {
		return fmt.Errorf("read QR session limit: %w", err)
	}
	sealer, err := qrLimitSealer(st.qrPoll)
	if err != nil {
		return err
	}
	token, err := sealer.Open(sealed, st.QR.IDHash)
	if err != nil {
		return ErrInvalidChallenge
	}
	ttl, err := s.proofs.PTTL(ctx, s.pendingLoginKey(token)).Result()
	if err != nil {
		return fmt.Errorf("read pending login: %w", err)
	}
	if ttl <= 0 {
		return ErrInvalidChallenge
	}
	sessions, err := s.store.Sessions().ListActive(ctx, st.UserID)
	if err != nil {
		return err
	}
	return &SessionLimitError{PendingLogin: token, ExpiresIn: ttl, Sessions: sessions}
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
	var limit *postgres.SessionLimitError
	switch {
	case errors.As(err, &limit):
		if limit.Replaced {
			s.signedOutForLimit(ctx, c, u.ID, *replace)
		}
		return nil, s.sessionLimit(ctx, c, st)
	case errors.Is(err, postgres.ErrConflict):
		return nil, ErrInvalidCredentials
	case errors.Is(err, postgres.ErrNotFound) && st.RecoveryCodeHash != "":
		return nil, ErrInvalidTwoFactorCode
	case err != nil:
		return nil, err
	}
	if sess.Replaced {
		s.signedOutForLimit(ctx, c, u.ID, *replace)
	}
	access, accessExp, err := s.accessToken(sess.ID, u.ID)
	if err != nil {
		return nil, err
	}
	for _, e := range st.Events {
		s.event(ctx, u.ID, e.Type, c, e.Details)
	}
	if st.Reauth {
		s.openSignInGrant(ctx, sess.ID, u.ID, st.StrongReauth)
	}
	return &TokenSet{
		AccessToken: access, AccessExpiresAt: accessExp,
		RefreshToken: refresh, RefreshExpiresAt: sess.ExpiresAt,
		SessionID: sess.ID, User: u,
	}, nil
}

func (s *Service) signedOutForLimit(ctx context.Context, c Client, uid int64, id uuid.UUID) {
	if err := s.revokeInCache(ctx, id); err != nil {
		s.log.WarnContext(ctx, "replaced session not revoked in the cache", "err", err)
	}
	s.event(ctx, uid, "session_revoked", c, map[string]any{"session_id": id, "reason": "session_limit"})
}

func (s *Service) qrLimitKey(idHash string) string {
	return s.ns + ":qrlimit:" + idHash
}

func (s *Service) pendingLoginKey(token string) string {
	return s.ns + ":pendinglogin:" + digest(token)
}

func (s *Service) sessionLimit(ctx context.Context, c Client, st sessionStart) error {
	err := s.pendingLogin(ctx, c, st)
	var limit *SessionLimitError
	if errors.As(err, &limit) {
		s.event(ctx, st.UserID, "session_limit_reached", c, nil)
	}
	return err
}

func (s *Service) pendingLogin(ctx context.Context, c Client, st sessionStart) error {
	sessions, err := s.store.Sessions().ListActive(ctx, st.UserID)
	if err != nil {
		return err
	}
	now := s.now()
	if st.Deadline.IsZero() {
		st.Deadline = now.Add(PendingLoginTTL)
	}
	ttl := st.Deadline.Sub(now)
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
	if st.QR != nil {
		return s.completeQRLogin(ctx, c, u, st, &revoke)
	}
	return s.openSession(ctx, c, u, st, &revoke)
}

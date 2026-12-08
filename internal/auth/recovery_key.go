package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

var ErrRecoveryLocked = postgres.ErrRecoveryLocked
var ErrRecoveryKey = errors.New("invalid username, recovery key or second factor")

// NewRecoveryKey generates 160 random bits, grouped for printing/password managers.
// Plaintext keys are returned once to the owner and never persisted or logged.
func NewRecoveryKey() string {
	raw := make([]byte, 20)
	rand.Read(raw)
	text := base32.StdEncoding.EncodeToString(raw)
	groups := make([]string, 0, 8)
	for i := 0; i < len(text); i += 4 {
		groups = append(groups, text[i:i+4])
	}
	return strings.Join(groups, "-")
}

func normalizeRecoveryKey(key string) (string, bool) {
	if len(key) > 128 {
		return "", false
	}
	key = strings.ToUpper(strings.NewReplacer("-", "", " ", "", "\t", "", "\n", "", "\r", "").Replace(key))
	if len(key) != 32 {
		return "", false
	}
	for _, c := range key {
		if (c < 'A' || c > 'Z') && (c < '2' || c > '7') {
			return "", false
		}
	}
	return key, true
}

func (s *Service) recoveryKeyHash(key string) string {
	h := hmac.New(sha256.New, s.pepper)
	h.Write([]byte("account-recovery-key:v1:" + key))
	return hex.EncodeToString(h.Sum(nil))
}
func (s *Service) newRecoveryKey() (string, string) {
	key := NewRecoveryKey()
	normalized, _ := normalizeRecoveryKey(key)
	return key, s.recoveryKeyHash(normalized)
}

func validRecoveryVerifier(v string) bool {
	if len(v) != 43 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(v)
	return err == nil && len(raw) == 32 && base64.RawURLEncoding.EncodeToString(raw) == v
}

func (s *Service) recoveryVerifierHash(v string) string {
	h := hmac.New(sha256.New, s.pepper)
	h.Write([]byte("account-recovery-verifier:v1:" + v))
	return hex.EncodeToString(h.Sum(nil))
}

func optional(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func (s *Service) issueRecoveryKey(verifier string) (string, postgres.RecoveryKeyHash, error) {
	if verifier == "" {
		key, hash := s.newRecoveryKey()
		return key, postgres.RecoveryKeyHash{Hash: hash, Kind: postgres.RecoveryKeyServer}, nil
	}
	if !validRecoveryVerifier(verifier) {
		return "", postgres.RecoveryKeyHash{}, &ValidationError{"recovery_verifier", "must be 32 bytes in unpadded base64url"}
	}
	return "", postgres.RecoveryKeyHash{Hash: s.recoveryVerifierHash(verifier), Kind: postgres.RecoveryKeyDevice}, nil
}

func (s *Service) recoveryProofMatches(proof, want string) bool {
	byVerifier := validRecoveryVerifier(proof) && hmac.Equal([]byte(s.recoveryVerifierHash(proof)), []byte(want))
	normalized, ok := normalizeRecoveryKey(proof)
	byKey := ok && hmac.Equal([]byte(s.recoveryKeyHash(normalized)), []byte(want))
	return byVerifier || byKey
}

type RecoveryKeyStatus struct {
	Exists      bool       `json:"exists"`
	Kind        *string    `json:"kind"`
	CreatedAt   *time.Time `json:"created_at"`
	LockedUntil *time.Time `json:"locked_until"`
}

func (s *Service) RecoveryKeyStatus(ctx context.Context, p Principal) (RecoveryKeyStatus, error) {
	key, err := s.store.RecoveryKeys().Get(ctx, p.UserID)
	return RecoveryKeyStatus{key.Hash != nil, key.Kind, key.CreatedAt, key.LockedUntil}, err
}

// recoveryFactor leaves backup-code consumption to the password/key transaction.
// The sealed secret is compared again under lock so concurrent 2FA changes cannot
// downgrade the proof. TOTP replay claims are deliberately fail-closed. Callers
// verify every other credential first: a missing code answers ErrTwoFactorRequired,
// which reveals that two-factor is on, and must come before any single-use proof is consumed.
func (s *Service) recoveryFactor(ctx context.Context, uid int64, st postgres.SecuritySettings, code string) (*string, error) {
	if !st.TwoFactorEnabled {
		return nil, nil
	}
	if strings.TrimSpace(code) == "" {
		return nil, ErrTwoFactorRequired
	}
	if IsRecoveryCode(code) {
		hash := HashRecoveryCode(code)
		ok, err := s.store.SecuritySettings().HasRecoveryCode(ctx, uid, hash)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrRecoveryKey
		}
		return &hash, nil
	}
	ok, _, err := s.checkSecondFactor(ctx, uid, st, code)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrRecoveryKey
	}
	return nil, nil
}

func (s *Service) limitedRecoveryFactor(ctx context.Context, uid int64, st postgres.SecuritySettings, code string) (*string, error) {
	attempt, err := s.allow(ctx, limitCheck{RuleTwoFAUser, fmt.Sprint(uid)})
	if err != nil {
		return nil, err
	}
	backup, err := s.recoveryFactor(ctx, uid, st, code)
	if !errors.Is(err, ErrRecoveryKey) {
		attempt.release(ctx)
	}
	return backup, err
}

func (s *Service) ReplaceRecoveryKey(ctx context.Context, c Client, p Principal, password, code string, recoveryVerifier ...string) (string, error) {
	key, keyHash, err := s.issueRecoveryKey(optional(recoveryVerifier))
	if err != nil {
		return "", err
	}
	proof, err := s.recoveryKeyProof(ctx, p, password, code)
	if err != nil {
		return "", err
	}
	if err = s.store.RecoveryKeys().Replace(ctx, p.UserID, proof, keyHash); err != nil {
		if errors.Is(err, postgres.ErrNotFound) || errors.Is(err, postgres.ErrConflict) {
			return "", ErrRecoveryKey
		}
		return "", err
	}
	s.event(ctx, p.UserID, "recovery_key_changed", c, nil)
	grant := s.cache.Grant
	if st, stErr := s.store.SecuritySettings().Get(ctx, p.UserID); stErr == nil && s.strongTwoFactor(st) {
		grant = s.cache.GrantStrong
	}
	if err = grant(ctx, p.SessionID, p.UserID, ReauthGrantTTL); err != nil {
		s.log.WarnContext(ctx, "re-auth grant not opened after recovery key change", "err", err)
	}
	return key, nil
}

func (s *Service) recoveryKeyProof(ctx context.Context, p Principal, password, code string) (postgres.RecoveryProof, error) {
	if password != "" {
		return s.recoveryChangeProof(ctx, p, password, code)
	}
	signedIn, err := s.cache.SignInGranted(ctx, p.SessionID, p.UserID)
	if err != nil {
		return postgres.RecoveryProof{}, err
	}
	if !signedIn {
		return s.recoveryChangeProof(ctx, p, password, code)
	}
	if err = s.recoveryChangesAllowed(ctx, p.UserID); err != nil {
		return postgres.RecoveryProof{}, err
	}
	creds, err := s.store.Users().CredentialsByID(ctx, p.UserID)
	if err != nil {
		return postgres.RecoveryProof{}, err
	}
	return s.recoveryProofWith(ctx, p, creds.PasswordHash, code)
}

// RecoverWithKey has one public failure for unknown accounts, malformed/used keys
// and wrong second factors. Only after a valid key does a missing second factor
// answer ErrTwoFactorRequired, and the key stays unused. A replacement key is issued
// atomically with the reset so a lost response never leaves a consumed key usable by an attacker.
func (s *Service) RecoverWithKey(ctx context.Context, c Client, username, key, newPassword, code string, newRecoveryVerifier ...string) (*TokenSet, error) {
	username = normalizeUsername(username)
	if len(username) > 64 || len(code) > 128 {
		return nil, ErrRecoveryKey
	}
	if _, err := s.allow(ctx, limitCheck{RuleRecoverIP, c.ipString()}, limitCheck{RuleRecoverUsr, c.userKey(username)}, limitCheck{RuleRecoverCap, username}); err != nil {
		return nil, err
	}
	if err := validatePassword(newPassword); err != nil {
		return nil, err
	}
	replacement, replacementHash, err := s.issueRecoveryKey(optional(newRecoveryVerifier))
	if err != nil {
		return nil, err
	}
	u, err := s.store.Users().GetByUsername(ctx, username)
	if err != nil && !errors.Is(err, postgres.ErrNotFound) {
		return nil, err
	}
	known := err == nil
	stored := postgres.RecoveryKey{}
	if known {
		stored, err = s.store.RecoveryKeys().Get(ctx, u.ID)
		if err != nil {
			return nil, err
		}
	}
	want := strings.Repeat("0", 64)
	if stored.Hash != nil {
		want = *stored.Hash
	}
	match := s.recoveryProofMatches(key, want)
	if !known || !match {
		return nil, ErrRecoveryKey
	}
	st, err := s.store.SecuritySettings().Get(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	backup, err := s.recoveryFactor(ctx, u.ID, st, code)
	if err != nil {
		return nil, err
	}
	passwordHash, err := s.hasher.Hash(ctx, newPassword)
	if err != nil {
		return nil, err
	}
	proof := postgres.RecoveryProof{TwoFactorEnabled: st.TwoFactorEnabled, TwoFactorSecret: st.TwoFactorSecret, BackupCodeHash: backup}
	reset, err := s.store.RecoveryKeys().Reset(ctx, u.ID, want, proof, passwordHash, replacementHash)
	if errors.Is(err, postgres.ErrNotFound) || errors.Is(err, postgres.ErrConflict) {
		return nil, ErrRecoveryKey
	}
	if err != nil {
		return nil, err
	}
	return s.recoveredSession(ctx, c, reset, passwordHash, replacement)
}

func (s *Service) SecurityEvents(ctx context.Context, p Principal) ([]postgres.SecurityEvent, error) {
	return s.store.SecurityEvents().List(ctx, p.UserID, nil, 50)
}

// Check before consuming one-time factor proofs; the transaction also checks under lock.
func (s *Service) recoveryChangesAllowed(ctx context.Context, uid int64) error {
	key, err := s.store.RecoveryKeys().Get(ctx, uid)
	if err != nil {
		return err
	}
	if key.LockedUntil != nil && key.LockedUntil.After(time.Now()) {
		return ErrRecoveryLocked
	}
	return nil
}

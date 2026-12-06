package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func newVerifier(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func TestRecoveryVerifierFormat(t *testing.T) {
	good := newVerifier(t)
	if !validRecoveryVerifier(good) {
		t.Fatal("rejected a valid verifier")
	}
	raw := make([]byte, 32)
	zero := base64.RawURLEncoding.EncodeToString(raw)
	if !validRecoveryVerifier(zero) {
		t.Fatal("rejected the all-zero verifier")
	}
	cases := map[string]string{
		"empty":         "",
		"padded":        base64.URLEncoding.EncodeToString(raw),
		"short":         base64.RawURLEncoding.EncodeToString(raw[:31]),
		"standard set":  strings.Repeat("+", 43),
		"non-canonical": zero[:42] + "B",
		"server key":    NewRecoveryKey(),
	}
	for name, v := range cases {
		if validRecoveryVerifier(v) {
			t.Fatalf("accepted %s", name)
		}
	}
}

func TestRecoveryKeyMadeOnTheDevice(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.91")
	first := newVerifier(t)
	ts, err := e.svc.Register(ctx, c, "device_key", "Device Key", "correct horse", nil, Consent{}, first)
	if err != nil {
		t.Fatal(err)
	}
	if ts.RecoveryKey != "" {
		t.Fatal("a server key was shown although the device made the key")
	}
	status, err := e.svc.RecoveryKeyStatus(ctx, principal(ts))
	if err != nil || !status.Exists || status.Kind == nil || *status.Kind != postgres.RecoveryKeyDevice {
		t.Fatalf("status %+v, err %v", status, err)
	}
	if _, err = e.svc.Register(ctx, c, "bad_verifier", "Bad", "correct horse", nil, Consent{}, "short"); err == nil {
		t.Fatal("registered with a malformed verifier")
	}
	if _, err = e.svc.RecoverWithKey(ctx, c, "device_key", newVerifier(t), "new password", ""); !errors.Is(err, ErrRecoveryKey) {
		t.Fatalf("wrong verifier: %v", err)
	}
	second := newVerifier(t)
	next, err := e.svc.RecoverWithKey(ctx, c, "device_key", first, "new password", "", second)
	if err != nil {
		t.Fatal(err)
	}
	if next.RecoveryKey != "" {
		t.Fatal("recovery showed a server key although the device made the replacement")
	}
	if _, err = e.svc.RecoverWithKey(ctx, c, "device_key", first, "other password", ""); !errors.Is(err, ErrRecoveryKey) {
		t.Fatalf("old verifier reused: %v", err)
	}
	if _, err = e.svc.RecoverWithKey(ctx, c, "device_key", second, "third password", ""); err != nil {
		t.Fatalf("replacement verifier: %v", err)
	}
}

func TestReplaceRecoveryKeySwitchesKinds(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.92")
	ts := e.register(t, "switch_kind", "correct horse")
	key, err := e.svc.ReplaceRecoveryKey(ctx, c, principal(ts), "correct horse", "", newVerifier(t))
	if err != nil || key != "" {
		t.Fatalf("device key: %q, err %v", key, err)
	}
	status, _ := e.svc.RecoveryKeyStatus(ctx, principal(ts))
	if status.Kind == nil || *status.Kind != postgres.RecoveryKeyDevice {
		t.Fatalf("kind after device key: %+v", status)
	}
	key, err = e.svc.ReplaceRecoveryKey(ctx, c, principal(ts), "correct horse", "")
	if err != nil || key == "" {
		t.Fatalf("server key: %q, err %v", key, err)
	}
	status, _ = e.svc.RecoveryKeyStatus(ctx, principal(ts))
	if status.Kind == nil || *status.Kind != postgres.RecoveryKeyServer {
		t.Fatalf("kind after server key: %+v", status)
	}
}

func TestReplaceRecoveryKeyOpensTheGrant(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.94")
	ts := e.register(t, "key_grant", "correct horse")
	login, err := e.svc.Login(ctx, c, "key_grant", "correct horse")
	if err != nil || login.Tokens == nil {
		t.Fatalf("second session: %v", err)
	}
	e.endGrant(t, ts.SessionID, login.Tokens.SessionID)
	if ok, _ := e.svc.ReauthGranted(ctx, ts.User.ID, ts.SessionID); ok {
		t.Fatal("grant before any re-auth")
	}
	if _, err = e.svc.ReplaceRecoveryKey(ctx, c, principal(ts), "wrong password", "", newVerifier(t)); err == nil {
		t.Fatal("wrong password replaced the key")
	}
	if ok, _ := e.svc.ReauthGranted(ctx, ts.User.ID, ts.SessionID); ok {
		t.Fatal("a failed key change opened the grant")
	}
	if _, err = e.svc.ReplaceRecoveryKey(ctx, c, principal(ts), "correct horse", "", newVerifier(t)); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.svc.ReauthGranted(ctx, ts.User.ID, ts.SessionID); err != nil || !ok {
		t.Fatalf("grant after key change: %v, %v", ok, err)
	}
	if ok, _ := e.svc.ReauthGranted(ctx, ts.User.ID, login.Tokens.SessionID); ok {
		t.Fatal("the grant reached another session")
	}
}

func TestReauthGrantBelongsToOneSession(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.93")
	verifier := newVerifier(t)
	ts, err := e.svc.Register(ctx, c, "grant_owner", "Grant Owner", "correct horse", nil, Consent{}, verifier)
	if err != nil {
		t.Fatal(err)
	}
	login, err := e.svc.Login(ctx, c, "grant_owner", "correct horse")
	if err != nil || login.Tokens == nil {
		t.Fatalf("second session: %v", err)
	}
	other := login.Tokens
	uid := ts.User.ID
	e.endGrant(t, ts.SessionID, other.SessionID)
	if _, err = e.svc.Reauthenticate(ctx, uid, ts.SessionID, "wrong password", "", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err = e.svc.Reauthenticate(ctx, uid, ts.SessionID, "", newVerifier(t), ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong verifier: %v", err)
	}
	if _, err = e.svc.Reauthenticate(ctx, uid, ts.SessionID, "correct horse", verifier, ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("password and verifier together: %v", err)
	}
	if granted, _ := e.svc.ReauthGranted(ctx, uid, ts.SessionID); granted {
		t.Fatal("failed attempts opened a grant")
	}
	ttl, err := e.svc.Reauthenticate(ctx, uid, ts.SessionID, "", verifier, "")
	if err != nil || ttl != ReauthGrantTTL {
		t.Fatalf("verifier re-auth: %v, %v", ttl, err)
	}
	if granted, _ := e.svc.ReauthGranted(ctx, uid, ts.SessionID); !granted {
		t.Fatal("no grant after re-auth")
	}
	if granted, _ := e.svc.ReauthGranted(ctx, uid, other.SessionID); granted {
		t.Fatal("the grant reached another session")
	}
	if granted, _ := e.svc.ReauthGranted(ctx, uid+1, ts.SessionID); granted {
		t.Fatal("the grant answered for another user")
	}
	if _, err = e.svc.Reauthenticate(ctx, uid, other.SessionID, "correct horse", "", ""); err != nil {
		t.Fatal(err)
	}
	if err = e.svc.Logout(ctx, c, principal(ts)); err != nil {
		t.Fatal(err)
	}
	if granted, _ := e.svc.ReauthGranted(ctx, uid, ts.SessionID); granted {
		t.Fatal("the grant survived the sign-out")
	}
	if granted, _ := e.svc.ReauthGranted(ctx, uid, other.SessionID); !granted {
		t.Fatal("signing out one session ended the grant of another")
	}
}

func TestReauthWithServerKeyVerifierFails(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ts := e.register(t, "server_kind", "correct horse")
	normalized, _ := normalizeRecoveryKey(ts.RecoveryKey)
	if _, err := e.svc.Reauthenticate(ctx, ts.User.ID, ts.SessionID, "", normalized, ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("server key used as verifier: %v", err)
	}
}

func TestReauthNeedsTheSecondFactor(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ts := e.register(t, "reauth_2fa", "correct horse")
	secret, backup := e.enableTwoFactor(t, ts, "correct horse")
	uid, sid := ts.User.ID, ts.SessionID
	if _, err := e.svc.Reauthenticate(ctx, uid, sid, "correct horse", "", ""); !errors.Is(err, ErrTwoFactorRequired) {
		t.Fatalf("no code: %v", err)
	}
	e.skip(30 * time.Second)
	code := e.totpCode(t, secret)
	if _, err := e.svc.Reauthenticate(ctx, uid, sid, "correct horse", "", code); err != nil {
		t.Fatalf("code: %v", err)
	}
	if _, err := e.svc.Reauthenticate(ctx, uid, sid, "correct horse", "", code); !errors.Is(err, ErrInvalidTwoFactorCode) {
		t.Fatalf("reused code: %v", err)
	}
	if _, err := e.svc.Reauthenticate(ctx, uid, sid, "correct horse", "", backup[0]); err != nil {
		t.Fatalf("backup code: %v", err)
	}
	if _, err := e.svc.Reauthenticate(ctx, uid, sid, "correct horse", "", backup[0]); !errors.Is(err, ErrInvalidTwoFactorCode) {
		t.Fatalf("used backup code: %v", err)
	}
}

func TestRevokeEndsTheGrant(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.95")
	ts := e.register(t, "grant_revoked", "correct horse")
	login, err := e.svc.Login(ctx, c, "grant_revoked", "correct horse")
	if err != nil || login.Tokens == nil {
		t.Fatalf("second session: %v", err)
	}
	if _, err = e.svc.Reauthenticate(ctx, ts.User.ID, ts.SessionID, "correct horse", "", ""); err != nil {
		t.Fatal(err)
	}
	if err = e.svc.RevokeSession(ctx, c, principal(login.Tokens), ts.SessionID); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.svc.ReauthGranted(ctx, ts.User.ID, ts.SessionID); err != nil || ok {
		t.Fatalf("grant after revoke: %v, %v", ok, err)
	}
}

func TestRecoverKeepsTheSameDeviceKey(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.96")
	verifier := newVerifier(t)
	if _, err := e.svc.Register(ctx, c, "same_device_key", "Same Key", "correct horse", nil, Consent{}, verifier); err != nil {
		t.Fatal(err)
	}
	for i, password := range []string{"first new password", "second new password"} {
		ts, err := e.svc.RecoverWithKey(ctx, c, "same_device_key", verifier, password, "", verifier)
		if err != nil {
			t.Fatalf("recovery %d: %v", i+1, err)
		}
		if ts.RecoveryKey != "" {
			t.Fatalf("recovery %d returned a server key", i+1)
		}
		status, err := e.svc.RecoveryKeyStatus(ctx, principal(ts))
		if err != nil || status.Kind == nil || *status.Kind != postgres.RecoveryKeyDevice {
			t.Fatalf("kind after recovery %d: %+v, %v", i+1, status, err)
		}
	}
}

func TestReauthGrantLivesInRedis(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ts := e.register(t, "grant_ttl", "correct horse")
	if _, err := e.svc.Reauthenticate(ctx, ts.User.ID, ts.SessionID, "correct horse", "", ""); err != nil {
		t.Fatal(err)
	}
	key := e.svc.cache.grantKey(ts.SessionID)
	ttl, err := e.svc.proofs.PTTL(ctx, key).Result()
	if err != nil || ttl > ReauthGrantTTL || ttl < ReauthGrantTTL-5*time.Second {
		t.Fatalf("grant TTL in Redis: %v, %v", ttl, err)
	}
	e.skip(ReauthGrantTTL + time.Minute)
	if ok, err := e.svc.ReauthGranted(ctx, ts.User.ID, ts.SessionID); err != nil || !ok {
		t.Fatalf("the grant follows the service clock instead of Redis: %v, %v", ok, err)
	}
	if err = e.svc.proofs.PExpire(ctx, key, 200*time.Millisecond).Err(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if ok, err := e.svc.ReauthGranted(ctx, ts.User.ID, ts.SessionID); err != nil || ok {
		t.Fatalf("the grant outlived its Redis TTL: %v, %v", ok, err)
	}
}

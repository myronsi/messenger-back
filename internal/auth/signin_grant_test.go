package auth

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func (e *env) endGrant(t *testing.T, ids ...uuid.UUID) {
	t.Helper()
	for _, id := range ids {
		if err := e.svc.cache.rdb.Del(context.Background(), e.svc.cache.grantKey(id)).Err(); err != nil {
			t.Fatal(err)
		}
	}
}

func (e *env) granted(t *testing.T, ts *TokenSet) bool {
	t.Helper()
	ok, err := e.svc.ReauthGranted(context.Background(), ts.User.ID, ts.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestRegistrationWithADeviceVerifierOpensTheGrant(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.95")
	verifier := newVerifier(t)
	ts, err := e.svc.Register(ctx, c, "signup_grant", "Signup Grant", "correct horse", nil, Consent{}, verifier)
	if err != nil {
		t.Fatal(err)
	}
	if ts.RecoveryKey != "" {
		t.Fatal("the server made a recovery key although the device sent a verifier")
	}
	status, err := e.svc.RecoveryKeyStatus(ctx, principal(ts))
	if err != nil || status.Kind == nil || *status.Kind != postgres.RecoveryKeyDevice {
		t.Fatalf("status %+v, err %v", status, err)
	}
	if !e.granted(t, ts) {
		t.Fatal("no re-auth grant after registration")
	}
	ttl, err := e.svc.Reauthenticate(ctx, ts.User.ID, ts.SessionID, "", verifier, "")
	if err != nil || ttl != ReauthGrantTTL {
		t.Fatalf("verifier re-auth: %v, %v", ttl, err)
	}
	if err = e.svc.Logout(ctx, c, principal(ts)); err != nil {
		t.Fatal(err)
	}
	if e.granted(t, ts) {
		t.Fatal("the grant survived the sign-out")
	}
}

func TestRegistrationWithoutAVerifierKeepsTheServerKey(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ts := e.register(t, "signup_server_key", "correct horse")
	if _, ok := normalizeRecoveryKey(ts.RecoveryKey); !ok {
		t.Fatalf("server key %q", ts.RecoveryKey)
	}
	status, err := e.svc.RecoveryKeyStatus(ctx, principal(ts))
	if err != nil || status.Kind == nil || *status.Kind != postgres.RecoveryKeyServer {
		t.Fatalf("status %+v, err %v", status, err)
	}
	if !e.granted(t, ts) {
		t.Fatal("no re-auth grant after registration")
	}
}

func TestPasswordSignInOpensTheGrantForItsSessionOnly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.96")
	first := e.register(t, "signin_grant", "correct horse")
	e.endGrant(t, first.SessionID)
	if _, err := e.svc.Login(ctx, c, "signin_grant", "wrong horse"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	login, err := e.svc.Login(ctx, c, "signin_grant", "correct horse")
	if err != nil || login.Tokens == nil {
		t.Fatalf("login: %+v, %v", login, err)
	}
	if !e.granted(t, login.Tokens) {
		t.Fatal("no re-auth grant after password sign-in")
	}
	if e.granted(t, first) {
		t.Fatal("signing in opened the grant of another session")
	}
	if err = e.svc.RevokeSession(ctx, c, principal(first), login.Tokens.SessionID); err != nil {
		t.Fatal(err)
	}
	if e.granted(t, login.Tokens) {
		t.Fatal("the grant survived the revoke")
	}
}

func TestTwoFactorSignInOpensTheGrantOnlyAfterTheCode(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.97")
	ts := e.register(t, "signin_2fa_grant", "correct horse")
	secret, _ := e.enableTwoFactor(t, ts, "correct horse")
	login, err := e.svc.Login(ctx, c, "signin_2fa_grant", "correct horse")
	if err != nil || login.Challenge == "" || login.Tokens != nil {
		t.Fatalf("login: %+v, %v", login, err)
	}
	before, err := e.svc.store.Sessions().ListActive(ctx, ts.User.ID)
	if err != nil || len(before) != 1 || before[0].ID != ts.SessionID {
		t.Fatalf("a session opened before the second factor: %+v, %v", before, err)
	}
	if _, err = e.svc.LoginTwoFactor(ctx, c, login.Challenge, "000000"); !errors.Is(err, ErrInvalidTwoFactorCode) {
		t.Fatalf("wrong code: %v", err)
	}
	e.skip(30 * time.Second)
	tokens, err := e.svc.LoginTwoFactor(ctx, c, login.Challenge, e.totpCode(t, secret))
	if err != nil {
		t.Fatal(err)
	}
	if !e.granted(t, tokens) {
		t.Fatal("no re-auth grant after the second factor")
	}
}

func TestSessionLimitResolutionKeepsTheGrant(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.98")
	e.svc.maxSessions = 1
	first := e.register(t, "limit_grant", "correct horse")
	_, err := e.svc.Login(ctx, c, "limit_grant", "correct horse")
	var limit *SessionLimitError
	if !errors.As(err, &limit) {
		t.Fatalf("expected the session limit: %v", err)
	}
	tokens, err := e.svc.ResolveSessionLimit(ctx, c, limit.PendingLogin, first.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !e.granted(t, tokens) {
		t.Fatal("no re-auth grant after resolving the session limit")
	}
}

func TestSessionStartKeepsTheReauthFlagInAPendingLogin(t *testing.T) {
	data, err := json.Marshal(sessionStart{UserID: 1, Reauth: true})
	if err != nil {
		t.Fatal(err)
	}
	var back sessionStart
	if err = json.Unmarshal(data, &back); err != nil || !back.Reauth {
		t.Fatalf("round trip %s: %+v, %v", data, back, err)
	}
}

func TestNoSignInGrantDuringTheRecoveryLock(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.99")
	owner := e.register(t, "locked_grant", "correct horse")
	recovered, err := e.svc.RecoverWithKey(ctx, c, "locked_grant", owner.RecoveryKey, "brand new password", "")
	if err != nil {
		t.Fatal(err)
	}
	if e.granted(t, recovered) {
		t.Fatal("the recovered session got a grant")
	}
	login, err := e.svc.Login(ctx, c, "locked_grant", "brand new password")
	if err != nil || login.Tokens == nil {
		t.Fatalf("login: %+v, %v", login, err)
	}
	if e.granted(t, login.Tokens) {
		t.Fatal("signing in during the recovery lock opened the grant")
	}
}

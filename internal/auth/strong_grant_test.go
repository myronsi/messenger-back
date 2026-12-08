package auth

import (
	"context"
	"testing"
	"time"
)

func (e *env) strong(t *testing.T, ts *TokenSet) bool {
	t.Helper()
	ok, err := e.svc.StrongReauthGranted(context.Background(), ts.User.ID, ts.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestRecoveryVerifierGrantIsStrongOnlyAfterADay(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	verifier := newVerifier(t)
	ts, err := e.svc.Register(ctx, e.client("10.0.0.120"), "strong_verifier", "Strong Verifier", "correct horse", nil, Consent{}, verifier)
	if err != nil {
		t.Fatal(err)
	}
	uid, sid := ts.User.ID, ts.SessionID
	if !e.granted(t, ts) || e.strong(t, ts) {
		t.Fatal("a sign-in grant must not be strong")
	}
	if _, err = e.svc.Reauthenticate(ctx, uid, sid, "correct horse", "", ""); err != nil {
		t.Fatal(err)
	}
	if !e.granted(t, ts) || e.strong(t, ts) {
		t.Fatal("the password alone must not open a strong grant")
	}
	if _, err = e.svc.Reauthenticate(ctx, uid, sid, "", verifier, ""); err != nil {
		t.Fatal(err)
	}
	if e.strong(t, ts) {
		t.Fatal("a recovery key set less than a day ago must not open a strong grant")
	}
	e.skip(DefaultStrongFactorAge - time.Minute)
	if _, err = e.svc.Reauthenticate(ctx, uid, sid, "", verifier, ""); err != nil || e.strong(t, ts) {
		t.Fatalf("a minute before the day ends: %v", err)
	}
	e.skip(time.Minute)
	if _, err = e.svc.Reauthenticate(ctx, uid, sid, "", verifier, ""); err != nil {
		t.Fatal(err)
	}
	if !e.granted(t, ts) || !e.strong(t, ts) {
		t.Fatal("a recovery key older than a day must open a strong grant")
	}
	if _, err = e.svc.Reauthenticate(ctx, uid, sid, "correct horse", "", ""); err != nil || e.strong(t, ts) {
		t.Fatalf("a later password re-auth must replace the strong grant: %v", err)
	}
}

func TestTwoFactorGrantIsStrongOnlyAfterADay(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ts := e.register(t, "strong_2fa", "correct horse")
	secret, _ := e.enableTwoFactor(t, ts, "correct horse")
	uid, sid := ts.User.ID, ts.SessionID
	e.skip(30 * time.Second)
	if _, err := e.svc.Reauthenticate(ctx, uid, sid, "correct horse", "", e.totpCode(t, secret)); err != nil {
		t.Fatal(err)
	}
	if !e.granted(t, ts) || e.strong(t, ts) {
		t.Fatal("two-factor turned on less than a day ago must not open a strong grant")
	}
	e.skip(DefaultStrongFactorAge)
	if _, err := e.svc.Reauthenticate(ctx, uid, sid, "correct horse", "", e.totpCode(t, secret)); err != nil {
		t.Fatal(err)
	}
	if !e.strong(t, ts) {
		t.Fatal("two-factor older than a day must open a strong grant")
	}
	c := e.client("10.0.0.123")
	res, err := e.svc.Login(ctx, c, "strong_2fa", "correct horse")
	if err != nil || res.Challenge == "" {
		t.Fatalf("login: %+v %v", res, err)
	}
	e.skip(30 * time.Second)
	signedIn, err := e.svc.LoginTwoFactor(ctx, c, res.Challenge, e.totpCode(t, secret))
	if err != nil {
		t.Fatal(err)
	}
	if !e.granted(t, signedIn) || !e.strong(t, signedIn) {
		t.Fatal("a sign-in with an old two-factor code must open a strong grant")
	}
	if ok, err := e.svc.cache.SignInGranted(ctx, signedIn.SessionID, uid); err != nil || !ok {
		t.Fatalf("the strong sign-in grant must still count as a sign-in grant: %v", err)
	}
	e.endGrant(t, sid)
	e.skip(30 * time.Second)
	if _, err := e.svc.ReplaceRecoveryKey(ctx, e.client("10.0.0.121"), principal(ts), "correct horse", e.totpCode(t, secret)); err != nil {
		t.Fatal(err)
	}
	if !e.strong(t, ts) {
		t.Fatal("a recovery key change with an old two-factor code must open a strong grant")
	}
}

func TestRecoveryKeyChangeWithoutTwoFactorIsNotStrong(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ts := e.register(t, "weak_change", "correct horse")
	e.skip(DefaultStrongFactorAge)
	if _, err := e.svc.ReplaceRecoveryKey(ctx, e.client("10.0.0.122"), principal(ts), "correct horse", ""); err != nil {
		t.Fatal(err)
	}
	if !e.granted(t, ts) || e.strong(t, ts) {
		t.Fatal("a recovery key change with the password alone must open an ordinary grant")
	}
}

func TestZeroFactorAgeCountsAFreshRecoveryKey(t *testing.T) {
	e := newEnv(t)
	e.svc.strongFactorAge = 0
	ctx := context.Background()
	verifier := newVerifier(t)
	ts, err := e.svc.Register(ctx, e.client("10.0.0.124"), "zero_age", "Zero Age", "correct horse", nil, Consent{}, verifier)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.svc.Reauthenticate(ctx, ts.User.ID, ts.SessionID, "correct horse", "", ""); err != nil || e.strong(t, ts) {
		t.Fatalf("the password alone stays weak with age 0: %v", err)
	}
	if _, err = e.svc.Reauthenticate(ctx, ts.User.ID, ts.SessionID, "", verifier, ""); err != nil || !e.strong(t, ts) {
		t.Fatalf("a fresh recovery key counts with age 0: %v", err)
	}
}

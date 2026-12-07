package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRecoveryKeyWithoutPasswordAfterSignIn(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.1.10")
	ts := e.register(t, "u1_signup", "correct horse")
	if _, err := e.svc.ReplaceRecoveryKey(ctx, c, principal(ts), "", ""); err != nil {
		t.Fatalf("right after signup: %v", err)
	}
	if !e.granted(t, ts) {
		t.Fatal("the key change opened no grant")
	}
	if _, err := e.svc.ReplaceRecoveryKey(ctx, c, principal(ts), "", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the sign-in grant skipped the password twice: %v", err)
	}
	if _, err := e.svc.ReplaceRecoveryKey(ctx, c, principal(ts), "correct horse", ""); err != nil {
		t.Fatalf("with the password: %v", err)
	}

	login, err := e.svc.Login(ctx, c, "u1_signup", "correct horse")
	if err != nil || login.Tokens == nil {
		t.Fatalf("login: %+v, %v", login, err)
	}
	if _, err = e.svc.ReplaceRecoveryKey(ctx, c, principal(login.Tokens), "", ""); err != nil {
		t.Fatalf("right after password sign-in: %v", err)
	}
}

func TestRecoveryKeyNeedsThePasswordWithoutASignInGrant(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.1.11")
	ts := e.register(t, "u1_nogrant", "correct horse")

	e.endGrant(t, ts.SessionID)
	if _, err := e.svc.ReplaceRecoveryKey(ctx, c, principal(ts), "", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("after the grant ended: %v", err)
	}

	if _, err := e.svc.Reauthenticate(ctx, ts.User.ID, ts.SessionID, "correct horse", "", ""); err != nil {
		t.Fatal(err)
	}
	if !e.granted(t, ts) {
		t.Fatal("re-auth opened no grant")
	}
	if _, err := e.svc.ReplaceRecoveryKey(ctx, c, principal(ts), "", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("a re-auth grant skipped the password: %v", err)
	}

	login, err := e.svc.Login(ctx, c, "u1_nogrant", "correct horse")
	if err != nil || login.Tokens == nil {
		t.Fatalf("login: %+v, %v", login, err)
	}
	key := e.svc.cache.grantKey(login.Tokens.SessionID)
	if err = e.svc.proofs.PExpire(ctx, key, 200*time.Millisecond).Err(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err = e.svc.ReplaceRecoveryKey(ctx, c, principal(login.Tokens), "", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("after the grant expired: %v", err)
	}
}

func TestRecoveryKeyWithoutPasswordStillNeedsTheSecondFactor(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.1.12")
	ts := e.register(t, "u1_twofactor", "correct horse")
	secret, _ := e.enableTwoFactor(t, ts, "correct horse")
	e.skip(30 * time.Second)
	login, err := e.svc.Login(ctx, c, "u1_twofactor", "correct horse")
	if err != nil || login.Challenge == "" {
		t.Fatalf("login: %+v, %v", login, err)
	}
	tokens, err := e.svc.LoginTwoFactor(ctx, c, login.Challenge, e.totpCode(t, secret))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.svc.ReplaceRecoveryKey(ctx, c, principal(tokens), "", ""); !errors.Is(err, ErrTwoFactorRequired) {
		t.Fatalf("no code with two-factor on: %v", err)
	}
	e.skip(30 * time.Second)
	if _, err = e.svc.ReplaceRecoveryKey(ctx, c, principal(tokens), "", e.totpCode(t, secret)); err != nil {
		t.Fatalf("with the code: %v", err)
	}
}

func TestRecoveryKeyWithoutPasswordNeverAfterQROrRecovery(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.1.13")
	owner := e.register(t, "u1_qr", "correct horse")
	start, err := e.svc.StartQRLogin(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.svc.ApproveQRLogin(ctx, c, principal(owner), start.ID, ""); err != nil {
		t.Fatal(err)
	}
	qr := qrStatus(t, e, c, start)
	if qr.Tokens == nil {
		t.Fatalf("qr poll: %+v", qr)
	}
	if _, err = e.svc.ReplaceRecoveryKey(ctx, c, principal(qr.Tokens), "", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("after a QR sign-in: %v", err)
	}

	recovered, err := e.svc.RecoverWithKey(ctx, c, "u1_qr", owner.RecoveryKey, "brand new password", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.svc.ReplaceRecoveryKey(ctx, c, principal(recovered), "", ""); err == nil {
		t.Fatal("the recovered session changed the key without a password")
	}
	login, err := e.svc.Login(ctx, c, "u1_qr", "brand new password")
	if err != nil || login.Tokens == nil {
		t.Fatalf("login: %+v, %v", login, err)
	}
	if _, err = e.svc.ReplaceRecoveryKey(ctx, c, principal(login.Tokens), "", ""); err == nil {
		t.Fatal("a sign-in during the recovery delay changed the key without a password")
	}
}

package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func limitOf(t *testing.T, err error) *SessionLimitError {
	t.Helper()
	var limit *SessionLimitError
	if !errors.As(err, &limit) {
		t.Fatalf("want the session limit, got %v", err)
	}
	return limit
}

func TestSessionLimitAfterTwoFactor(t *testing.T) {
	e := newEnv(t)
	e.svc.maxSessions = 1
	ctx := context.Background()
	c := e.client("10.0.0.101")
	ts := e.register(t, "cap_2fa", "correct horse")
	secret, _ := e.enableTwoFactor(t, ts, "correct horse")
	var events []string
	e.svc.onSecurityEvent = func(_ context.Context, _ int64, kind string, _ Client) { events = append(events, kind) }

	signIn := func() *SessionLimitError {
		t.Helper()
		res, err := e.svc.Login(ctx, c, "cap_2fa", "correct horse")
		if err != nil || res.Challenge == "" {
			t.Fatalf("login: %+v, %v", res, err)
		}
		e.skip(30 * time.Second)
		_, err = e.svc.LoginTwoFactor(ctx, c, res.Challenge, e.totpCode(t, secret))
		return limitOf(t, err)
	}

	limit := signIn()
	if len(limit.Sessions) != 1 || limit.Sessions[0].ID != ts.SessionID || limit.ExpiresIn != PendingLoginTTL {
		t.Fatalf("limit: %+v", limit)
	}
	other := c
	other.DeviceKey = &DeviceKey{Thumbprint: "another-device"}
	if _, err := e.svc.ResolveSessionLimit(ctx, other, limit.PendingLogin, ts.SessionID); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("resolve from another device: %v", err)
	}
	if _, err := e.svc.ResolveSessionLimit(ctx, c, limit.PendingLogin, ts.SessionID); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("pending login survived a wrong device: %v", err)
	}

	events = nil
	limit = signIn()
	next, err := e.svc.ResolveSessionLimit(ctx, c, limit.PendingLogin, ts.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.svc.Authenticate(ctx, ts.AccessToken); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("replaced session still works: %v", err)
	}
	if _, err = e.svc.Authenticate(ctx, next.AccessToken); err != nil {
		t.Fatalf("new session: %v", err)
	}
	want := map[string]bool{"session_limit_reached": false, "login_2fa": false, "session_revoked": false}
	for _, kind := range events {
		if _, ok := want[kind]; ok {
			want[kind] = true
		}
	}
	for kind, seen := range want {
		if !seen {
			t.Fatalf("security event %s missing in %v", kind, events)
		}
	}
}

func TestSessionLimitOnQRLogin(t *testing.T) {
	e := newEnv(t)
	e.svc.maxSessions = 1
	ctx := context.Background()
	newDevice := Client{IP: e.client("203.0.113.19").IP, UserAgent: "New Device/1.0"}
	owner := e.register(t, "qr_capped", "correct horse")
	start, err := e.svc.StartQRLogin(ctx, newDevice)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.svc.ScanQRLogin(ctx, principal(owner), start.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.svc.ApproveQRLogin(ctx, e.client("10.0.0.1"), principal(owner), start.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.PollQRLogin(ctx, newDevice, start.ID, start.PollToken)
	limit := limitOf(t, err)
	if len(limit.Sessions) != 1 || limit.Sessions[0].ID != owner.SessionID {
		t.Fatalf("limit: %+v", limit)
	}
	ts, err := e.svc.ResolveSessionLimit(ctx, newDevice, limit.PendingLogin, owner.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if ts.User.ID != owner.User.ID {
		t.Fatalf("signed in as %d", ts.User.ID)
	}
	if got := qrStatus(t, e, newDevice, start); got.Status != "expired" {
		t.Fatalf("QR request still usable: %+v", got)
	}
}

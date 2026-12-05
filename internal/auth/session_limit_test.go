package auth

import (
	"context"
	"errors"
	"sync"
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

func countEvents(events []string, kind string) int {
	n := 0
	for _, e := range events {
		if e == kind {
			n++
		}
	}
	return n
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
	if len(limit.Sessions) != 1 || limit.Sessions[0].ID != ts.SessionID || (PendingLoginTTL-limit.ExpiresIn).Abs() > time.Second {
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
	for _, kind := range []string{"session_limit_reached", "login_2fa", "session_revoked"} {
		if countEvents(events, kind) != 1 {
			t.Fatalf("security event %s not recorded once in %v", kind, events)
		}
	}
}

func TestSessionLimitTwoOverTheCap(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("10.0.0.102")
	first := e.register(t, "cap_over", "correct horse")
	var sessions []*TokenSet
	for range 2 {
		res, err := e.svc.Login(ctx, c, "cap_over", "correct horse")
		if err != nil || res.Tokens == nil {
			t.Fatalf("login: %v", err)
		}
		sessions = append(sessions, res.Tokens)
	}
	e.svc.maxSessions = 2
	var events []string
	e.svc.onSecurityEvent = func(_ context.Context, _ int64, kind string, _ Client) { events = append(events, kind) }

	_, err := e.svc.Login(ctx, c, "cap_over", "correct horse")
	limit := limitOf(t, err)
	if len(limit.Sessions) != 3 {
		t.Fatalf("listed %d sessions", len(limit.Sessions))
	}
	e.skip(10 * time.Second)
	_, err = e.svc.ResolveSessionLimit(ctx, c, limit.PendingLogin, first.SessionID)
	again := limitOf(t, err)
	if len(again.Sessions) != 2 || (limit.ExpiresIn-10*time.Second-again.ExpiresIn).Abs() > time.Second || again.PendingLogin == limit.PendingLogin {
		t.Fatalf("second answer: %d sessions, expires in %v", len(again.Sessions), again.ExpiresIn)
	}
	for _, s := range again.Sessions {
		if s.ID == first.SessionID {
			t.Fatal("the chosen session is still listed")
		}
	}
	if _, err = e.svc.Authenticate(ctx, first.AccessToken); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("the chosen session was not signed out: %v", err)
	}

	ts, err := e.svc.ResolveSessionLimit(ctx, c, again.PendingLogin, sessions[0].SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.svc.Authenticate(ctx, sessions[0].AccessToken); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("the second chosen session still works: %v", err)
	}
	for _, token := range []string{ts.AccessToken, sessions[1].AccessToken} {
		if _, err = e.svc.Authenticate(ctx, token); err != nil {
			t.Fatalf("session lost: %v", err)
		}
	}
	if countEvents(events, "session_revoked") != 2 || countEvents(events, "login") != 1 {
		t.Fatalf("events: %v", events)
	}
}

func TestSessionLimitPendingLoginExpires(t *testing.T) {
	e := newEnv(t)
	e.svc.maxSessions = 1
	ctx := context.Background()
	c := e.client("10.0.0.103")
	ts := e.register(t, "cap_late", "correct horse")
	_, err := e.svc.Login(ctx, c, "cap_late", "correct horse")
	limit := limitOf(t, err)
	e.skip(PendingLoginTTL + time.Second)
	if _, err = e.svc.ResolveSessionLimit(ctx, c, limit.PendingLogin, ts.SessionID); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("expired pending login: %v", err)
	}
	if _, err = e.svc.Authenticate(ctx, ts.AccessToken); err != nil {
		t.Fatalf("an expired pending login signed a session out: %v", err)
	}
}

func TestSessionLimitHoldsForParallelSignIns(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.register(t, "cap_race", "correct horse")
	e.svc.maxSessions = 2
	var wg sync.WaitGroup
	var mu sync.Mutex
	signedIn, limited := 0, 0
	for i := range 3 {
		wg.Go(func() {
			res, err := e.svc.Login(ctx, e.client("10.0.1."+string(rune('1'+i))), "cap_race", "correct horse")
			mu.Lock()
			defer mu.Unlock()
			var limit *SessionLimitError
			switch {
			case errors.As(err, &limit):
				limited++
			case err == nil && res.Tokens != nil:
				signedIn++
			default:
				t.Errorf("login: %v", err)
			}
		})
	}
	wg.Wait()
	if signedIn != 1 || limited != 2 {
		t.Fatalf("signed in %d, limited %d", signedIn, limited)
	}
}

func TestSessionLimitOnQRLogin(t *testing.T) {
	e := newEnv(t)
	e.svc.maxSessions = 1
	ctx := context.Background()
	newDevice := Client{IP: e.client("203.0.113.19").IP, UserAgent: "New Device/1.0"}
	owner := e.register(t, "qr_capped", "correct horse")
	var events []string
	e.svc.onSecurityEvent = func(_ context.Context, _ int64, kind string, _ Client) { events = append(events, kind) }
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
	e.skip(90 * time.Second)
	_, err = e.svc.PollQRLogin(ctx, newDevice, start.ID, start.PollToken)
	limit := limitOf(t, err)
	if len(limit.Sessions) != 1 || limit.Sessions[0].ID != owner.SessionID {
		t.Fatalf("limit: %+v", limit)
	}
	if (QRLoginTTL - 90*time.Second - limit.ExpiresIn).Abs() > time.Second {
		t.Fatalf("pending login outlives the QR request: %v", limit.ExpiresIn)
	}
	if got := qrStatus(t, e, newDevice, start); got.Status != "expired" {
		t.Fatalf("second poll after the limit: %+v", got)
	}
	if n := countEvents(events, "session_limit_reached"); n != 1 {
		t.Fatalf("session_limit_reached recorded %d times", n)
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

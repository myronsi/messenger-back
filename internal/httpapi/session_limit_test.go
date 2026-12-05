package httpapi

import (
	"net/http"
	"testing"

	"github.com/myronsi/messenger-back/internal/auth"
)

func currentSessionID(t *testing.T, e *authEnv, access string) string {
	t.Helper()
	r := e.do(t, request{method: http.MethodGet, path: "/me/sessions", token: access})
	if r.Code != http.StatusOK {
		t.Fatalf("sessions: %d %s", r.Code, r.Body)
	}
	for _, item := range r.json()["items"].([]any) {
		s := item.(map[string]any)
		if s["is_current"] == true {
			return s["id"].(string)
		}
	}
	t.Fatal("no current session")
	return ""
}

func TestSessionLimitOverHTTP(t *testing.T) {
	e := newAuthEnvWithConfig(t, func(c *auth.Config) { c.MaxSessions = 2 }, nil)
	first := e.register(t, "capped")
	if r := e.login(t, "capped"); r.Code != http.StatusOK {
		t.Fatalf("second session: %d %s", r.Code, r.Body)
	}
	r := e.login(t, "capped")
	if r.Code != http.StatusConflict || r.code() != "session_limit_reached" {
		t.Fatalf("third session: %d %s", r.Code, r.Body)
	}
	if r.refreshCookie() != nil {
		t.Fatal("a refused sign-in set a refresh cookie")
	}
	body := r.json()
	pending, _ := body["pending_login"].(string)
	if pending == "" || len(body["sessions"].([]any)) != 2 || body["expires_in"].(float64) < 1 {
		t.Fatalf("limit body: %v", body)
	}
	victim := currentSessionID(t, e, first.access)

	resolved := e.post(t, "/auth/session-limit/resolve", map[string]any{"pending_login": pending, "revoke_session_id": victim})
	if resolved.Code != http.StatusOK || resolved.refreshCookie() == nil || resolved.json()["access_token"] == "" {
		t.Fatalf("resolve: %d %s", resolved.Code, resolved.Body)
	}
	if again := e.do(t, request{method: http.MethodGet, path: "/me/sessions", token: first.access}); again.Code != http.StatusUnauthorized {
		t.Fatalf("the signed-out session still works: %d", again.Code)
	}
	if reused := e.post(t, "/auth/session-limit/resolve", map[string]any{"pending_login": pending, "revoke_session_id": victim}); reused.Code != http.StatusUnauthorized {
		t.Fatalf("pending login used twice: %d %s", reused.Code, reused.Body)
	}

	stranger := e.register(t, "stranger")
	strangerSession := currentSessionID(t, e, stranger.access)
	r = e.login(t, "capped")
	if r.Code != http.StatusConflict {
		t.Fatalf("limit again: %d %s", r.Code, r.Body)
	}
	foreign := e.post(t, "/auth/session-limit/resolve", map[string]any{"pending_login": r.json()["pending_login"], "revoke_session_id": strangerSession})
	if foreign.Code != http.StatusConflict || foreign.code() != "session_limit_reached" {
		t.Fatalf("resolve with another user's session: %d %s", foreign.Code, foreign.Body)
	}
	if ok := e.do(t, request{method: http.MethodGet, path: "/me/sessions", token: stranger.access}); ok.Code != http.StatusOK {
		t.Fatalf("another user's session was signed out: %d", ok.Code)
	}
}

func TestSessionLimitOffByDefault(t *testing.T) {
	e := newAuthEnv(t, 0, nil)
	e.register(t, "uncapped")
	for range 5 {
		if r := e.login(t, "uncapped"); r.Code != http.StatusOK {
			t.Fatalf("login: %d %s", r.Code, r.Body)
		}
	}
}

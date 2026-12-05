package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

func TestE2EEReauthOverHTTP(t *testing.T) {
	e := newE2EEEnv(t)
	u := e.register(t, "reauth_http")
	post := func(token string, body map[string]any) reply {
		return e.do(t, request{method: http.MethodPost, path: "/e2ee/reauth", token: token, body: body})
	}
	if r := post("", map[string]any{"password": password}); r.Code != http.StatusUnauthorized {
		t.Fatalf("without a session: %d %s", r.Code, r.Body)
	}
	if r := post(u.access, map[string]any{}); r.Code != http.StatusForbidden || r.code() != "reauth_required" {
		t.Fatalf("empty: %d %s", r.Code, r.Body)
	}
	if r := post(u.access, map[string]any{"password": "not the password"}); r.Code != http.StatusForbidden || r.code() != "invalid_credentials" {
		t.Fatalf("wrong password: %d %s", r.Code, r.Body)
	}
	if r := post(u.access, map[string]any{"password": password, "recovery_verifier": strings.Repeat("A", 43)}); r.Code != http.StatusBadRequest {
		t.Fatalf("both proofs: %d %s", r.Code, r.Body)
	}
	r := post(u.access, map[string]any{"password": password})
	if r.Code != http.StatusOK || r.json()["expires_in"] != float64(300) {
		t.Fatalf("grant: %d %s", r.Code, r.Body)
	}
}

func TestRecoverWithBothProofsOverHTTP(t *testing.T) {
	e := newAuthEnv(t, 0, nil)
	registered := e.post(t, "/auth/register", map[string]any{"username": "both_proofs", "display_name": "Both Proofs", "password": password})
	key, _ := registered.json()["recovery_key"].(string)
	if registered.Code != http.StatusCreated || key == "" {
		t.Fatalf("register: %d %s", registered.Code, registered.Body)
	}
	both := e.post(t, "/auth/recover/key", map[string]any{"username": "both_proofs", "recovery_key": key, "recovery_verifier": strings.Repeat("A", 43), "new_password": "a new password"})
	if both.Code != http.StatusBadRequest || both.code() != "invalid_credentials" {
		t.Fatalf("both proofs: %d %s", both.Code, both.Body)
	}
	if r := e.post(t, "/auth/recover/key", map[string]any{"username": "both_proofs", "recovery_key": key, "new_password": "a new password"}); r.Code != http.StatusOK {
		t.Fatalf("the key was used up by the refused request: %d %s", r.Code, r.Body)
	}
}

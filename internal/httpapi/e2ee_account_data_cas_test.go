package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestE2EEAccountDataCompareAndSwap(t *testing.T) {
	e := newE2EEEnv(t)
	anna := e.register(t, "anna_cas")
	e.endGrants(t)
	const path = "/e2ee/account-data/m.secret_storage.key.passkeys"
	put := func(content map[string]any, header map[string]string) reply {
		return e.do(t, request{method: http.MethodPut, path: path, token: anna.access, body: map[string]any{"content": content}, header: header})
	}
	get := func() reply {
		return e.do(t, request{method: http.MethodGet, path: path, token: anna.access})
	}

	if r := get(); r.Code != http.StatusNotFound || r.Header().Get("ETag") != "" {
		t.Fatalf("missing entry: %d %v", r.Code, r.Header())
	}
	if r := put(map[string]any{"v": 1}, map[string]string{"If-Match": `"1"`}); r.Code != http.StatusPreconditionFailed || r.code() != "precondition_failed" {
		t.Fatalf("If-Match on a missing entry: %d %s", r.Code, r.Body)
	}
	created := put(map[string]any{"v": 1}, map[string]string{"If-None-Match": "*"})
	if created.Code != http.StatusNoContent || created.Header().Get("ETag") != `"1"` {
		t.Fatalf("create only: %d %v %s", created.Code, created.Header(), created.Body)
	}
	if r := put(map[string]any{"v": 9}, map[string]string{"If-None-Match": "*"}); r.Code != http.StatusForbidden || r.code() != "reauth_required" {
		t.Fatalf("re-auth comes before the precondition: %d %s", r.Code, r.Body)
	}
	if r := put(map[string]any{"v": 1}, map[string]string{"If-None-Match": "*"}); r.Code != http.StatusPreconditionFailed {
		t.Fatalf("create only on an existing entry: %d %s", r.Code, r.Body)
	}
	read := get()
	if read.Code != http.StatusOK || read.Header().Get("ETag") != `"1"` {
		t.Fatalf("read: %d %v", read.Code, read.Header())
	}
	if r := put(map[string]any{"v": 1}, map[string]string{"If-Match": `"1"`}); r.Code != http.StatusNoContent || r.Header().Get("ETag") != `"1"` {
		t.Fatalf("same content with a matching tag: %d %v", r.Code, r.Header())
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/e2ee/reauth", token: anna.access, body: map[string]any{"password": password}}); r.Code != http.StatusOK {
		t.Fatalf("re-auth: %d %s", r.Code, r.Body)
	}
	updated := put(map[string]any{"v": 2}, map[string]string{"If-Match": `"1"`})
	if updated.Code != http.StatusNoContent || updated.Header().Get("ETag") != `"2"` {
		t.Fatalf("matching tag: %d %v %s", updated.Code, updated.Header(), updated.Body)
	}
	if r := put(map[string]any{"v": 3}, map[string]string{"If-Match": `"1"`}); r.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale tag: %d %s", r.Code, r.Body)
	}
	if r := put(map[string]any{"v": 2}, map[string]string{"If-Match": `"1"`}); r.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale tag with the stored content: %d %s", r.Code, r.Body)
	}
	if r := put(map[string]any{"v": 3}, map[string]string{"If-Match": `"opaque"`}); r.Code != http.StatusPreconditionFailed {
		t.Fatalf("unknown tag: %d %s", r.Code, r.Body)
	}
	for _, h := range []map[string]string{
		{"If-Match": "2"},
		{"If-Match": `W/"2"`},
		{"If-Match": `"1", "2"`},
		{"If-Match": "*"},
		{"If-None-Match": `"2"`},
		{"If-Match": `"2"`, "If-None-Match": "*"},
	} {
		if r := put(map[string]any{"v": 3}, h); r.Code != http.StatusBadRequest || r.code() != "invalid_request" {
			t.Fatalf("malformed %v: %d %s", h, r.Code, r.Body)
		}
	}
	if r := put(map[string]any{"v": 3}, nil); r.Code != http.StatusNoContent || r.Header().Get("ETag") != `"3"` {
		t.Fatalf("no header writes as before: %d %v", r.Code, r.Header())
	}
}

func TestCORSAllowsThePreconditionHeadersAndExposesETag(t *testing.T) {
	h := cors([]string{"https://app.example"})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	req := httptest.NewRequest(http.MethodOptions, "/api/v2/e2ee/account-data/m.secret_storage.default_key", nil)
	req.Header.Set("Origin", "https://app.example")
	req.Header.Set("Access-Control-Request-Method", http.MethodPut)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	allowed := rec.Header().Get("Access-Control-Allow-Headers")
	if !strings.Contains(allowed, "If-Match") || !strings.Contains(allowed, "If-None-Match") {
		t.Fatalf("allow headers %q", allowed)
	}
	if !strings.Contains(rec.Header().Get("Access-Control-Expose-Headers"), "ETag") {
		t.Fatalf("expose headers %q", rec.Header().Get("Access-Control-Expose-Headers"))
	}
}

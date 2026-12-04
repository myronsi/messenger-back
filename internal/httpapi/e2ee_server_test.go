package httpapi

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/auth"
	"github.com/myronsi/messenger-back/internal/config"
	"github.com/myronsi/messenger-back/internal/e2ee"
	"github.com/myronsi/messenger-back/internal/observability"
)

func newE2EEEnv(t *testing.T) *authEnv {
	t.Helper()
	store, rdb := newPostgres(t), newRedis(t)
	log := observability.NewLogger(&bytes.Buffer{}, 0, "test")
	authSvc, err := auth.NewService(store, rdb, auth.Config{
		JWTSecret: bytes.Repeat([]byte("j"), 40), EncryptionKey: bytes.Repeat([]byte("k"), 32),
		RecoveryPepper: bytes.Repeat([]byte("p"), 32), Namespace: "t" + uuid.NewString(),
	}, log)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := e2ee.New(e2ee.Config{ServerName: "messenger"}, store.E2EE(), authSvc, nil, log)
	if err != nil {
		t.Fatal(err)
	}
	api := NewServer(NewAuthServer(AuthOptions{Service: authSvc, Log: log, BasePath: apiBase, CookieSecure: true}), nil).
		WithE2EE(NewE2EEServer(E2EEOptions{Service: svc, Log: log}))
	return &authEnv{store: store, router: NewRouter(Options{
		HTTP:    config.HTTP{BasePath: apiBase, RequestTimeout: 10 * time.Second, ReadinessTimeout: time.Second, MaxBodyBytes: 1 << 16},
		Log:     log,
		Metrics: observability.NewMetrics(),
		API:     api, Authenticator: authSvc,
	})}
}

func signedCrossKey(t *testing.T, user, usage string, pub ed25519.PublicKey, signer ed25519.PrivateKey, signerPub ed25519.PublicKey) map[string]any {
	t.Helper()
	enc := base64.RawStdEncoding.EncodeToString
	obj := map[string]any{"user_id": user, "usage": []any{usage}, "keys": map[string]any{"ed25519:" + enc(pub): enc(pub)}}
	if signer != nil {
		msg, err := json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		obj["signatures"] = map[string]any{user: map[string]any{"ed25519:" + enc(signerPub): enc(ed25519.Sign(signer, msg))}}
	}
	return obj
}

func crossSigningBody(t *testing.T, user string) map[string]any {
	t.Helper()
	mPub, mPriv, _ := ed25519.GenerateKey(rand.Reader)
	sPub, _, _ := ed25519.GenerateKey(rand.Reader)
	uPub, _, _ := ed25519.GenerateKey(rand.Reader)
	return map[string]any{
		"master_key":       signedCrossKey(t, user, "master", mPub, nil, nil),
		"self_signing_key": signedCrossKey(t, user, "self_signing", sPub, mPriv, mPub),
		"user_signing_key": signedCrossKey(t, user, "user_signing", uPub, mPriv, mPub),
	}
}

func TestE2EEOverHTTP(t *testing.T) {
	e := newE2EEEnv(t)
	anna := e.register(t, "anna_e2ee")

	if r := e.do(t, request{method: http.MethodGet, path: "/e2ee/sync"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("sync without a token: %d", r.Code)
	}
	sync := e.do(t, request{method: http.MethodGet, path: "/e2ee/sync", token: anna.access})
	if sync.Code != http.StatusOK || sync.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("sync: %d %s", sync.Code, sync.Body)
	}
	user, _ := sync.json()["user_id"].(string)
	if user == "" || sync.json()["device_id"] == "" || sync.json()["next_batch"] == "" {
		t.Fatalf("sync body: %s", sync.Body)
	}
	if r := e.do(t, request{method: http.MethodGet, path: "/e2ee/sync?since=bad", token: anna.access}); r.Code != http.StatusBadRequest || r.code() != "invalid_request" {
		t.Fatalf("bad since: %d %s", r.Code, r.Body)
	}

	if r := e.do(t, request{method: http.MethodPost, path: "/e2ee/keys/device-signing/upload", token: anna.access, body: crossSigningBody(t, user)}); r.Code != http.StatusOK {
		t.Fatalf("first cross-signing keys: %d %s", r.Code, r.Body)
	}
	replace := crossSigningBody(t, user)
	if r := e.do(t, request{method: http.MethodPost, path: "/e2ee/keys/device-signing/upload", token: anna.access, body: replace}); r.Code != http.StatusForbidden || r.code() != "reauth_required" {
		t.Fatalf("replace without password: %d %s", r.Code, r.Body)
	}
	replace["auth"] = map[string]any{"password": "wrong password"}
	if r := e.do(t, request{method: http.MethodPost, path: "/e2ee/keys/device-signing/upload", token: anna.access, body: replace}); r.Code == http.StatusOK {
		t.Fatal("replace with a wrong password succeeded")
	}
	replace["auth"] = map[string]any{"password": password}
	if r := e.do(t, request{method: http.MethodPost, path: "/e2ee/keys/device-signing/upload", token: anna.access, body: replace}); r.Code != http.StatusOK {
		t.Fatalf("replace with the password: %d %s", r.Code, r.Body)
	}

	query := e.do(t, request{method: http.MethodPost, path: "/e2ee/keys/query", token: anna.access, body: map[string]any{"device_keys": map[string]any{user: []string{}}}})
	if query.Code != http.StatusOK {
		t.Fatalf("query: %d %s", query.Code, query.Body)
	}
	if _, ok := query.json()["user_signing_keys"].(map[string]any)[user]; !ok {
		t.Fatalf("own user-signing key missing: %s", query.Body)
	}

	if r := e.do(t, request{method: http.MethodPut, path: "/e2ee/account-data/m.push_rules", token: anna.access, body: map[string]any{"content": map[string]any{}}}); r.Code != http.StatusBadRequest {
		t.Fatalf("account data outside secret storage: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodGet, path: "/e2ee/room-keys/version", token: anna.access}); r.Code != http.StatusNotFound {
		t.Fatalf("no backup yet: %d %s", r.Code, r.Body)
	}
}

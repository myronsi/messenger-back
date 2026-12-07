package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"

	"github.com/myronsi/messenger-back/internal/auth"
	"github.com/myronsi/messenger-back/internal/config"
	"github.com/myronsi/messenger-back/internal/e2ee"
	"github.com/myronsi/messenger-back/internal/observability"
	"github.com/myronsi/messenger-back/internal/store/redis"
)

type e2eeEnv struct {
	*authEnv
	ended chan []uuid.UUID
	svc   *e2ee.Service
	rdb   *goredis.Client
	ns    string
}

func (e *e2eeEnv) endGrants(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	keys, err := e.rdb.Keys(ctx, e.ns+":reauth:*").Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) > 0 {
		if err = e.rdb.Del(ctx, keys...).Err(); err != nil {
			t.Fatal(err)
		}
	}
}

func newE2EEEnv(t *testing.T) *e2eeEnv { return newE2EEEnvWith(t, false) }

func newE2EEEnvWith(t *testing.T, limited bool) *e2eeEnv {
	t.Helper()
	return newE2EEEnvSized(t, limited, 1<<16)
}

func newE2EEEnvSized(t *testing.T, limited bool, maxBody int64) *e2eeEnv {
	t.Helper()
	store, rdb := newPostgres(t), newRedis(t)
	log := observability.NewLogger(&bytes.Buffer{}, 0, "test")
	ended := make(chan []uuid.UUID, 16)
	var svc *e2ee.Service
	sessionsEnded := func(ctx context.Context, sessions []uuid.UUID) {
		svc.SessionsEnded(ctx, sessions)
		ended <- sessions
	}
	ns := "t" + uuid.NewString()
	authSvc, err := auth.NewService(store, rdb, auth.Config{
		JWTSecret: bytes.Repeat([]byte("j"), 40), EncryptionKey: bytes.Repeat([]byte("k"), 32),
		RecoveryPepper: bytes.Repeat([]byte("p"), 32), Namespace: ns,
		OnRevoked: sessionsEnded, OnRecovery: sessionsEnded,
	}, log)
	if err != nil {
		t.Fatal(err)
	}
	var limiter RateAllower
	if limited {
		limiter = redis.NewRateLimiter(rdb, "t"+uuid.NewString()+":")
	}
	svc, err = e2ee.New(e2ee.Config{ServerName: "messenger"}, store.E2EE(), authSvc, nil, log)
	if err != nil {
		t.Fatal(err)
	}
	api := NewServer(NewAuthServer(AuthOptions{Service: authSvc, Log: log, BasePath: apiBase, CookieSecure: true}), nil).
		WithE2EE(NewE2EEServer(E2EEOptions{Service: svc, Log: log, Limiter: limiter, MaxBodyBytes: maxBody}))
	return &e2eeEnv{ended: ended, svc: svc, rdb: rdb, ns: ns, authEnv: &authEnv{store: store, router: NewRouter(Options{
		HTTP:    config.HTTP{BasePath: apiBase, RequestTimeout: 10 * time.Second, ReadinessTimeout: time.Second, MaxBodyBytes: maxBody},
		Log:     log,
		Metrics: observability.NewMetrics(),
		API:     api, Authenticator: authSvc,
	})}}
}

func (e *e2eeEnv) device(t *testing.T, token string) uuid.UUID {
	t.Helper()
	sync := e.do(t, request{method: http.MethodGet, path: "/e2ee/sync", token: token})
	if sync.Code != http.StatusOK {
		t.Fatalf("sync: %d %s", sync.Code, sync.Body)
	}
	user, dev := sync.json()["user_id"].(string), sync.json()["device_id"].(string)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	curve, _, _ := ed25519.GenerateKey(rand.Reader)
	enc := base64.RawStdEncoding.EncodeToString
	keys := map[string]any{
		"user_id": user, "device_id": dev, "algorithms": []any{"m.olm.v1.curve25519-aes-sha2"},
		"keys": map[string]any{"ed25519:" + dev: enc(pub), "curve25519:" + dev: enc(curve)},
	}
	msg, err := json.Marshal(keys)
	if err != nil {
		t.Fatal(err)
	}
	keys["signatures"] = map[string]any{user: map[string]any{"ed25519:" + dev: enc(ed25519.Sign(priv, msg))}}
	if r := e.do(t, request{method: http.MethodPost, path: "/e2ee/keys/upload", token: token, body: map[string]any{"device_keys": keys}}); r.Code != http.StatusOK {
		t.Fatalf("upload device keys: %d %s", r.Code, r.Body)
	}
	id, err := uuid.Parse(dev)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *e2eeEnv) waitEnded(t *testing.T, device uuid.UUID) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case ids := <-e.ended:
			if slices.Contains(ids, device) {
				gone, err := e.store.E2EE().DeleteDevices(context.Background(), []uuid.UUID{device})
				if err != nil || len(gone) != 0 {
					t.Fatalf("device %s still stored after its session ended: %v %v", device, gone, err)
				}
				return
			}
		case <-deadline:
			t.Fatalf("session %s never ended", device)
		}
	}
}

func (e *e2eeEnv) loginSession(t *testing.T, name string) session {
	t.Helper()
	r := e.login(t, name)
	if r.Code != http.StatusOK {
		t.Fatalf("login: %d %s", r.Code, r.Body)
	}
	return session{access: r.json()["access_token"].(string), refresh: r.refreshCookie().Value}
}

func TestEverySignOutDeletesTheCryptoDevice(t *testing.T) {
	e := newE2EEEnv(t)
	first := e.post(t, "/auth/register", map[string]any{"username": "ivy_e2ee", "display_name": "Ivy", "password": password})
	if first.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", first.Code, first.Body)
	}
	recoveryKey := first.json()["recovery_key"].(string)
	home := session{access: first.json()["access_token"].(string), refresh: first.refreshCookie().Value}

	t.Run("logout", func(t *testing.T) {
		s := e.loginSession(t, "ivy_e2ee")
		dev := e.device(t, s.access)
		if r := e.do(t, request{method: http.MethodPost, path: "/auth/logout", token: s.access}); r.Code != http.StatusNoContent {
			t.Fatalf("logout: %d", r.Code)
		}
		e.waitEnded(t, dev)
	})
	t.Run("revoke one session", func(t *testing.T) {
		s := e.loginSession(t, "ivy_e2ee")
		dev := e.device(t, s.access)
		if r := e.do(t, request{method: http.MethodDelete, path: "/me/sessions/" + dev.String(), token: home.access}); r.Code != http.StatusNoContent {
			t.Fatalf("revoke: %d %s", r.Code, r.Body)
		}
		e.waitEnded(t, dev)
	})
	t.Run("revoke other sessions", func(t *testing.T) {
		s := e.loginSession(t, "ivy_e2ee")
		dev := e.device(t, s.access)
		if r := e.do(t, request{method: http.MethodDelete, path: "/me/sessions", token: home.access}); r.Code != http.StatusNoContent {
			t.Fatalf("revoke others: %d %s", r.Code, r.Body)
		}
		e.waitEnded(t, dev)
	})
	t.Run("refresh token reuse", func(t *testing.T) {
		s := e.loginSession(t, "ivy_e2ee")
		dev := e.device(t, s.access)
		if r := e.do(t, request{method: http.MethodPost, path: "/auth/refresh", cookie: s.refresh}); r.Code != http.StatusOK {
			t.Fatalf("refresh: %d", r.Code)
		}
		if r := e.do(t, request{method: http.MethodPost, path: "/auth/refresh", cookie: s.refresh}); r.Code != http.StatusUnauthorized {
			t.Fatalf("reuse: %d", r.Code)
		}
		e.waitEnded(t, dev)
	})
	t.Run("password change", func(t *testing.T) {
		s := e.loginSession(t, "ivy_e2ee")
		dev := e.device(t, s.access)
		r := e.do(t, request{method: http.MethodPut, path: "/me/password", token: home.access, body: map[string]any{"current_password": password, "new_password": password + " 2"}})
		if r.Code != http.StatusNoContent && r.Code != http.StatusOK {
			t.Fatalf("password: %d %s", r.Code, r.Body)
		}
		e.waitEnded(t, dev)
	})
	t.Run("recovery", func(t *testing.T) {
		dev := e.device(t, home.access)
		r := e.post(t, "/auth/recover/key", map[string]any{"username": "ivy_e2ee", "recovery_key": recoveryKey, "new_password": "a new password"})
		if r.Code != http.StatusOK {
			t.Fatalf("recovery: %d %s", r.Code, r.Body)
		}
		e.waitEnded(t, dev)
	})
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
	e.endGrants(t)
	if r := e.do(t, request{method: http.MethodPost, path: "/e2ee/keys/device-signing/upload", token: anna.access, body: replace}); r.Code != http.StatusForbidden || r.code() != "reauth_required" {
		t.Fatalf("replace without password: %d %s", r.Code, r.Body)
	}
	replace["auth"] = map[string]any{"password": "wrong password"}
	if r := e.do(t, request{method: http.MethodPost, path: "/e2ee/keys/device-signing/upload", token: anna.access, body: replace}); r.Code == http.StatusOK {
		t.Fatal("replace with a wrong password succeeded")
	}
	replace["auth"] = map[string]any{"password": password}
	if r := e.do(t, request{method: http.MethodPost, path: "/e2ee/keys/device-signing/upload", token: anna.access, body: replace}); r.Code != http.StatusForbidden || r.code() != "strong_reauth_required" {
		t.Fatalf("replace with the password alone: %d %s", r.Code, r.Body)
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

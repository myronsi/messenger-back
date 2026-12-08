package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func readyUser(t *testing.T, store *postgres.Store, name string) int64 {
	t.Helper()
	ctx := context.Background()
	u, err := store.Users().GetByUsername(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	keys := []postgres.E2EECrossSigningKey{
		{UserID: u.ID, Usage: "master", PublicKey: "master-" + strconv.FormatInt(u.ID, 10), JSON: json.RawMessage(`{}`)},
		{UserID: u.ID, Usage: "self_signing", PublicKey: "master-" + strconv.FormatInt(u.ID, 10) + "-ss", JSON: json.RawMessage(`{}`)},
	}
	if err := store.E2EE().ReplaceCrossSigningKeys(ctx, u.ID, keys, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.E2EE().CreateBackup(ctx, u.ID, "m.megolm_backup.v1.curve25519-aes-sha2", json.RawMessage(`{"public_key":"pk"}`), nil); err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func TestE2EEGroupReachAndToDeviceBurstOverHTTP(t *testing.T) {
	e := newE2EEEnvWith(t, true)
	anna, boris, clara := e.register(t, "anna_reach"), e.register(t, "boris_reach"), e.register(t, "clara_reach")
	annaID, borisID := readyUser(t, e.store, "anna_reach"), readyUser(t, e.store, "boris_reach")
	readyUser(t, e.store, "clara_reach")
	if _, err := e.store.Chats().CreateGroup(context.Background(), postgres.NewGroup{OwnerID: annaID, Name: "Secret", Encrypted: true, MemberIDs: []int64{borisID}}); err != nil {
		t.Fatal(err)
	}
	e.device(t, anna.access)
	borisDev, claraDev := e.device(t, boris.access), e.device(t, clara.access)
	mxid := func(s session) string {
		return e.do(t, request{method: http.MethodGet, path: "/e2ee/sync", token: s.access}).json()["user_id"].(string)
	}
	borisUser, claraUser := mxid(boris), mxid(clara)

	query := e.do(t, request{method: http.MethodPost, path: "/e2ee/keys/query", token: anna.access,
		body: map[string]any{"device_keys": map[string]any{borisUser: []string{}, claraUser: []string{}}}})
	if query.Code != http.StatusOK {
		t.Fatalf("query: %d %s", query.Code, query.Body)
	}
	keys, _ := query.json()["device_keys"].(map[string]any)
	if _, ok := keys[borisUser].(map[string]any)[borisDev.String()]; !ok {
		t.Fatalf("group member's device missing: %s", query.Body)
	}
	if devs, _ := keys[claraUser].(map[string]any); len(devs) != 0 {
		t.Fatalf("outsider's devices returned: %s", query.Body)
	}

	send := func(i int) reply {
		return e.do(t, request{method: http.MethodPut, path: "/e2ee/to-device/m.room.encrypted/txn" + strconv.Itoa(i), token: anna.access,
			body: map[string]any{"messages": map[string]any{
				borisUser: map[string]any{"*": map[string]any{"n": i}},
				claraUser: map[string]any{claraDev.String(): map[string]any{"n": i}},
			}}})
	}
	const burst = 80
	for i := range burst {
		if r := send(i); r.Code != http.StatusOK {
			t.Fatalf("to-device request %d: %d %s", i+1, r.Code, r.Body)
		}
	}
	over := 0
	for i := burst; i < 200; i++ {
		r := send(i)
		if r.Code == http.StatusOK {
			continue
		}
		if r.Code != http.StatusTooManyRequests || r.Header().Get("Retry-After") == "" {
			t.Fatalf("over the limit: %d %s", r.Code, r.Body)
		}
		over = i
		break
	}
	if over == 0 {
		t.Fatal("200 to-device requests in a burst were never limited")
	}
	for who, want := range map[string]int{"boris": 100, "clara": 0} {
		s := map[string]session{"boris": boris, "clara": clara}[who]
		got := e.do(t, request{method: http.MethodGet, path: "/e2ee/sync", token: s.access}).json()
		events, _ := got["to_device"].(map[string]any)["events"].([]any)
		if len(events) != min(want, 100) {
			t.Fatalf("%s got %d to-device events, want %d", who, len(events), want)
		}
	}
}

func (e *mediaEnv) content(t *testing.T, token, id string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, apiBase+"/attachments/"+id+"/content", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	_, _ = io.Copy(io.Discard, rec.Body)
	return rec.Code
}

func TestKeyBundlesOverHTTP(t *testing.T) {
	e := newMediaEnv(t)
	anna, boris, clara, eve := e.register(t, "anna_kb"), e.register(t, "boris_kb"), e.register(t, "clara_kb"), e.register(t, "eve_kb")
	annaID, borisID, claraID := readyUser(t, e.store, "anna_kb"), readyUser(t, e.store, "boris_kb"), readyUser(t, e.store, "clara_kb")
	eveID := readyUser(t, e.store, "eve_kb")
	g, err := e.store.Chats().CreateGroup(context.Background(), postgres.NewGroup{OwnerID: annaID, Name: "Secret", Encrypted: true, MemberIDs: []int64{borisID, claraID}})
	if err != nil {
		t.Fatal(err)
	}
	gid := strconv.FormatInt(g.ID, 10)
	fields := func(recipient int64) map[string]string {
		return map[string]string{"purpose": "key_bundle", "kind": "file", "encrypted": "true", "chat_id": gid, "recipient_id": strconv.FormatInt(recipient, 10)}
	}
	body := bytes.Repeat([]byte{7}, 64)

	if r := e.upload(t, anna.access, fields(eveID), "bundle", body); r.Code != http.StatusForbidden {
		t.Fatalf("bundle to a non-member: %d %s", r.Code, r.Body)
	}
	if r := e.upload(t, eve.access, fields(borisID), "bundle", body); r.Code != http.StatusForbidden {
		t.Fatalf("bundle from a non-member: %d %s", r.Code, r.Body)
	}
	partial := fields(borisID)
	delete(partial, "recipient_id")
	if r := e.upload(t, anna.access, partial, "bundle", body); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bundle without recipient: %d %s", r.Code, r.Body)
	}
	r := e.upload(t, anna.access, fields(borisID), "bundle", body)
	if r.Code != http.StatusCreated || r.json()["encrypted"] != true {
		t.Fatalf("bundle upload: %d %s", r.Code, r.Body)
	}
	id := r.json()["id"].(string)
	for name, c := range map[string]struct {
		s    session
		want int
	}{"uploader": {anna, http.StatusOK}, "recipient": {boris, http.StatusOK}, "other member": {clara, http.StatusNotFound}, "outsider": {eve, http.StatusNotFound}} {
		if got := e.content(t, c.s.access, id); got != c.want {
			t.Errorf("%s download: %d, want %d", name, got, c.want)
		}
	}
	if err := e.store.Chats().RemoveMember(context.Background(), g.ID, borisID); err != nil {
		t.Fatal(err)
	}
	if got := e.content(t, boris.access, id); got != http.StatusNotFound {
		t.Fatalf("recipient download after leaving: %d", got)
	}

	limited := false
	for range 12 {
		r := e.upload(t, anna.access, fields(claraID), "bundle", body)
		if r.Code == http.StatusTooManyRequests {
			limited = r.Header().Get("Retry-After") != ""
			break
		}
		if r.Code != http.StatusCreated {
			t.Fatalf("bundle upload: %d %s", r.Code, r.Body)
		}
	}
	if !limited {
		t.Fatal("bundle uploads were never rate limited")
	}
}

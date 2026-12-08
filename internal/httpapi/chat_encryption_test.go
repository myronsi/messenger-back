package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/myronsi/messenger-back/internal/chats"
	"github.com/myronsi/messenger-back/internal/franking"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func (e *chatEnv) finishE2EESetup(t *testing.T, s session, master bool) {
	t.Helper()
	uid, err := strconv.ParseInt(e.uid(t, s), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if master {
		keys := []postgres.E2EECrossSigningKey{
			{UserID: uid, Usage: "master", PublicKey: "master-" + strconv.FormatInt(uid, 10), JSON: json.RawMessage(`{}`)},
			{UserID: uid, Usage: "self_signing", PublicKey: "master-" + strconv.FormatInt(uid, 10) + "-ss", JSON: json.RawMessage(`{}`)},
		}
		if err := e.store.E2EE().ReplaceCrossSigningKeys(ctx, uid, keys, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.store.E2EE().CreateBackup(ctx, uid, "m.megolm_backup.v1.curve25519-aes-sha2", json.RawMessage(`{"public_key":"backup"}`), nil); err != nil {
		t.Fatal(err)
	}
}

func (e *chatEnv) sessionID(t *testing.T, s session) string {
	t.Helper()
	p, err := e.authSvc.Authenticate(context.Background(), s.access)
	if err != nil {
		t.Fatal(err)
	}
	return p.SessionID.String()
}

func TestEncryptChatOverHTTP(t *testing.T) {
	e := newChatEnv(t)
	alice, bob, carol := e.register(t, "alice_enc"), e.register(t, "bob_enc"), e.register(t, "carol_enc")
	chatID := e.create(t, alice, e.uid(t, bob), "hello").json()["id"].(string)
	path := "/chats/" + chatID + "/encryption"
	encrypt := func(s session) reply {
		return e.do(t, request{method: http.MethodPost, path: path, token: s.access})
	}

	if r := encrypt(carol); r.Code != http.StatusNotFound {
		t.Fatalf("outsider: %d %s", r.Code, r.Body)
	}
	if r := encrypt(alice); r.Code != http.StatusConflict || r.code() != "e2ee_not_ready" {
		t.Fatalf("nobody ready: %d %s", r.Code, r.Body)
	}
	e.finishE2EESetup(t, alice, true)
	e.finishE2EESetup(t, bob, false)
	if r := encrypt(alice); r.Code != http.StatusConflict || r.code() != "e2ee_not_ready" {
		t.Fatalf("bob without cross-signing keys: %d %s", r.Code, r.Body)
	}
	bobID, _ := strconv.ParseInt(e.uid(t, bob), 10, 64)
	keys := []postgres.E2EECrossSigningKey{
		{UserID: bobID, Usage: "master", PublicKey: "master-bob", JSON: json.RawMessage(`{}`)},
		{UserID: bobID, Usage: "self_signing", PublicKey: "master-bob" + "-ss", JSON: json.RawMessage(`{}`)},
	}
	if err := e.store.E2EE().ReplaceCrossSigningKeys(context.Background(), bobID, keys, nil); err != nil {
		t.Fatal(err)
	}

	r := encrypt(bob)
	if r.Code != http.StatusOK || r.json()["encrypted_since"] == nil {
		t.Fatalf("switch: %d %s", r.Code, r.Body)
	}
	since := r.json()["encrypted_since"]
	cid, _ := strconv.ParseInt(chatID, 10, 64)
	if len(e.events.updated[cid]) != 2 {
		t.Fatalf("chat_list_update went to %v", e.events.updated[cid])
	}
	if again := encrypt(alice); again.Code != http.StatusOK || again.json()["encrypted_since"] != since {
		t.Fatalf("second switch: %d %s", again.Code, again.Body)
	}
	if len(e.events.updated[cid]) != 2 {
		t.Fatalf("second switch notified again: %v", e.events.updated[cid])
	}
	got := e.do(t, request{method: http.MethodGet, path: "/chats/" + chatID, token: bob.access})
	if got.json()["encrypted_since"] != since {
		t.Fatalf("chat after switch: %s", got.Body)
	}
	last, _ := got.json()["last_message"].(map[string]any)
	if last["type"] != "system" {
		t.Fatalf("no system line: %v", last)
	}

	send := func(s session, body map[string]any) reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + chatID + "/messages", token: s.access, body: body})
	}
	if r := send(alice, map[string]any{"client_temp_id": "plain", "type": "text", "content": "plain"}); r.Code != http.StatusConflict || r.code() != "chat_encrypted" {
		t.Fatalf("plain send: %d %s", r.Code, r.Body)
	}
	env := map[string]any{"algorithm": "m.megolm.v1.aes-sha2", "ciphertext": "aGVsbG8", "session_id": "s1", "sender_key": "k1", "device_id": e.sessionID(t, alice)}
	sent := send(alice, map[string]any{"client_temp_id": "enc", "type": "text", "encrypted": env, "franking_commitment": testCommitment})
	if sent.Code != http.StatusCreated || sent.json()["content"] != nil {
		t.Fatalf("encrypted send: %d %s", sent.Code, sent.Body)
	}
	if got, _ := sent.json()["encrypted"].(map[string]any); got["ciphertext"] != "aGVsbG8" || got["device_id"] != env["device_id"] {
		t.Fatalf("envelope: %s", sent.Body)
	}
	msgID := sent.json()["id"].(string)
	answer := send(bob, map[string]any{"client_temp_id": "re", "type": "text", "reply_to": msgID,
		"encrypted": map[string]any{"algorithm": "m.megolm.v1.aes-sha2", "ciphertext": "cmU", "session_id": "s2", "sender_key": "k2", "device_id": e.sessionID(t, bob)}, "franking_commitment": testCommitment})
	if answer.Code != http.StatusCreated {
		t.Fatalf("encrypted reply: %d %s", answer.Code, answer.Body)
	}
	if preview, _ := answer.json()["reply_preview"].(map[string]any); preview != nil {
		if enc, _ := preview["encrypted"].(map[string]any); enc["ciphertext"] != "aGVsbG8" {
			t.Fatalf("reply preview: %v", preview)
		}
	}
	if r := send(bob, map[string]any{"client_temp_id": "spoof", "type": "text", "encrypted": env, "franking_commitment": testCommitment}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("someone else's device: %d %s", r.Code, r.Body)
	}

	fk := []byte(strings.Repeat("f", 32))
	mac := hmac.New(sha256.New, fk)
	mac.Write([]byte("hello bob"))
	stamped := send(alice, map[string]any{"client_temp_id": "frank", "type": "text", "encrypted": env, "franking_commitment": base64.RawStdEncoding.EncodeToString(mac.Sum(nil))})
	if fr, _ := stamped.json()["franking"].(map[string]any); stamped.Code != http.StatusCreated || fr["key_id"] != "t1" || fr["tag"] == "" {
		t.Fatalf("franked send: %d %s", stamped.Code, stamped.Body)
	}
	stampedID := stamped.json()["id"].(string)
	report := func(key []byte) reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + chatID + "/messages/" + stampedID + "/report", token: bob.access, body: map[string]any{
			"reason": "spam", "franked": []any{map[string]any{"message_id": stampedID, "text": "hello bob", "franking_key": base64.RawStdEncoding.EncodeToString(key)}},
		}})
	}
	if r := report([]byte(strings.Repeat("g", 32))); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("report with a wrong franking key: %d %s", r.Code, r.Body)
	}
	if r := report(fk); r.Code != http.StatusNoContent {
		t.Fatalf("franked report: %d %s", r.Code, r.Body)
	}

	edit := func(s session, body map[string]any) reply {
		return e.do(t, request{method: http.MethodPatch, path: "/messages/" + msgID, token: s.access, body: body})
	}
	if r := edit(alice, map[string]any{"content": "plain"}); r.Code != http.StatusConflict || r.code() != "chat_encrypted" {
		t.Fatalf("plain edit: %d %s", r.Code, r.Body)
	}
	if r := edit(alice, map[string]any{}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty edit: %d %s", r.Code, r.Body)
	}
	env["ciphertext"] = "bmV3"
	edited := edit(alice, map[string]any{"encrypted": env, "franking_commitment": testCommitment})
	if got, _ := edited.json()["encrypted"].(map[string]any); edited.Code != http.StatusOK || got["ciphertext"] != "bmV3" || edited.json()["edited_at"] == nil {
		t.Fatalf("encrypted edit: %d %s", edited.Code, edited.Body)
	}

	group := e.group(t, alice, "G", bob)
	if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + group + "/messages", token: alice.access, body: map[string]any{"client_temp_id": "g", "type": "text", "encrypted": env, "franking_commitment": testCommitment}}); r.Code != http.StatusConflict || r.code() != "chat_not_encrypted" {
		t.Fatalf("envelope to a plain chat: %d %s", r.Code, r.Body)
	}
}

func TestEncryptChatWithoutE2EE(t *testing.T) {
	if _, err := chats.New(chats.Deps{}).Encrypt(context.Background(), 1, 2); !errors.Is(err, chats.ErrE2EEDisabled) {
		t.Fatalf("without e2ee: %v", err)
	}
}

func testFranking(t *testing.T) *franking.Keys {
	t.Helper()
	k, err := franking.Parse("t1:"+base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32))), nil)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

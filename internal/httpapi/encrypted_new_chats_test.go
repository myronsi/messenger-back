package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"strconv"
	"testing"
)

var testCommitment = base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))

func (e *chatEnv) envelope(t *testing.T, s session, ciphertext string) map[string]any {
	t.Helper()
	return map[string]any{"algorithm": "m.megolm.v1.aes-sha2", "ciphertext": ciphertext, "session_id": "s1", "sender_key": "k1", "device_id": e.sessionID(t, s)}
}

func (e *chatEnv) createEncrypted(t *testing.T, s session, other, ciphertext string) reply {
	t.Helper()
	return e.do(t, request{method: http.MethodPost, path: "/chats", token: s.access, body: map[string]any{
		"user_id": other, "initial_encrypted": map[string]any{"encrypted": e.envelope(t, s, ciphertext), "franking_commitment": testCommitment},
	}})
}

func (e *chatEnv) onlyMessage(t *testing.T, s session, chatID string) map[string]any {
	t.Helper()
	list := items(t, e.do(t, request{method: http.MethodGet, path: "/chats/" + chatID + "/messages", token: s.access}))
	if len(list) != 1 {
		t.Fatalf("messages of %s: %v", chatID, list)
	}
	return list[0]
}

func TestNewDirectChatsStartEncrypted(t *testing.T) {
	e := newChatEnv(t)
	alice, bob, carol := e.register(t, "alice_s3"), e.register(t, "bob_s3"), e.register(t, "carol_s3")
	e.finishE2EESetup(t, alice, true)
	e.finishE2EESetup(t, bob, true)

	if r := e.create(t, alice, e.uid(t, bob), "hi"); r.Code != http.StatusConflict || r.code() != "chat_encrypted" {
		t.Fatalf("plain initial message: %d %s", r.Code, r.Body)
	}
	both := e.do(t, request{method: http.MethodPost, path: "/chats", token: alice.access, body: map[string]any{
		"user_id": e.uid(t, bob), "initial_message": "hi",
		"initial_encrypted": map[string]any{"encrypted": e.envelope(t, alice, "aGk"), "franking_commitment": testCommitment},
	}})
	if both.Code != http.StatusUnprocessableEntity {
		t.Fatalf("both first messages: %d %s", both.Code, both.Body)
	}
	created := e.createEncrypted(t, alice, e.uid(t, bob), "aGk")
	if created.Code != http.StatusCreated || created.json()["encrypted_since"] == nil {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	first := e.onlyMessage(t, alice, created.json()["id"].(string))
	if first["system_event"] != nil || first["content"] != nil || first["encrypted"].(map[string]any)["ciphertext"] != "aGk" {
		t.Fatalf("first message %v", first)
	}
	if f, _ := first["franking"].(map[string]any); f == nil || f["commitment"] != testCommitment || f["tag"] == "" {
		t.Fatalf("first message stamp %v", first)
	}

	if r := e.createEncrypted(t, alice, e.uid(t, carol), "aGk"); r.Code != http.StatusConflict || r.code() != "chat_not_encrypted" {
		t.Fatalf("envelope to a user without setup: %d %s", r.Code, r.Body)
	}
	plain := e.create(t, alice, e.uid(t, carol), "hello")
	if plain.Code != http.StatusCreated || plain.json()["encrypted_since"] != nil {
		t.Fatalf("plain chat: %d %s", plain.Code, plain.Body)
	}
}

func TestSavedMessagesEncryption(t *testing.T) {
	e := newChatEnv(t)
	erin, fay := e.register(t, "erin_sm"), e.register(t, "fay_sm")

	saved := e.create(t, erin, e.uid(t, erin), "")
	if saved.Code != http.StatusCreated || saved.json()["encrypted_since"] != nil {
		t.Fatalf("saved messages without setup: %d %s", saved.Code, saved.Body)
	}
	chatID := saved.json()["id"].(string)
	switchOn := func() reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + chatID + "/encryption", token: erin.access})
	}
	if r := switchOn(); r.Code != http.StatusConflict || r.code() != "e2ee_not_ready" {
		t.Fatalf("switch without setup: %d %s", r.Code, r.Body)
	}
	e.finishE2EESetup(t, erin, true)
	if r := switchOn(); r.Code != http.StatusOK || r.json()["encrypted_since"] == nil {
		t.Fatalf("switch: %d %s", r.Code, r.Body)
	}

	e.finishE2EESetup(t, fay, true)
	if r := e.create(t, fay, e.uid(t, fay), "note"); r.Code != http.StatusConflict || r.code() != "chat_encrypted" {
		t.Fatalf("plain note to self: %d %s", r.Code, r.Body)
	}
	own := e.createEncrypted(t, fay, e.uid(t, fay), "bm90ZQ")
	if own.Code != http.StatusCreated || own.json()["encrypted_since"] == nil {
		t.Fatalf("saved messages of a set-up user: %d %s", own.Code, own.Body)
	}
	if m := e.onlyMessage(t, fay, own.json()["id"].(string)); m["system_event"] != nil || m["encrypted"] == nil {
		t.Fatalf("saved messages first message %v", m)
	}
}

func TestEncryptedRequestsOverHTTP(t *testing.T) {
	e := newChatEnv(t)
	alice, bob, carol := e.register(t, "alice_er"), e.register(t, "bob_er"), e.register(t, "carol_er")
	for _, s := range []session{alice, bob, carol} {
		e.finishE2EESetup(t, s, true)
	}
	if r := e.do(t, request{method: http.MethodPatch, path: "/me/privacy", token: bob.access, body: map[string]any{"direct_messages": "wait_approval"}}); r.Code != http.StatusOK {
		t.Fatalf("privacy: %d %s", r.Code, r.Body)
	}
	if r := e.create(t, alice, e.uid(t, bob), "may I?"); r.Code != http.StatusConflict || r.code() != "chat_encrypted" {
		t.Fatalf("plain request: %d %s", r.Code, r.Body)
	}
	asked := e.createEncrypted(t, alice, e.uid(t, bob), "bWF5IEk")
	reserved, _ := asked.json()["chat_id"].(string)
	if asked.Code != http.StatusAccepted || reserved == "" || asked.json()["preview_encrypted"].(map[string]any)["ciphertext"] != "bWF5IEk" {
		t.Fatalf("request: %d %s", asked.Code, asked.Body)
	}
	inbox := items(t, e.do(t, request{method: http.MethodGet, path: "/requests", token: bob.access}))
	if len(inbox) != 1 || inbox[0]["chat_id"] != reserved || inbox[0]["preview"] != nil || inbox[0]["preview_encrypted"].(map[string]any)["ciphertext"] != "bWF5IEk" {
		t.Fatalf("inbox %v", inbox)
	}
	if f, _ := inbox[0]["preview_franking"].(map[string]any); f == nil || f["commitment"] != testCommitment || len(f) != 1 {
		t.Fatalf("request franking %v", inbox[0])
	}
	requestID := asked.json()["id"].(string)
	approved := e.do(t, request{method: http.MethodPost, path: "/requests/" + requestID + "/approve", token: bob.access})
	if approved.Code != http.StatusOK || approved.json()["id"] != reserved || approved.json()["encrypted_since"] == nil {
		t.Fatalf("approve: %d %s", approved.Code, approved.Body)
	}
	first := e.onlyMessage(t, bob, reserved)
	if first["sender"].(map[string]any)["id"] != e.uid(t, alice) || first["encrypted"].(map[string]any)["ciphertext"] != "bWF5IEk" {
		t.Fatalf("first message %v", first)
	}
	if f, _ := first["franking"].(map[string]any); f == nil || f["commitment"] != testCommitment {
		t.Fatalf("first message stamp %v", first)
	}
	stored := func(id string) (bool, string) {
		t.Helper()
		n, _ := strconv.ParseInt(id, 10, 64)
		r, err := e.store.Approvals().Get(context.Background(), n)
		if err != nil {
			t.Fatal(err)
		}
		return r.Envelope != nil, r.Status
	}
	if kept, status := stored(requestID); kept || status != "approved" {
		t.Fatalf("approved request keeps its envelope: %v %s", kept, status)
	}

	turnedDown := e.createEncrypted(t, carol, e.uid(t, bob), "bm8")
	if turnedDown.Code != http.StatusAccepted {
		t.Fatalf("second request: %d %s", turnedDown.Code, turnedDown.Body)
	}
	if kept, _ := stored(turnedDown.json()["id"].(string)); !kept {
		t.Fatal("a pending request has no envelope")
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/requests/" + turnedDown.json()["id"].(string) + "/reject", token: bob.access}); r.Code != http.StatusNoContent {
		t.Fatalf("reject: %d %s", r.Code, r.Body)
	}
	if kept, status := stored(turnedDown.json()["id"].(string)); kept || status != "rejected" {
		t.Fatalf("rejected request keeps its envelope: %v %s", kept, status)
	}
}

func TestPlainRequestKeepsTheChatPlain(t *testing.T) {
	e := newChatEnv(t)
	alice, bob := e.register(t, "alice_pr"), e.register(t, "bob_pr")
	if r := e.do(t, request{method: http.MethodPatch, path: "/me/privacy", token: bob.access, body: map[string]any{"direct_messages": "wait_approval"}}); r.Code != http.StatusOK {
		t.Fatalf("privacy: %d %s", r.Code, r.Body)
	}
	asked := e.create(t, alice, e.uid(t, bob), "may I?")
	if asked.Code != http.StatusAccepted || asked.json()["chat_id"] != nil {
		t.Fatalf("plain request: %d %s", asked.Code, asked.Body)
	}
	e.finishE2EESetup(t, alice, true)
	e.finishE2EESetup(t, bob, true)

	if r := e.createEncrypted(t, alice, e.uid(t, bob), "YWdhaW4"); r.Code != http.StatusConflict || r.code() != "chat_not_encrypted" {
		t.Fatalf("envelope on a plain request: %d %s", r.Code, r.Body)
	}
	if r := e.createEncrypted(t, bob, e.uid(t, alice), "aGkgYmFjaw"); r.Code != http.StatusConflict || r.code() != "chat_not_encrypted" {
		t.Fatalf("envelope while a plain request waits: %d %s", r.Code, r.Body)
	}
	if inbox := items(t, e.do(t, request{method: http.MethodGet, path: "/requests", token: bob.access})); len(inbox) != 1 {
		t.Fatalf("the refused envelope touched the request: %v", inbox)
	}
	opened := e.create(t, bob, e.uid(t, alice), "hi back")
	if opened.Code != http.StatusCreated || opened.json()["encrypted_since"] != nil {
		t.Fatalf("plain answer: %d %s", opened.Code, opened.Body)
	}
	list := items(t, e.do(t, request{method: http.MethodGet, path: "/chats/" + opened.json()["id"].(string) + "/messages", token: bob.access}))
	texts := map[any]bool{}
	for _, m := range list {
		texts[m["content"]] = true
	}
	if len(list) != 2 || !texts["may I?"] || !texts["hi back"] {
		t.Fatalf("first messages %v", list)
	}
}

func TestAttachingTheEncryptedFirstMessageAnnouncesTheRequest(t *testing.T) {
	e := newChatEnv(t)
	alice, bob := e.register(t, "alice_ea"), e.register(t, "bob_ea")
	for _, s := range []session{alice, bob} {
		e.finishE2EESetup(t, s, true)
	}
	if r := e.do(t, request{method: http.MethodPatch, path: "/me/privacy", token: bob.access, body: map[string]any{"direct_messages": "wait_approval"}}); r.Code != http.StatusOK {
		t.Fatalf("privacy: %d %s", r.Code, r.Body)
	}
	if r := e.create(t, alice, e.uid(t, bob), ""); r.Code != http.StatusAccepted || r.json()["preview_encrypted"] != nil {
		t.Fatalf("empty request: %d %s", r.Code, r.Body)
	}
	if r := e.createEncrypted(t, alice, e.uid(t, bob), "aGk"); r.Code != http.StatusAccepted {
		t.Fatalf("attach: %d %s", r.Code, r.Body)
	}
	if len(e.events.requests) != 2 {
		t.Fatalf("approval_request_created sent %d times, want 2", len(e.events.requests))
	}
	inbox := items(t, e.do(t, request{method: http.MethodGet, path: "/requests", token: bob.access}))
	if len(inbox) != 1 || inbox[0]["preview_encrypted"].(map[string]any)["ciphertext"] != "aGk" || inbox[0]["preview_franking"] == nil {
		t.Fatalf("inbox %v", inbox)
	}
}

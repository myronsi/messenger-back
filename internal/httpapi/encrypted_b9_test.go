package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/messages"
)

func TestEncryptedReactionsAndPreviewsOverHTTP(t *testing.T) {
	e := newChatEnv(t)
	alice, bob := e.register(t, "alice_b9"), e.register(t, "bob_b9")
	chatID := e.encryptedChat(t, alice, bob)
	device := e.sessionID(t, alice)
	env := func(ciphertext string) map[string]any {
		return map[string]any{"algorithm": "m.megolm.v1.aes-sha2", "ciphertext": ciphertext, "session_id": "s1", "sender_key": "k1", "device_id": device}
	}
	send := func(body map[string]any) reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + chatID + "/messages", token: alice.access, body: body})
	}
	first := send(map[string]any{"client_temp_id": "first", "type": "text", "encrypted": env("aGVsbG8"), "franking_commitment": testCommitment})
	if first.Code != http.StatusCreated {
		t.Fatalf("send: %d %s", first.Code, first.Body)
	}
	msgID := first.json()["id"].(string)
	reply := send(map[string]any{"client_temp_id": "reply", "type": "text", "encrypted": env("cmVwbHk"), "franking_commitment": testCommitment, "reply_to": msgID})
	if reply.Code != http.StatusCreated {
		t.Fatalf("reply: %d %s", reply.Code, reply.Body)
	}
	preview, _ := reply.json()["reply_preview"].(map[string]any)
	if enc, _ := preview["encrypted"].(map[string]any); preview == nil || preview["id"] != msgID || enc["ciphertext"] != "aGVsbG8" {
		t.Fatalf("reply preview %v", preview)
	}

	dev := uuid.MustParse(device)
	rx := messages.EncryptedReaction{SessionID: dev, FrankingCommitment: testCommitment, Envelope: messages.Envelope{
		Algorithm: messages.MegolmAlgorithm, Ciphertext: "cmVhY3Q", SessionID: "s1", SenderKey: "k1", DeviceID: dev,
	}}
	reactionID, err := e.msgs.ReactEncrypted(context.Background(), idOf(t, e.uid(t, alice)), idOf(t, chatID), idOf(t, msgID), rx)
	if err != nil {
		t.Fatal(err)
	}
	path := "/chats/" + chatID + "/messages/" + msgID + "/reactions"
	listed := items(t, e.do(t, request{method: http.MethodGet, path: path, token: bob.access}))
	if len(listed) != 1 || listed[0]["reaction_id"] != FormatID(reactionID) || listed[0]["encrypted"] == nil {
		t.Fatalf("reaction page %v", listed)
	}
	if r := e.do(t, request{method: http.MethodGet, path: path + "?after=nope", token: bob.access}); r.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor: %d %s", r.Code, r.Body)
	}
	outsider := e.register(t, "eve_b9")
	if r := e.do(t, request{method: http.MethodGet, path: path, token: outsider.access}); r.Code/100 == 2 {
		t.Fatalf("outsider read reactions: %d %s", r.Code, r.Body)
	}
	var found map[string]any
	for _, m := range items(t, e.do(t, request{method: http.MethodGet, path: "/chats/" + chatID + "/messages", token: bob.access})) {
		if m["id"] == msgID {
			found = m
		}
	}
	if found == nil || found["reaction_total"] != float64(1) || len(found["encrypted_reactions"].([]any)) != 1 {
		t.Fatalf("history reactions %v", found)
	}

	lastMessage := func() map[string]any {
		for _, c := range items(t, e.do(t, request{method: http.MethodGet, path: "/chats", token: alice.access})) {
			if c["id"] == chatID {
				m, _ := c["last_message"].(map[string]any)
				return m
			}
		}
		t.Fatal("chat not listed")
		return nil
	}
	if m := lastMessage(); m["encrypted"] == nil || m["encrypted_truncated"] != nil {
		t.Fatalf("small preview %v", m)
	}
	if r := send(map[string]any{"client_temp_id": "big", "type": "text", "encrypted": env(strings.Repeat("A", 3500)), "franking_commitment": testCommitment}); r.Code != http.StatusCreated {
		t.Fatalf("big: %d %s", r.Code, r.Body)
	}
	if m := lastMessage(); m["encrypted"] != nil || m["franking"] != nil || m["encrypted_truncated"] != true {
		t.Fatalf("big preview %v", m)
	}
}

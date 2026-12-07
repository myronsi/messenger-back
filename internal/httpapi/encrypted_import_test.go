package httpapi

import (
	"net/http"
	"testing"
)

func TestEncryptedImportOverHTTP(t *testing.T) {
	e := newChatEnv(t)
	alice, bob, carol := e.register(t, "alice_ei"), e.register(t, "bob_ei"), e.register(t, "carol_ei")
	chat := e.encryptedChat(t, alice, bob)
	bobID := e.uid(t, bob)
	if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + chat + "/accept", token: bob.access}); r.Code != http.StatusNoContent {
		t.Fatalf("accept: %d %s", r.Code, r.Body)
	}
	start := func(chatID string, senders []map[string]any) reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + chatID + "/imports", token: alice.access, body: map[string]any{
			"source": "telegram", "message_count": 3, "file_count": 1,
			"first_at": "2020-01-01T10:00:00Z", "last_at": "2020-01-02T10:00:00Z", "senders": senders,
		}})
	}
	if r := start(chat, []map[string]any{{"key": "k1", "name": "Anna", "message_count": 1, "me": true}}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("names in an encrypted import: %d %s", r.Code, r.Body)
	}
	opaque := "Zm9vYmFyYmF6cXV4cXV1eHF1dXhxdXV4cXV1eHF1dXg"
	started := start(chat, []map[string]any{{"key": "k1", "message_count": 2, "me": true}, {"key": opaque, "message_count": 1, "user_id": bobID}})
	if started.Code != http.StatusCreated || started.json()["encrypted"] != true {
		t.Fatalf("start: %d %s", started.Code, started.Body)
	}
	if s := started.json()["senders"].([]any)[1].(map[string]any); s["name"] != nil || s["key"] != opaque {
		t.Fatalf("opaque sender %v", s)
	}
	id := started.json()["id"].(string)
	if started.json()["header_message_id"] != nil {
		t.Fatalf("header id before the first batch: %s", started.Body)
	}
	put := func(messages ...map[string]any) reply {
		return e.do(t, request{method: http.MethodPut, path: "/imports/" + id + "/messages", token: alice.access, body: map[string]any{"from_index": 0, "messages": messages}})
	}
	if r := put(map[string]any{"index": 0, "sender_key": "k1", "original_at": "2020-01-01T10:00:00Z", "type": "text", "content": "plain"}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("plain message in an encrypted import: %d %s", r.Code, r.Body)
	}
	if r := put(map[string]any{"index": 0, "sender_key": "k1", "original_at": "2020-01-01T10:00:00Z", "type": "text", "encrypted": e.envelope(t, alice, "aGk")}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("envelope without commitment: %d %s", r.Code, r.Body)
	}
	if r := put(map[string]any{"index": 0, "sender_key": "k1", "original_at": "2020-01-01T10:00:00Z", "type": "sticker", "sticker_id": "1", "encrypted": e.envelope(t, alice, "c3Q"), "franking_commitment": testCommitment}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cleartext sticker_id in an encrypted import: %d %s", r.Code, r.Body)
	}
	file := e.encryptedUpload(t, alice, "image", "")
	ok := put(
		map[string]any{"index": 0, "sender_key": "k1", "original_at": "2020-01-01T10:00:00Z", "type": "text", "encrypted": e.envelope(t, alice, "aGk"), "franking_commitment": testCommitment},
		map[string]any{"index": 1, "sender_key": opaque, "original_at": "2020-01-02T10:00:00Z", "type": "file", "attachment_ids": []string{file}, "encrypted": e.envelope(t, alice, "cGlj"), "franking_commitment": testCommitment, "reply_to_index": 0},
		map[string]any{"index": 2, "sender_key": "k1", "original_at": "2020-01-02T10:00:00Z", "type": "sticker", "encrypted": e.envelope(t, alice, "c3Q"), "franking_commitment": testCommitment},
	)
	if ok.Code != http.StatusOK || ok.json()["next_index"] != 3.0 {
		t.Fatalf("batch: %d %s", ok.Code, ok.Body)
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/imports/" + id + "/finish", token: alice.access}); r.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", r.Code, r.Body)
	}

	history, _ := e.history(t, bob, chat, "")
	var imported []map[string]any
	for _, m := range history {
		if m["import"] != nil && m["system_event"] == nil {
			imported = append(imported, m)
		}
	}
	if len(imported) != 3 {
		t.Fatalf("imported messages: %v", history)
	}
	if st := imported[2]; st["type"] != "sticker" || st["sticker"] != nil || st["attachment"] != nil || st["content"] != nil || st["encrypted"] == nil {
		t.Fatalf("encrypted imported sticker %v", st)
	}
	header := e.do(t, request{method: http.MethodGet, path: "/imports/" + id, token: bob.access})
	if header.Code != http.StatusOK || header.json()["header_message_id"] != imported[0]["id"] {
		t.Fatalf("header id: %d %s, first imported message %v", header.Code, header.Body, imported[0]["id"])
	}
	one := e.do(t, request{method: http.MethodGet, path: "/chats/" + chat + "/messages?around=" + imported[0]["id"].(string) + "&limit=1", token: bob.access})
	if items, _ := one.json()["items"].([]any); one.Code != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["id"] != imported[0]["id"] {
		t.Fatalf("header message alone: %d %s", one.Code, one.Body)
	}
	pic := imported[1]
	info := pic["import"].(map[string]any)
	if info["sender_key"] != opaque || info["sender_name"] != nil || info["sender_state"] != "unconfirmed" || pic["content"] != nil {
		t.Fatalf("encrypted imported message %v", pic)
	}
	if pic["encrypted"].(map[string]any)["ciphertext"] != "cGlj" || pic["franking"].(map[string]any)["commitment"] != testCommitment || pic["reply_to"] != imported[0]["id"] {
		t.Fatalf("envelope and stamp %v", pic)
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/imports/" + id + "/senders/" + opaque + "/decision", token: bob.access, body: map[string]any{"decision": "confirm"}}); r.Code != http.StatusOK || r.json()["state"] != "confirmed" {
		t.Fatalf("confirm on the key: %d %s", r.Code, r.Body)
	}

	plainChat := e.create(t, alice, e.uid(t, carol), "hello").json()["id"].(string)
	if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + plainChat + "/accept", token: carol.access}); r.Code != http.StatusNoContent {
		t.Fatalf("accept plain: %d %s", r.Code, r.Body)
	}
	plain := e.do(t, request{method: http.MethodPost, path: "/chats/" + plainChat + "/imports", token: alice.access, body: map[string]any{
		"source": "telegram", "message_count": 1, "file_count": 0,
		"first_at": "2020-01-01T10:00:00Z", "last_at": "2020-01-02T10:00:00Z", "senders": []map[string]any{{"key": "k1", "name": "Anna", "message_count": 1, "me": true}},
	}})
	if plain.Code != http.StatusCreated || plain.json()["encrypted"] != false {
		t.Fatalf("plain import: %d %s", plain.Code, plain.Body)
	}
	mixed := e.do(t, request{method: http.MethodPut, path: "/imports/" + plain.json()["id"].(string) + "/messages", token: alice.access, body: map[string]any{"from_index": 0, "messages": []map[string]any{
		{"index": 0, "sender_key": "k1", "original_at": "2020-01-01T10:00:00Z", "type": "text", "encrypted": e.envelope(t, alice, "aGk"), "franking_commitment": testCommitment},
	}}})
	if mixed.Code != http.StatusUnprocessableEntity {
		t.Fatalf("envelope in a plain import: %d %s", mixed.Code, mixed.Body)
	}
}

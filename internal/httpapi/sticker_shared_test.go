package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"testing"
)

func TestStickerPackBySlugForEncryptedChats(t *testing.T) {
	e := newChatEnv(t)
	alice, bob, carol := e.register(t, "alice"), e.register(t, "bob"), e.register(t, "carol")
	ctx := context.Background()

	pack := func(s session, title string) (string, string) {
		t.Helper()
		created := e.do(t, request{method: http.MethodPost, path: "/stickers/packs", token: s.access, body: map[string]any{"title": title}})
		if created.Code != http.StatusCreated {
			t.Fatalf("create: %d %s", created.Code, created.Body)
		}
		id, slug := created.json()["id"].(string), created.json()["slug"].(string)
		if r := e.do(t, request{method: http.MethodPost, path: "/stickers/packs/" + id + "/stickers", token: s.access,
			body: map[string]any{"attachment_id": e.stickerImage(t, s), "emoji": "🐱"}}); r.Code != http.StatusCreated {
			t.Fatalf("add: %d %s", r.Code, r.Body)
		}
		return id, slug
	}
	packID, slug := pack(alice, "Cats")
	base := "/stickers/packs/" + packID
	get := func(s session, query string) reply {
		t.Helper()
		return e.do(t, request{method: http.MethodGet, path: base + query, token: s.access})
	}
	loaded := func(r reply, deleted bool) {
		t.Helper()
		if r.Code != http.StatusOK {
			t.Fatalf("load by slug: %d %s", r.Code, r.Body)
		}
		body := r.json()
		items := body["stickers"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["image"] == nil {
			t.Fatalf("stickers: %v", items)
		}
		if got, _ := body["is_deleted"].(bool); got != deleted {
			t.Fatalf("is_deleted %v, want %v: %v", body["is_deleted"], deleted, body)
		}
		if body["is_installed"] != false {
			t.Fatalf("not in bob's panel: %v", body)
		}
	}

	if r := get(bob, "?slug=WRONGSLUG123"); r.Code != http.StatusNotFound {
		t.Fatalf("wrong slug: %d %s", r.Code, r.Body)
	}
	if r := get(bob, "?slug=x"); r.Code != http.StatusNotFound {
		t.Fatalf("malformed slug: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodGet, path: "/stickers/packs/999999999?slug=" + slug, token: bob.access}); r.Code != http.StatusNotFound {
		t.Fatalf("the slug of another pack: %d %s", r.Code, r.Body)
	}
	loaded(get(bob, "?slug="+slug), false)
	if r := get(bob, ""); r.Code != http.StatusNotFound {
		t.Fatalf("loading by slug opened the pack for bob: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPut, path: base + "/installation", token: bob.access}); r.Code != http.StatusNotFound {
		t.Fatalf("bob adds a pack he only loaded by slug: %d %s", r.Code, r.Body)
	}

	id, err := strconv.ParseInt(packID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Pool().Exec(ctx, `UPDATE sticker_packs SET hidden_at = now(), hidden_by = 'staff' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if r := get(bob, "?slug="+slug); r.Code != http.StatusNotFound {
		t.Fatalf("pack hidden after reports: %d %s", r.Code, r.Body)
	}
	if r := get(alice, "?slug="+slug); r.Code != http.StatusOK {
		t.Fatalf("the owner still sees her hidden pack: %d %s", r.Code, r.Body)
	}
	if _, err := e.store.Pool().Exec(ctx, `UPDATE sticker_packs SET hidden_at = NULL, hidden_by = NULL WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}

	if r := e.do(t, request{method: http.MethodDelete, path: base, token: alice.access}); r.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", r.Code, r.Body)
	}
	loaded(get(bob, "?slug="+slug), true)
	if r := get(bob, ""); r.Code != http.StatusNotFound {
		t.Fatalf("deleted pack without slug: %d %s", r.Code, r.Body)
	}

	carolPack, carolSlug := pack(carol, "Dogs")
	carolID, err := strconv.ParseInt(e.uid(t, carol), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Users().DeleteAccount(ctx, carolID); err != nil {
		t.Fatal(err)
	}
	base = "/stickers/packs/" + carolPack
	loaded(get(bob, "?slug="+carolSlug), true)
}

func TestEncryptedStickerSendsOnlyTheEnvelope(t *testing.T) {
	e := newChatEnv(t)
	alice, bob := e.register(t, "alice_es"), e.register(t, "bob_es")
	chat := e.encryptedChat(t, alice, bob)
	send := func(body map[string]any) reply {
		t.Helper()
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + chat + "/messages", token: alice.access, body: body})
	}
	sticker := map[string]any{"client_temp_id": "st1", "type": "sticker", "encrypted": e.envelope(t, alice, "c3Q"), "franking_commitment": testCommitment}
	leaky := map[string]any{"client_temp_id": "st2", "type": "sticker", "sticker_id": "1", "encrypted": e.envelope(t, alice, "c3Q"), "franking_commitment": testCommitment}
	if r := send(leaky); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cleartext sticker_id next to the envelope: %d %s", r.Code, r.Body)
	}
	sent := send(sticker)
	if sent.Code != http.StatusCreated {
		t.Fatalf("encrypted sticker: %d %s", sent.Code, sent.Body)
	}
	if m := sent.json(); m["type"] != "sticker" || m["sticker"] != nil || m["attachment"] != nil || m["content"] != nil || m["encrypted"] == nil {
		t.Fatalf("sent sticker %v", m)
	}
	history, _ := e.history(t, bob, chat, "")
	found := false
	for _, m := range history {
		if m["type"] == "sticker" {
			found = true
			if m["sticker"] != nil || m["attachment"] != nil || m["content"] != nil || m["encrypted"] == nil {
				t.Fatalf("history shows the sticker: %v", m)
			}
		}
	}
	if !found {
		t.Fatalf("sticker missing from history: %v", history)
	}
}

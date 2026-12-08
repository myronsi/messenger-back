package httpapi

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSealedPollsOverHTTP(t *testing.T) {
	e := newChatEnv(t)
	alice, bob := e.register(t, "alice_sp"), e.register(t, "bob_sp")
	chatID := e.encryptedChat(t, alice, bob)
	env := map[string]any{"algorithm": "m.megolm.v1.aes-sha2", "ciphertext": "cG9sbA", "session_id": "s1", "sender_key": "k1", "device_id": e.sessionID(t, alice)}
	key := strings.Repeat("Q", 43)
	poll := func(temp string, sealed map[string]any) reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + chatID + "/messages", token: alice.access, body: map[string]any{
			"client_temp_id": temp, "type": "poll", "encrypted": env, "sealed_poll": sealed, "franking_commitment": testCommitment,
		}})
	}
	quiz := poll("quiz", map[string]any{"quiz": true, "reveal_key": key, "close_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	if quiz.Code != http.StatusCreated {
		t.Fatalf("send: %d %s", quiz.Code, quiz.Body)
	}
	sealed, _ := quiz.json()["sealed_poll"].(map[string]any)
	if sealed == nil || quiz.json()["poll"] != nil || sealed["quiz"] != true || sealed["anonymous"] != true || sealed["reveal_key"] != key || sealed["votes_visible"] != true {
		t.Fatalf("creator's sealed poll %s", quiz.Body)
	}
	if r := poll("bad", map[string]any{"reveal_key": key}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reveal key without quiz: %d %s", r.Code, r.Body)
	}
	quizID := quiz.json()["id"].(string)
	base := "/chats/" + chatID + "/messages/" + quizID + "/poll/"
	asBob := func(method, path string, body any) reply {
		return e.do(t, request{method: method, path: base + path, token: bob.access, body: body})
	}
	if r := asBob(http.MethodGet, "sealed-votes", nil); r.Code != http.StatusOK || r.json()["visible"] != false || r.json()["reveal_key"] != nil || len(r.json()["votes"].([]any)) != 0 {
		t.Fatalf("votes before voting: %d %s", r.Code, r.Body)
	}
	if r := asBob(http.MethodPut, "sealed-vote", map[string]any{"ciphertext": "c2hvcnQ"}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("short ciphertext: %d %s", r.Code, r.Body)
	}
	if r := asBob(http.MethodPut, "votes", map[string]any{"options": []any{0}}); r.Code != http.StatusConflict || r.code() != "chat_encrypted" {
		t.Fatalf("plain vote: %d %s", r.Code, r.Body)
	}
	if r := asBob(http.MethodGet, "voters?option=0", nil); r.Code != http.StatusConflict || r.code() != "chat_encrypted" {
		t.Fatalf("voters: %d %s", r.Code, r.Body)
	}
	vote := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 80))
	voted := asBob(http.MethodPut, "sealed-vote", map[string]any{"ciphertext": vote})
	if voted.Code != http.StatusOK || voted.json()["reveal_key"] != key || voted.json()["my_vote"] != strings.TrimRight(vote, "=") || voted.json()["total_voters"] != float64(1) {
		t.Fatalf("vote: %d %s", voted.Code, voted.Body)
	}
	if r := asBob(http.MethodPut, "sealed-vote", map[string]any{"ciphertext": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 80))}); r.Code != http.StatusConflict || r.code() != "quiz_answered" {
		t.Fatalf("second quiz vote: %d %s", r.Code, r.Body)
	}
	votes := asBob(http.MethodGet, "sealed-votes?after=0", nil)
	list, _ := votes.json()["votes"].([]any)
	if votes.Code != http.StatusOK || votes.json()["visible"] != true || len(list) != 1 {
		t.Fatalf("votes after voting: %d %s", votes.Code, votes.Body)
	}
	entry := list[0].(map[string]any)
	if entry["voter_id"] != nil || len(entry["slot"].(string)) != 22 || entry["ciphertext"] != strings.TrimRight(vote, "=") {
		t.Fatalf("anonymous entry %v", entry)
	}

	public := poll("public", map[string]any{"anonymous": false})
	if public.Code != http.StatusCreated {
		t.Fatalf("public: %d %s", public.Code, public.Body)
	}
	pubBase := "/chats/" + chatID + "/messages/" + public.json()["id"].(string) + "/poll/"
	if r := e.do(t, request{method: http.MethodPut, path: pubBase + "sealed-vote", token: bob.access, body: map[string]any{"ciphertext": vote}}); r.Code != http.StatusOK {
		t.Fatalf("public vote: %d %s", r.Code, r.Body)
	}
	pub := e.do(t, request{method: http.MethodGet, path: pubBase + "sealed-votes", token: alice.access})
	pubList, _ := pub.json()["votes"].([]any)
	if len(pubList) != 1 || pubList[0].(map[string]any)["voter_id"] != e.uid(t, bob) || pubList[0].(map[string]any)["slot"] != nil {
		t.Fatalf("public entry %s", pub.Body)
	}
	if r := e.do(t, request{method: http.MethodPut, path: pubBase + "sealed-vote", token: bob.access, body: map[string]any{"ciphertext": nil}}); r.Code != http.StatusOK || r.json()["my_vote"] != nil {
		t.Fatalf("take back: %d %s", r.Code, r.Body)
	}

	var found map[string]any
	for _, m := range items(t, e.do(t, request{method: http.MethodGet, path: "/chats/" + chatID + "/messages", token: bob.access})) {
		if m["id"] == quizID {
			found = m
		}
	}
	if sp, _ := found["sealed_poll"].(map[string]any); sp == nil || sp["reveal_key"] != key || found["poll"] != nil {
		t.Fatalf("history sealed poll %v", found)
	}

	closed := e.do(t, request{method: http.MethodPost, path: base + "close", token: alice.access})
	if closed.Code != http.StatusOK {
		t.Fatalf("close: %d %s", closed.Code, closed.Body)
	}
	got := closed.json()
	if got["closed_at"] == nil || got["version"] == nil || got["reveal_key"] != key || got["votes_visible"] != true || got["options"] != nil || got["my_votes"] != nil || got["question"] != nil {
		t.Fatalf("closing a sealed poll answered %s", closed.Body)
	}
}

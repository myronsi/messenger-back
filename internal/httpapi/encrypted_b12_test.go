package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/events"
	"github.com/myronsi/messenger-back/internal/jobs"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/redis"
	"github.com/myronsi/messenger-back/internal/store/scylla"
	"github.com/myronsi/messenger-back/internal/testenv"
)

type emitLog struct {
	mu  sync.Mutex
	got []events.Event
}

func (l *emitLog) Emit(_ context.Context, e events.Event) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(l.got, e)
	return nil
}

func (l *emitLog) of(kind string, chatID int64) []events.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []events.Event
	for _, e := range l.got {
		if e.Type == kind && e.ChatID == chatID {
			out = append(out, e)
		}
	}
	return out
}

func (e *chatEnv) clear(t *testing.T, s session, chatID, scope, upTo string) reply {
	t.Helper()
	body := map[string]any{"scope": scope}
	if upTo != "" {
		body["up_to"] = upTo
	}
	return e.do(t, request{method: http.MethodPost, path: "/chats/" + chatID + "/clear", token: s.access, body: body})
}

func (e *chatEnv) pinForEveryone(t *testing.T, s session, chatID, messageID string) {
	t.Helper()
	if r := e.do(t, request{method: http.MethodPut, path: "/chats/" + chatID + "/messages/" + messageID + "/pin", token: s.access, body: map[string]any{"scope": "everyone"}}); r.Code/100 != 2 {
		t.Fatalf("pin: %d %s", r.Code, r.Body)
	}
}

func lineID(t *testing.T, e *chatEnv, s session, chatID string) string {
	t.Helper()
	got, _ := e.history(t, s, chatID, "?limit=100")
	for _, m := range got {
		if ev, _ := m["system_event"].(map[string]any); ev != nil && ev["kind"] == "encryption_enabled" {
			return m["id"].(string)
		}
	}
	t.Fatalf("no encryption_enabled line in %s", chatID)
	return ""
}

func derefID(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func historyIDs(t *testing.T, e *chatEnv, s session, chatID string) []string {
	t.Helper()
	got, _ := e.history(t, s, chatID, "")
	out := make([]string, 0, len(got))
	for _, m := range got {
		out = append(out, m["id"].(string))
	}
	return out
}

func TestClearUpToEncryptionInADirectChat(t *testing.T) {
	e := newChatEnv(t)
	ctx := context.Background()
	alice, bob := e.register(t, "alice_b12"), e.register(t, "bob_b12")
	chat := e.create(t, alice, e.uid(t, bob), "").json()["id"].(string)
	chatID := idOf(t, chat)
	oldFirst := e.send(t, alice, chat, "old-1", "plain before").json()["id"].(string)
	oldLast := e.send(t, bob, chat, "old-2", "plain reply").json()["id"].(string)
	e.pinForEveryone(t, alice, chat, oldFirst)

	if r := e.clear(t, alice, chat, "everyone", "encryption"); r.Code != http.StatusUnprocessableEntity || r.code() != "chat_not_encrypted" {
		t.Fatalf("plain chat: %d %s", r.Code, r.Body)
	}
	if r := e.clear(t, alice, chat, "me", "later"); r.Code != http.StatusUnprocessableEntity || r.code() != "validation_failed" {
		t.Fatalf("unknown up_to: %d %s", r.Code, r.Body)
	}

	e.finishE2EESetup(t, alice, true)
	e.finishE2EESetup(t, bob, true)
	if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + chat + "/encryption", token: alice.access}); r.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", r.Code, r.Body)
	}
	line := lineID(t, e, alice, chat)
	enc := e.do(t, request{method: http.MethodPost, path: "/chats/" + chat + "/messages", token: alice.access, body: map[string]any{
		"client_temp_id": "enc", "type": "text", "encrypted": e.envelope(t, alice, "aGk"), "franking_commitment": testCommitment,
	}})
	if enc.Code != http.StatusCreated {
		t.Fatalf("encrypted send: %d %s", enc.Code, enc.Body)
	}
	after := enc.json()["id"].(string)

	if r := e.clear(t, bob, chat, "everyone", "encryption"); r.Code != http.StatusNoContent {
		t.Fatalf("clear old history: %d %s", r.Code, r.Body)
	}
	for _, s := range []session{alice, bob} {
		got := historyIDs(t, e, s, chat)
		if len(got) != 2 || got[0] != line || got[1] != after {
			t.Fatalf("history keeps only the line and what follows: %v (line %s, after %s)", got, line, after)
		}
	}
	last := e.events.cleared[len(e.events.cleared)-1]
	if last.chatID != chatID || last.scope != "everyone" || last.before < idOf(t, oldLast) || last.before >= idOf(t, line) {
		t.Fatalf("history_cleared bound %+v, last plain %s, line %s", last, oldLast, line)
	}
	if evs := e.emitted.of(events.HistoryCleared, chatID); len(evs) != 1 || evs[0].MessageID != last.before {
		t.Fatalf("internal history_cleared: %+v", evs)
	}
	if _, err := e.store.MessagePins().SharedPin(ctx, chatID, idOf(t, oldFirst)); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("pin below the bound: %v", err)
	}
	if evs := e.emitted.of(events.EncryptionEnabled, chatID); len(evs) != 1 || evs[0].ActorID == 0 {
		t.Fatalf("encryption_enabled event: %+v", evs)
	}
}

func TestClearUpToEncryptionInAGroup(t *testing.T) {
	e := newChatEnv(t)
	ctx := context.Background()
	owner, carol := e.register(t, "owner_b12"), e.register(t, "carol_b12")
	e.openInvites(t, carol)
	gid := e.group(t, owner, "G", carol)
	poll := e.sendPoll(t, owner, gid, "p", map[string]any{"question": "Lunch?", "options": []string{"Yes", "No"}})
	if poll.Code != http.StatusCreated {
		t.Fatalf("poll: %d %s", poll.Code, poll.Body)
	}
	pollID := idOf(t, poll.json()["id"].(string))
	e.pinForEveryone(t, owner, gid, poll.json()["id"].(string))
	e.finishE2EESetup(t, owner, true)
	if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + gid + "/encryption", token: owner.access}); r.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", r.Code, r.Body)
	}

	if r := e.clear(t, carol, gid, "everyone", "encryption"); r.Code != http.StatusForbidden {
		t.Fatalf("member clears for everyone: %d %s", r.Code, r.Body)
	}
	if r := e.clear(t, carol, gid, "me", "encryption"); r.Code != http.StatusNoContent {
		t.Fatalf("member clears for herself: %d %s", r.Code, r.Body)
	}
	if polls, err := e.store.Polls().Polls(ctx, []int64{pollID}); err != nil || len(polls) != 1 {
		t.Fatalf("one member's clear keeps the poll: %v %v", polls, err)
	}
	if r := e.clear(t, owner, gid, "everyone", "encryption"); r.Code != http.StatusNoContent {
		t.Fatalf("owner clears for everyone: %d %s", r.Code, r.Body)
	}
	if polls, err := e.store.Polls().Polls(ctx, []int64{pollID}); err != nil || len(polls) != 0 {
		t.Fatalf("poll below the bound: %v %v", polls, err)
	}
	if _, err := e.store.MessagePins().SharedPin(ctx, idOf(t, gid), pollID); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("pin below the bound: %v", err)
	}
	line := lineID(t, e, owner, gid)
	if got := historyIDs(t, e, owner, gid); len(got) == 0 || got[0] != line {
		t.Fatalf("the line is the oldest message left: %v", got)
	}
}

func TestClearedByEveryMemberIsDeleted(t *testing.T) {
	e := newChatEnv(t)
	ctx := context.Background()
	alice, bob := e.register(t, "alice_r1"), e.register(t, "bob_r1")
	chat := e.create(t, alice, e.uid(t, bob), "").json()["id"].(string)
	chatID := idOf(t, chat)
	first := e.send(t, alice, chat, "one", "first").json()["id"].(string)
	second := e.send(t, bob, chat, "two", "second").json()["id"].(string)
	e.pinForEveryone(t, alice, chat, first)
	all := historyIDs(t, e, bob, chat)
	newest := idOf(t, all[len(all)-1])
	before := len(e.events.cleared)

	if r := e.clear(t, alice, chat, "me", ""); r.Code != http.StatusNoContent {
		t.Fatalf("alice clears: %d %s", r.Code, r.Body)
	}
	if c, err := e.store.Chats().Get(ctx, chatID); err != nil || c.ClearedBeforeMessageID != nil {
		t.Fatalf("one member cleared, the chat's bound stays: %+v %v", c.ClearedBeforeMessageID, err)
	}
	if evs := e.emitted.of(events.HistoryCleared, chatID); len(evs) != 0 {
		t.Fatalf("deleted after one member: %+v", evs)
	}
	if r := e.clear(t, bob, chat, "me", ""); r.Code != http.StatusNoContent {
		t.Fatalf("bob clears: %d %s", r.Code, r.Body)
	}
	c, err := e.store.Chats().Get(ctx, chatID)
	if err != nil || c.ClearedBeforeMessageID == nil || *c.ClearedBeforeMessageID != newest {
		t.Fatalf("floor: %v %v, want %d", derefID(c.ClearedBeforeMessageID), err, newest)
	}
	for _, ev := range e.events.cleared[before:] {
		if ev.scope == "everyone" || len(ev.recipients) > 1 {
			t.Fatalf("history_cleared to everyone: %+v", ev)
		}
	}
	evs := e.emitted.of(events.HistoryCleared, chatID)
	if len(evs) != 1 || evs[0].MessageID != newest {
		t.Fatalf("internal history_cleared: %+v", evs)
	}
	if _, err := e.store.MessagePins().SharedPin(ctx, chatID, idOf(t, first)); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("pin of the deleted history: %v", err)
	}

	repo := scylla.NewMessages(testenv.Scylla(t), 10*time.Second)
	if _, err := repo.Get(ctx, chatID, idOf(t, second)); err != nil {
		t.Fatalf("row before the clean-up: %v", err)
	}
	fields := map[string]string{}
	for k, v := range evs[0].Fields() {
		switch x := v.(type) {
		case string:
			fields[k] = x
		case int64:
			fields[k] = strconv.FormatInt(x, 10)
		}
	}
	cleanup := jobs.ChatCleanup(repo, nil, nil, e.store.Attachments(), time.Minute, nil)
	if err := cleanup(ctx, redis.Entry{ID: "1-0", Fields: fields}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first, second} {
		if _, err := repo.Get(ctx, chatID, idOf(t, id)); !errors.Is(err, scylla.ErrNotFound) {
			t.Fatalf("row %s after the clean-up: %v", id, err)
		}
	}

	if r := e.clear(t, alice, chat, "me", ""); r.Code != http.StatusNoContent {
		t.Fatalf("clearing again: %d %s", r.Code, r.Body)
	}
	if evs := e.emitted.of(events.HistoryCleared, chatID); len(evs) != 1 {
		t.Fatalf("an unchanged floor deletes nothing again: %+v", evs)
	}
}

func TestDeletedForMeByBothIsDeleted(t *testing.T) {
	e := newChatEnv(t)
	ctx := context.Background()
	alice, bob := e.register(t, "alice_r1d"), e.register(t, "bob_r1d")
	chat := e.create(t, alice, e.uid(t, bob), "").json()["id"].(string)
	chatID := idOf(t, chat)
	e.send(t, alice, chat, "one", "first")
	e.send(t, bob, chat, "two", "second")
	all := historyIDs(t, e, bob, chat)
	newest := idOf(t, all[len(all)-1])
	deleteForMe := func(s session) {
		t.Helper()
		if r := e.do(t, request{method: http.MethodDelete, path: "/chats/" + chat + "?scope=me", token: s.access}); r.Code != http.StatusNoContent {
			t.Fatalf("delete for me: %d %s", r.Code, r.Body)
		}
	}

	deleteForMe(alice)
	if evs := e.emitted.of(events.HistoryCleared, chatID); len(evs) != 0 {
		t.Fatalf("deleted after one side: %+v", evs)
	}
	deleteForMe(bob)
	c, err := e.store.Chats().Get(ctx, chatID)
	if err != nil || c.ClearedBeforeMessageID == nil || *c.ClearedBeforeMessageID != newest {
		t.Fatalf("floor: %v %v, want %d", derefID(c.ClearedBeforeMessageID), err, newest)
	}
	if evs := e.emitted.of(events.HistoryCleared, chatID); len(evs) != 1 || evs[0].MessageID != newest {
		t.Fatalf("internal history_cleared: %+v", evs)
	}
}

func TestDeletedForMeAfterTheOtherClearedIsDeleted(t *testing.T) {
	e := newChatEnv(t)
	ctx := context.Background()
	alice, bob := e.register(t, "alice_r1m"), e.register(t, "bob_r1m")
	chat := e.create(t, alice, e.uid(t, bob), "").json()["id"].(string)
	chatID := idOf(t, chat)
	e.send(t, alice, chat, "one", "first")
	all := historyIDs(t, e, bob, chat)
	newest := idOf(t, all[len(all)-1])

	if r := e.clear(t, bob, chat, "me", ""); r.Code != http.StatusNoContent {
		t.Fatalf("bob clears: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodDelete, path: "/chats/" + chat + "?scope=me", token: alice.access}); r.Code != http.StatusNoContent {
		t.Fatalf("alice deletes for me: %d %s", r.Code, r.Body)
	}
	if c, err := e.store.Chats().Get(ctx, chatID); err != nil || c.ClearedBeforeMessageID == nil || *c.ClearedBeforeMessageID != newest {
		t.Fatalf("floor: %v %v, want %d", derefID(c.ClearedBeforeMessageID), err, newest)
	}
	if evs := e.emitted.of(events.HistoryCleared, chatID); len(evs) != 1 {
		t.Fatalf("internal history_cleared: %+v", evs)
	}
}

func TestOnboardingStop(t *testing.T) {
	e := newChatEnv(t)
	alice, bob, carol := e.register(t, "alice_stop"), e.register(t, "bob_stop"), e.register(t, "carol_stop")
	e.openInvites(t, bob)
	plain := e.create(t, alice, e.uid(t, bob), "hello").json()["id"].(string)
	gid := e.group(t, alice, "G", bob)
	encrypted := e.encryptedChat(t, alice, carol)
	e.finishE2EESetup(t, bob, true)

	onboarding := func() any {
		return e.do(t, request{method: http.MethodGet, path: "/me", token: alice.access}).json()["e2ee_onboarding"]
	}
	if got := onboarding(); got != "open" {
		t.Fatalf("e2ee_onboarding before the stop: %v", got)
	}
	e.e2ee.SetOnboardingStopped(true)
	if got := onboarding(); got != "stopped" {
		t.Fatalf("e2ee_onboarding after the stop: %v", got)
	}

	closed := func(name string, r reply) {
		t.Helper()
		if r.Code != http.StatusForbidden || r.code() != "e2ee_onboarding_closed" {
			t.Fatalf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	closed("direct switch", e.do(t, request{method: http.MethodPost, path: "/chats/" + plain + "/encryption", token: alice.access}))
	closed("group switch", e.do(t, request{method: http.MethodPost, path: "/chats/" + gid + "/encryption", token: alice.access}))
	closed("encrypted group", e.do(t, request{method: http.MethodPost, path: "/groups", token: alice.access, body: map[string]any{"name": "S", "encrypted": true, "member_ids": []string{}}}))

	if r := e.create(t, bob, e.uid(t, carol), "hi"); r.Code != http.StatusCreated || r.json()["encrypted"] == true {
		t.Fatalf("a new chat of two set-up people starts plain: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + encrypted + "/encryption", token: alice.access}); r.Code != http.StatusOK {
		t.Fatalf("an encrypted chat stays: %d %s", r.Code, r.Body)
	}
	sent := e.do(t, request{method: http.MethodPost, path: "/chats/" + encrypted + "/messages", token: carol.access, body: map[string]any{
		"client_temp_id": "still", "type": "text", "encrypted": e.envelope(t, carol, "aGk"), "franking_commitment": testCommitment,
	}})
	if sent.Code != http.StatusCreated {
		t.Fatalf("set-up users keep sending: %d %s", sent.Code, sent.Body)
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/groups", token: alice.access, body: map[string]any{"name": "Plain", "member_ids": []string{}}}); r.Code != http.StatusCreated {
		t.Fatalf("plain groups stay: %d %s", r.Code, r.Body)
	}

	e.e2ee.SetOnboardingStopped(false)
	if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + plain + "/encryption", token: alice.access}); r.Code != http.StatusOK {
		t.Fatalf("switch after reopening: %d %s", r.Code, r.Body)
	}
}

func TestFirstCrossSigningUploadStops(t *testing.T) {
	e := newE2EEEnv(t)
	anna, boris := e.register(t, "anna_stop"), e.register(t, "boris_stop")
	userOf := func(s session) string {
		return e.do(t, request{method: http.MethodGet, path: "/e2ee/sync", token: s.access}).json()["user_id"].(string)
	}
	upload := func(s session, body map[string]any) reply {
		return e.do(t, request{method: http.MethodPost, path: "/e2ee/keys/device-signing/upload", token: s.access, body: body})
	}
	borisKeys := crossSigningBody(t, userOf(boris))
	if r := upload(boris, borisKeys); r.Code != http.StatusOK {
		t.Fatalf("boris before the stop: %d %s", r.Code, r.Body)
	}
	e.svc.SetOnboardingStopped(true)
	if r := upload(anna, crossSigningBody(t, userOf(anna))); r.Code != http.StatusForbidden || r.code() != "e2ee_onboarding_closed" {
		t.Fatalf("first upload while stopped: %d %s", r.Code, r.Body)
	}
	if r := upload(boris, borisKeys); r.Code != http.StatusOK {
		t.Fatalf("a set-up user uploads again: %d %s", r.Code, r.Body)
	}
}

func TestFrankingCommitmentIsRequired(t *testing.T) {
	e := newChatEnv(t)
	alice, bob := e.register(t, "alice_l26"), e.register(t, "bob_l26")
	chat := e.encryptedChat(t, alice, bob)
	env := e.envelope(t, alice, "aGk")
	send := func(body map[string]any) reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + chat + "/messages", token: alice.access, body: body})
	}
	if r := send(map[string]any{"client_temp_id": "bare", "type": "text", "encrypted": env}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("send without a commitment: %d %s", r.Code, r.Body)
	}
	sent := send(map[string]any{"client_temp_id": "ok", "type": "text", "encrypted": env, "franking_commitment": testCommitment})
	if sent.Code != http.StatusCreated || sent.json()["franking"] == nil {
		t.Fatalf("send: %d %s", sent.Code, sent.Body)
	}
	msgID := sent.json()["id"].(string)
	if r := e.do(t, request{method: http.MethodPatch, path: "/messages/" + msgID, token: alice.access, body: map[string]any{"encrypted": env}}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("edit without a commitment: %d %s", r.Code, r.Body)
	}
	dev := uuid.MustParse(e.sessionID(t, alice))
	rx := messages.EncryptedReaction{SessionID: dev, Envelope: messages.Envelope{
		Algorithm: messages.MegolmAlgorithm, Ciphertext: "cmVhY3Q", SessionID: "s1", SenderKey: "k1", DeviceID: dev,
	}}
	if _, err := e.msgs.ReactEncrypted(context.Background(), idOf(t, e.uid(t, alice)), idOf(t, chat), idOf(t, msgID), rx); !errors.Is(err, messages.ErrInvalid) {
		t.Fatalf("reaction without a commitment: %v", err)
	}
}

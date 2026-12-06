package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/myronsi/messenger-back/internal/chats"
)

func (e *chatEnv) systemLines(t *testing.T, s session, chatID, kind string) []map[string]any {
	t.Helper()
	r := e.do(t, request{method: http.MethodGet, path: "/chats/" + chatID + "/messages?limit=100", token: s.access})
	if r.Code != http.StatusOK {
		t.Fatalf("messages: %d %s", r.Code, r.Body)
	}
	var out []map[string]any
	for _, m := range items(t, r) {
		if ev, _ := m["system_event"].(map[string]any); ev != nil && ev["kind"] == kind {
			out = append(out, ev)
		}
	}
	return out
}

func (e *chatEnv) id(t *testing.T, s session) int64 {
	t.Helper()
	id, err := strconv.ParseInt(e.uid(t, s), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCreateEncryptedGroupOverHTTP(t *testing.T) {
	e := newChatEnv(t)
	owner, ready, unready := e.register(t, "owner_eg"), e.register(t, "ready_eg"), e.register(t, "unready_eg")
	e.openInvites(t, ready, unready)
	create := func(body map[string]any) reply {
		return e.do(t, request{method: http.MethodPost, path: "/groups", token: owner.access, body: body})
	}
	members := []string{e.uid(t, ready), e.uid(t, unready)}

	if r := create(map[string]any{"name": "News", "mode": "channel", "encrypted": true, "member_ids": []string{}}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("encrypted channel: %d %s", r.Code, r.Body)
	}
	if r := create(map[string]any{"name": "Secret", "encrypted": true, "member_ids": members}); r.Code != http.StatusConflict || r.code() != "e2ee_not_ready" {
		t.Fatalf("creator not ready: %d %s", r.Code, r.Body)
	}
	e.finishE2EESetup(t, owner, true)
	e.finishE2EESetup(t, ready, true)
	r := create(map[string]any{"name": "Secret", "encrypted": true, "member_ids": members})
	if r.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	g := r.json()
	gid := g["id"].(string)
	if g["encrypted"] != true || g["encrypted_since"] == nil || g["member_count"] != float64(2) || g["history_for_link_joins"] != false {
		t.Fatalf("group: %s", r.Body)
	}
	if lines := e.systemLines(t, owner, gid, "encryption_enabled"); len(lines) != 1 {
		t.Fatalf("encryption_enabled lines: %v", lines)
	}
	inbox := items(t, e.do(t, request{method: http.MethodGet, path: "/requests", token: unready.access}))
	if len(inbox) != 1 {
		t.Fatalf("invitation for the member without setup: %v", inbox)
	}
	accept := func() reply {
		return e.do(t, request{method: http.MethodPost, path: "/requests/" + inbox[0]["id"].(string) + "/approve", token: unready.access})
	}
	if r := accept(); r.Code != http.StatusConflict || r.code() != "e2ee_not_ready" {
		t.Fatalf("accept without setup: %d %s", r.Code, r.Body)
	}
	e.finishE2EESetup(t, unready, true)
	if r := accept(); r.Code != http.StatusOK {
		t.Fatalf("accept after setup: %d %s", r.Code, r.Body)
	}
	if joined := e.systemLines(t, owner, gid, "member_joined"); len(joined) != 1 || joined[0]["invited_by"] != e.uid(t, owner) || joined[0]["actor_id"] != e.uid(t, unready) || joined[0]["joined_by_link"] != nil {
		t.Fatalf("member_joined of the accepted invitation: %v", joined)
	}

	late := e.register(t, "late_eg")
	e.openInvites(t, late)
	add := e.do(t, request{method: http.MethodPost, path: "/groups/" + gid + "/participants", token: owner.access, body: map[string]any{"user_id": e.uid(t, late)}})
	if add.Code != http.StatusOK {
		t.Fatalf("add a user without setup: %d %s", add.Code, add.Body)
	}
	if n := add.json()["member_count"]; n != float64(3) {
		t.Fatalf("user without setup was added: %s", add.Body)
	}
	if inbox := items(t, e.do(t, request{method: http.MethodGet, path: "/requests", token: late.access})); len(inbox) != 1 {
		t.Fatalf("invitation instead of adding: %v", inbox)
	}
	e.finishE2EESetup(t, late, true)
	lateReady := e.register(t, "late_ready_eg")
	e.openInvites(t, lateReady)
	e.finishE2EESetup(t, lateReady, true)
	if r := e.do(t, request{method: http.MethodPost, path: "/groups/" + gid + "/participants", token: owner.access, body: map[string]any{"user_id": e.uid(t, lateReady)}}); r.Code != http.StatusOK || r.json()["member_count"] != float64(4) {
		t.Fatalf("add a ready user: %d %s", r.Code, r.Body)
	}
	added := e.systemLines(t, owner, gid, "member_added")
	if len(added) != 1 || added[0]["invited_by"] != e.uid(t, owner) || added[0]["target_id"] != e.uid(t, lateReady) {
		t.Fatalf("member_added lines: %v", added)
	}
}

func TestInviteLinkJoinOfAnEncryptedGroup(t *testing.T) {
	e := newChatEnv(t)
	owner, admin, bob := e.register(t, "owner_il"), e.register(t, "admin_il"), e.register(t, "bob_il")
	e.finishE2EESetup(t, owner, true)
	e.finishE2EESetup(t, admin, true)
	e.openInvites(t, admin)
	gid := e.do(t, request{method: http.MethodPost, path: "/groups", token: owner.access, body: map[string]any{"name": "Secret", "encrypted": true, "member_ids": []string{e.uid(t, admin)}}}).json()["id"].(string)
	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + gid + "/participants/" + e.uid(t, admin), token: owner.access, body: map[string]any{"role": "admin"}}); r.Code != http.StatusOK {
		t.Fatalf("make admin: %d %s", r.Code, r.Body)
	}
	link := e.do(t, request{method: http.MethodPost, path: "/groups/" + gid + "/invite-links", token: admin.access, body: map[string]any{}})
	if link.Code != http.StatusCreated {
		t.Fatalf("link: %d %s", link.Code, link.Body)
	}
	token := link.json()["token"].(string)

	if card := e.do(t, request{method: http.MethodGet, path: "/public/invites/" + token}); card.Code != http.StatusOK || card.json()["encrypted"] != true {
		t.Fatalf("public invite card: %d %s", card.Code, card.Body)
	}
	pv := e.do(t, request{method: http.MethodGet, path: "/invites/" + token, token: bob.access})
	if grp, _ := pv.json()["group"].(map[string]any); pv.Code != http.StatusOK || grp["encrypted"] != true {
		t.Fatalf("invite preview: %d %s", pv.Code, pv.Body)
	}
	join := func() reply {
		return e.do(t, request{method: http.MethodPost, path: "/invites/" + token + "/join", token: bob.access})
	}
	if r := join(); r.Code != http.StatusConflict || r.code() != "e2ee_not_ready" {
		t.Fatalf("join without setup: %d %s", r.Code, r.Body)
	}
	e.finishE2EESetup(t, bob, true)
	if r := join(); r.Code != http.StatusOK {
		t.Fatalf("join: %d %s", r.Code, r.Body)
	}
	joined := e.systemLines(t, owner, gid, "member_joined")
	if len(joined) != 1 || joined[0]["invited_by"] != e.uid(t, admin) || joined[0]["joined_by_link"] != true {
		t.Fatalf("member_joined: %v", joined)
	}

	patch := func(s session, on bool) reply {
		return e.do(t, request{method: http.MethodPatch, path: "/groups/" + gid, token: s.access, body: map[string]any{"history_for_link_joins": on}})
	}
	if r := patch(bob, true); r.Code != http.StatusForbidden {
		t.Fatalf("member sets history_for_link_joins: %d %s", r.Code, r.Body)
	}
	if r := patch(admin, true); r.Code != http.StatusOK || r.json()["history_for_link_joins"] != true {
		t.Fatalf("admin sets history_for_link_joins: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + gid, token: admin.access, body: map[string]any{"history_for_link_joins": "yes"}}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("not a boolean: %d %s", r.Code, r.Body)
	}

	if r := e.do(t, request{method: http.MethodPut, path: "/groups/" + gid + "/public-name", token: owner.access, body: map[string]any{"public_name": "secret_group"}}); r.Code != http.StatusConflict || r.code() != "chat_encrypted" {
		t.Fatalf("public name on an encrypted group: %d %s", r.Code, r.Body)
	}
}

func TestSwitchGroupToEncryptionOverHTTP(t *testing.T) {
	e := newChatEnv(t)
	owner, bob, carol, outsider := e.register(t, "owner_sw"), e.register(t, "bob_sw"), e.register(t, "carol_sw"), e.register(t, "out_sw")
	gid := e.group(t, owner, "Team", bob, carol)
	cid, _ := strconv.ParseInt(gid, 10, 64)
	preview := func(s session) reply {
		return e.do(t, request{method: http.MethodGet, path: "/chats/" + gid + "/encryption/preview", token: s.access})
	}
	encrypt := func(s session) reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + gid + "/encryption", token: s.access})
	}

	if r := preview(bob); r.Code != http.StatusForbidden {
		t.Fatalf("member preview: %d %s", r.Code, r.Body)
	}
	if r := preview(outsider); r.Code != http.StatusNotFound {
		t.Fatalf("outsider preview: %d %s", r.Code, r.Body)
	}
	if r := preview(owner); r.Code != http.StatusOK || r.json()["allowed"] != false || r.json()["reason"] != "e2ee_not_ready" || r.json()["member_count"] != float64(3) || r.json()["not_ready_count"] != float64(3) {
		t.Fatalf("preview, owner not ready: %d %s", r.Code, r.Body)
	}
	if r := encrypt(owner); r.Code != http.StatusConflict || r.code() != "e2ee_not_ready" {
		t.Fatalf("switch, owner not ready: %d %s", r.Code, r.Body)
	}
	e.finishE2EESetup(t, owner, true)
	e.finishE2EESetup(t, carol, true)
	if r := e.do(t, request{method: http.MethodPut, path: "/groups/" + gid + "/public-name", token: owner.access, body: map[string]any{"public_name": "team_sw"}}); r.Code != http.StatusOK {
		t.Fatalf("public name: %d %s", r.Code, r.Body)
	}
	if r := preview(owner); r.json()["reason"] != "chat_public" {
		t.Fatalf("preview of a public group: %s", r.Body)
	}
	if r := encrypt(owner); r.Code != http.StatusConflict || r.code() != "chat_public" {
		t.Fatalf("switch a public group: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodDelete, path: "/groups/" + gid + "/public-name", token: owner.access}); r.Code != http.StatusOK {
		t.Fatalf("clear public name: %d %s", r.Code, r.Body)
	}
	if r := preview(owner); r.json()["allowed"] != true || r.json()["not_ready_count"] != float64(1) {
		t.Fatalf("preview before switch: %s", r.Body)
	}
	if r := encrypt(bob); r.Code != http.StatusForbidden {
		t.Fatalf("member switches: %d %s", r.Code, r.Body)
	}

	sw := encrypt(owner)
	if sw.Code != http.StatusOK || sw.json()["encrypted_since"] == nil {
		t.Fatalf("switch: %d %s", sw.Code, sw.Body)
	}
	if again := encrypt(owner); again.Code != http.StatusOK || again.json()["encrypted_since"] != sw.json()["encrypted_since"] {
		t.Fatalf("second switch: %d %s", again.Code, again.Body)
	}
	if lines := e.systemLines(t, owner, gid, "encryption_enabled"); len(lines) != 1 || lines[0]["actor_id"] != e.uid(t, owner) {
		t.Fatalf("encryption_enabled: %v", lines)
	}
	bobID, ownerID := e.id(t, bob), e.id(t, owner)
	setup := e.events.userEventsOf(chats.EventSetupNeeded)
	if len(setup) != 1 || setup[0].chatID != cid || !slices.Equal(setup[0].userIDs, []int64{bobID}) {
		t.Fatalf("e2ee_setup_needed events: %+v", setup)
	}
	notices := e.setup.all()
	if len(notices) != 1 || !slices.Equal(notices[0].UserIDs, []int64{bobID}) || notices[0].ChatName != "Team" || notices[0].ActorName == "" {
		t.Fatalf("setup push: %+v", notices)
	}
	group := func(s session) map[string]any {
		r := e.do(t, request{method: http.MethodGet, path: "/groups/" + gid, token: s.access})
		if r.Code != http.StatusOK {
			t.Fatalf("group: %d %s", r.Code, r.Body)
		}
		return r.json()
	}
	if g := group(bob); g["encrypted"] != true || g["my_history_pending"] != true {
		t.Fatalf("bob's view: %v", g)
	}
	if g := group(carol); g["my_history_pending"] != false {
		t.Fatalf("carol's view: %v", g)
	}
	if r := preview(owner); r.json()["allowed"] != false || r.json()["reason"] != "conflict" {
		t.Fatalf("preview after switch: %s", r.Body)
	}

	requests := func(s session) reply {
		return e.do(t, request{method: http.MethodGet, path: "/groups/" + gid + "/history-requests", token: s.access})
	}
	if r := requests(owner); r.Code != http.StatusOK || len(r.json()["user_ids"].([]any)) != 0 {
		t.Fatalf("requests before bob is ready: %d %s", r.Code, r.Body)
	}
	e.finishE2EESetup(t, bob, true)
	e.chats.UserReady(context.Background(), bobID)
	asked := e.events.userEventsOf(chats.EventHistoryRequested)
	if len(asked) != 1 || asked[0].chatID != cid || !slices.Equal(asked[0].userIDs, []int64{ownerID}) {
		t.Fatalf("group_history_requested: %+v", asked)
	}
	if r := requests(carol); r.Code != http.StatusForbidden {
		t.Fatalf("member lists requests: %d %s", r.Code, r.Body)
	}
	if r := requests(owner); r.Code != http.StatusOK || len(r.json()["user_ids"].([]any)) != 1 || r.json()["user_ids"].([]any)[0] != e.uid(t, bob) {
		t.Fatalf("requests: %d %s", r.Code, r.Body)
	}
	done := func(s session) reply {
		return e.do(t, request{method: http.MethodPost, path: "/groups/" + gid + "/history-requests/" + e.uid(t, bob) + "/done", token: s.access})
	}
	if r := done(carol); r.Code != http.StatusForbidden {
		t.Fatalf("member answers: %d %s", r.Code, r.Body)
	}
	if r := done(owner); r.Code != http.StatusNoContent {
		t.Fatalf("done: %d %s", r.Code, r.Body)
	}
	if r := done(owner); r.Code != http.StatusConflict {
		t.Fatalf("second done: %d %s", r.Code, r.Body)
	}
	if g := group(bob); g["my_history_pending"] != false {
		t.Fatalf("bob after done: %v", g)
	}
}

func TestMemberIDsAndSwitchOffOverHTTP(t *testing.T) {
	e := newChatEnv(t)
	owner, bob, outsider := e.register(t, "owner_off"), e.register(t, "bob_off"), e.register(t, "out_off")
	e.finishE2EESetup(t, owner, true)
	e.finishE2EESetup(t, bob, true)
	plain := e.group(t, owner, "Plain", bob)
	if r := e.do(t, request{method: http.MethodGet, path: "/groups/" + plain + "/member-ids", token: owner.access}); r.Code != http.StatusConflict {
		t.Fatalf("member ids of a plain group: %d %s", r.Code, r.Body)
	}
	e.openInvites(t, bob)
	gid := e.do(t, request{method: http.MethodPost, path: "/groups", token: owner.access, body: map[string]any{"name": "Secret", "encrypted": true, "member_ids": []string{e.uid(t, bob)}}}).json()["id"].(string)
	ids := func(s session, etag string) reply {
		req := request{method: http.MethodGet, path: "/groups/" + gid + "/member-ids", token: s.access}
		if etag != "" {
			req.header = map[string]string{"If-None-Match": etag}
		}
		return e.do(t, req)
	}
	if r := ids(outsider, ""); r.Code != http.StatusNotFound {
		t.Fatalf("outsider: %d %s", r.Code, r.Body)
	}
	first := ids(bob, "")
	want := []string{e.uid(t, owner), e.uid(t, bob)}
	slices.SortFunc(want, func(a, b string) int {
		x, _ := strconv.ParseInt(a, 10, 64)
		y, _ := strconv.ParseInt(b, 10, 64)
		return int(x - y)
	})
	got := first.json()["user_ids"].([]any)
	if first.Code != http.StatusOK || len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("member ids: %d %s", first.Code, first.Body)
	}
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag")
	}
	if r := ids(owner, etag); r.Code != http.StatusNotModified {
		t.Fatalf("same members: %d %s", r.Code, r.Body)
	}
	carol := e.register(t, "carol_off")
	e.finishE2EESetup(t, carol, true)
	e.openInvites(t, carol)
	if r := e.do(t, request{method: http.MethodPost, path: "/groups/" + gid + "/participants", token: owner.access, body: map[string]any{"user_id": e.uid(t, carol)}}); r.Code != http.StatusOK {
		t.Fatalf("add carol: %d %s", r.Code, r.Body)
	}
	if r := ids(owner, etag); r.Code != http.StatusOK || r.Header().Get("ETag") == etag || len(r.json()["user_ids"].([]any)) != 3 {
		t.Fatalf("after a join: %d %s", r.Code, r.Body)
	}

	disable := func(s session) reply {
		return e.do(t, request{method: http.MethodPost, path: "/groups/" + gid + "/encryption/disable", token: s.access})
	}
	if r := disable(bob); r.Code != http.StatusForbidden {
		t.Fatalf("member switches off: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/groups/" + plain + "/encryption/disable", token: owner.access}); r.Code != http.StatusConflict {
		t.Fatalf("switch off a plain group: %d %s", r.Code, r.Body)
	}
	off := disable(owner)
	if off.Code != http.StatusOK || off.json()["encrypted"] != false || off.json()["encrypted_until"] == nil {
		t.Fatalf("switch off: %d %s", off.Code, off.Body)
	}
	if again := disable(owner); again.Code != http.StatusOK || again.json()["encrypted_until"] != off.json()["encrypted_until"] {
		t.Fatalf("second switch off: %d %s", again.Code, again.Body)
	}
	if lines := e.systemLines(t, owner, gid, "encryption_disabled"); len(lines) != 1 {
		t.Fatalf("encryption_disabled lines: %v", lines)
	}
	if chat := e.do(t, request{method: http.MethodGet, path: "/chats/" + gid, token: bob.access}); chat.json()["encrypted_until"] == nil {
		t.Fatalf("chat after switch-off: %s", chat.Body)
	}
	send := func(body map[string]any) reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + gid + "/messages", token: bob.access, body: body})
	}
	env := map[string]any{"algorithm": "m.megolm.v1.aes-sha2", "ciphertext": "aGVsbG8", "session_id": "s1", "sender_key": "k1", "device_id": e.sessionID(t, bob)}
	if r := send(map[string]any{"client_temp_id": "enc", "type": "text", "encrypted": env, "franking_commitment": testCommitment}); r.Code != http.StatusConflict || r.code() != "chat_not_encrypted" {
		t.Fatalf("envelope after switch-off: %d %s", r.Code, r.Body)
	}
	if r := send(map[string]any{"client_temp_id": "plain", "type": "text", "content": "hello"}); r.Code != http.StatusCreated {
		t.Fatalf("plain after switch-off: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + gid + "/encryption", token: owner.access}); r.Code != http.StatusConflict || r.code() != "conflict" {
		t.Fatalf("switch on again: %d %s", r.Code, r.Body)
	}
	if r := ids(owner, ""); r.Code != http.StatusConflict {
		t.Fatalf("member ids after switch-off: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPut, path: "/groups/" + gid + "/public-name", token: owner.access, body: map[string]any{"public_name": "was_secret"}}); r.Code != http.StatusOK {
		t.Fatalf("public name after switch-off: %d %s", r.Code, r.Body)
	}
}

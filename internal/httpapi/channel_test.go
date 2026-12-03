package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func (e *chatEnv) channel(t *testing.T, owner session, name string, subscribers ...session) string {
	t.Helper()
	ids := make([]string, len(subscribers))
	for i, m := range subscribers {
		ids[i] = e.uid(t, m)
	}
	e.openInvites(t, subscribers...)
	r := e.do(t, request{method: http.MethodPost, path: "/groups", token: owner.access, body: map[string]any{"name": name, "member_ids": ids, "mode": "channel"}})
	if r.Code != http.StatusCreated {
		t.Fatalf("create channel: %d %s", r.Code, r.Body)
	}
	g := r.json()
	if g["group_mode"] != "channel" || len(g["members"].([]any)) != 0 || g["member_count"] != float64(len(subscribers)+1) {
		t.Fatalf("created channel: %s", r.Body)
	}
	return g["id"].(string)
}

func TestChannelOnlyOwnerAndAdminsPost(t *testing.T) {
	e := newChatEnv(t)
	owner, bob, carol := e.register(t, "owner"), e.register(t, "bob"), e.register(t, "carol")
	cid := e.channel(t, owner, "News", bob, carol)

	if r := e.do(t, request{method: http.MethodPost, path: "/groups", token: owner.access, body: map[string]any{"name": "X", "member_ids": []string{}, "mode": "broadcast"}}); r.Code != http.StatusUnprocessableEntity && r.Code != http.StatusBadRequest {
		t.Fatalf("unknown mode: %d %s", r.Code, r.Body)
	}

	post := e.send(t, owner, cid, "o-1", "Hello subscribers")
	if post.Code != http.StatusCreated {
		t.Fatalf("owner posts: %d %s", post.Code, post.Body)
	}
	postID := post.json()["id"].(string)
	if r := e.send(t, bob, cid, "b-1", "Hi"); r.Code != http.StatusForbidden {
		t.Fatalf("subscriber posts: %d %s", r.Code, r.Body)
	}
	if kept := items(t, e.do(t, request{method: http.MethodGet, path: "/chats/" + cid + "/unsent", token: bob.access})); len(kept) != 0 {
		t.Fatalf("a refused channel post was kept as unsent: %v", kept)
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/messages/" + postID + "/forward", token: bob.access, body: map[string]any{"chat_ids": []string{cid}}}); r.Code != http.StatusForbidden {
		t.Fatalf("subscriber forwards into the channel: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPut, path: "/chats/" + cid + "/messages/" + postID + "/pin", token: bob.access, body: map[string]any{"scope": "everyone"}}); r.Code != http.StatusForbidden {
		t.Fatalf("subscriber pins for everyone: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPut, path: "/chats/" + cid + "/messages/" + postID + "/pin", token: bob.access, body: map[string]any{"scope": "me"}}); r.Code != http.StatusOK && r.Code != http.StatusCreated {
		t.Fatalf("subscriber pins for themself: %d %s", r.Code, r.Body)
	}

	carolID := e.uid(t, carol)
	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + cid + "/participants/" + carolID, token: owner.access, body: map[string]any{"role": "moderator"}}); r.Code != http.StatusOK {
		t.Fatalf("make carol a moderator: %d %s", r.Code, r.Body)
	}
	if r := e.send(t, carol, cid, "c-1", "As a moderator"); r.Code != http.StatusForbidden {
		t.Fatalf("moderator posts: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + cid + "/participants/" + carolID, token: owner.access, body: map[string]any{"role": "admin"}}); r.Code != http.StatusOK {
		t.Fatalf("make carol an admin: %d %s", r.Code, r.Body)
	}
	if r := e.send(t, carol, cid, "c-2", "As an admin"); r.Code != http.StatusCreated {
		t.Fatalf("admin posts: %d %s", r.Code, r.Body)
	}

	poll := e.sendPoll(t, owner, cid, "o-poll", map[string]any{"question": "Next topic?", "options": []string{"Go", "React"}, "anonymous": false})
	if poll.Code != http.StatusCreated {
		t.Fatalf("owner posts a poll: %d %s", poll.Code, poll.Body)
	}
	pollID := poll.json()["id"].(string)
	if r := e.vote(t, bob, cid, pollID, 0); r.Code != http.StatusOK {
		t.Fatalf("subscriber votes: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodGet, path: "/chats/" + cid + "/messages/" + pollID + "/poll/voters?option=0", token: bob.access}); r.Code != http.StatusForbidden {
		t.Fatalf("subscriber lists voters: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodGet, path: "/chats/" + cid + "/messages/" + pollID + "/poll/voters?option=0", token: owner.access}); r.Code != http.StatusOK {
		t.Fatalf("owner lists voters: %d %s", r.Code, r.Body)
	}
	if r := e.sendPoll(t, bob, cid, "b-poll", map[string]any{"question": "Mine?", "options": []string{"a", "b"}}); r.Code != http.StatusForbidden {
		t.Fatalf("subscriber posts a poll: %d %s", r.Code, r.Body)
	}
}

func TestChannelHidesSubscribersFromEachOther(t *testing.T) {
	e := newChatEnv(t)
	owner, bob, carol := e.register(t, "owner"), e.register(t, "bob"), e.register(t, "carol")
	carolID := e.uid(t, carol)
	if r := e.do(t, request{method: http.MethodPatch, path: "/me", token: carol.access, body: map[string]any{"bio": "Only for contacts"}}); r.Code != http.StatusOK {
		t.Fatalf("set bio: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPatch, path: "/me/privacy", token: carol.access, body: map[string]any{"profile_visibility": "contacts"}}); r.Code != http.StatusOK {
		t.Fatalf("privacy: %d %s", r.Code, r.Body)
	}
	cid := e.channel(t, owner, "News", bob, carol)
	post := e.send(t, owner, cid, "o-1", "Hello").json()["id"].(string)
	for _, s := range []session{bob, carol} {
		if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + cid + "/read", token: s.access, body: map[string]any{"message_id": post}}); r.Code != http.StatusOK {
			t.Fatalf("read: %d %s", r.Code, r.Body)
		}
	}

	if u := e.do(t, request{method: http.MethodGet, path: "/users/" + carolID, token: bob.access}).json(); u["bio"] != nil {
		t.Fatalf("a fellow subscriber counts as a contact: %v", u)
	}
	if common := items(t, e.do(t, request{method: http.MethodGet, path: "/users/" + carolID + "/common-groups", token: bob.access})); len(common) != 0 {
		t.Fatalf("a channel is listed as a common group: %v", common)
	}
	if r := e.do(t, request{method: http.MethodGet, path: "/groups/" + cid + "/participants", token: bob.access}); r.Code != http.StatusForbidden {
		t.Fatalf("subscriber lists subscribers: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodGet, path: "/groups/" + cid + "/role-log", token: bob.access}); r.Code != http.StatusForbidden {
		t.Fatalf("subscriber reads the role log: %d %s", r.Code, r.Body)
	}
	members := e.do(t, request{method: http.MethodGet, path: "/groups/" + cid + "/participants", token: owner.access})
	if members.Code != http.StatusOK || members.json()["total"] != float64(3) {
		t.Fatalf("owner lists subscribers: %d %s", members.Code, members.Body)
	}
	g := e.do(t, request{method: http.MethodGet, path: "/groups/" + cid, token: bob.access}).json()
	if g["group_mode"] != "channel" || len(g["members"].([]any)) != 0 || g["member_count"] != float64(3) || g["my_role"] != "member" {
		t.Fatalf("channel as a subscriber sees it: %v", g)
	}
	history, _ := e.history(t, owner, cid, "")
	if len(history) != 1 {
		t.Fatalf("owner history: %v", history)
	}
	if rb, ok := history[0]["read_by"].([]any); ok && len(rb) != 0 {
		t.Fatalf("read receipts in a channel: %v", rb)
	}

	gid := e.group(t, owner, "Team", bob, carol)
	gpost := e.send(t, owner, gid, "g-1", "Hello team").json()["id"].(string)
	for _, s := range []session{bob, carol} {
		e.do(t, request{method: http.MethodPost, path: "/chats/" + gid + "/read", token: s.access, body: map[string]any{"message_id": gpost}})
	}
	if u := e.do(t, request{method: http.MethodGet, path: "/users/" + carolID, token: bob.access}).json(); u["bio"] != "Only for contacts" {
		t.Fatalf("a fellow group member is a contact: %v", u)
	}

	var listed map[string]any
	for _, c := range items(t, e.do(t, request{method: http.MethodGet, path: "/chats", token: bob.access})) {
		if c["id"] == cid {
			listed = c
		}
	}
	if listed == nil || listed["group_mode"] != "channel" {
		t.Fatalf("chat list entry: %v", listed)
	}
}

func TestChannelJoinsAndLeavesAreSilent(t *testing.T) {
	e := newChatEnv(t)
	owner, bob, dave := e.register(t, "owner"), e.register(t, "bob"), e.register(t, "dave")
	cid := e.channel(t, owner, "News", bob)
	e.openInvites(t, dave)
	if r := e.do(t, request{method: http.MethodPost, path: "/groups/" + cid + "/participants", token: owner.access, body: map[string]any{"user_id": e.uid(t, dave)}}); r.Code != http.StatusOK {
		t.Fatalf("add dave: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/groups/" + cid + "/leave", token: dave.access}); r.Code != http.StatusNoContent {
		t.Fatalf("dave leaves: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodDelete, path: "/groups/" + cid + "/participants/" + e.uid(t, bob), token: owner.access}); r.Code != http.StatusNoContent {
		t.Fatalf("remove bob: %d %s", r.Code, r.Body)
	}
	if lines := systemEvents(t, e, owner, cid); len(lines) != 0 {
		t.Fatalf("member lines in a channel: %v", lines)
	}
}

func TestChannelHasNoCalls(t *testing.T) {
	e := newCallEnv(t, true)
	owner, bob := e.register(t, "owner"), e.register(t, "bob")
	ch, err := e.store.Chats().CreateGroup(context.Background(), postgres.NewGroup{OwnerID: e.userID(t, owner), Name: "News", Mode: postgres.ModeChannel, MemberIDs: []int64{e.userID(t, bob)}})
	if err != nil {
		t.Fatal(err)
	}
	r := e.do(t, request{method: http.MethodPost, path: "/chats/" + FormatID(ch.ID) + "/call", token: owner.access, body: map[string]any{"client_request_id": uuid.NewString()}})
	if r.Code != http.StatusForbidden || r.code() != "calls_not_allowed" {
		t.Fatalf("start a call in a channel: %d %s", r.Code, r.Body)
	}
}

func TestChannelUnreadIsCountedOnRead(t *testing.T) {
	e := newChatEnv(t)
	owner, bob := e.register(t, "owner"), e.register(t, "bob")
	cid := e.channel(t, owner, "News", bob)
	entry := func() map[string]any {
		t.Helper()
		for _, c := range items(t, e.do(t, request{method: http.MethodGet, path: "/chats", token: bob.access})) {
			if c["id"] == cid {
				return c
			}
		}
		t.Fatal("channel missing from the chat list")
		return nil
	}
	first := e.send(t, owner, cid, "o-1", "one").json()["id"].(string)
	e.send(t, owner, cid, "o-2", "two")
	e.send(t, owner, cid, "o-3", "three")
	if c := entry(); c["unread_count"] != float64(3) || c["first_unread_message_id"] != first {
		t.Fatalf("after three posts: %v", c)
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + cid + "/read", token: bob.access, body: map[string]any{"message_id": first}}); r.Code != http.StatusOK || r.json()["unread_count"] != float64(2) {
		t.Fatalf("read the first post: %d %s", r.Code, r.Body)
	}
	if c := entry(); c["unread_count"] != float64(2) {
		t.Fatalf("after reading one: %v", c)
	}
	if r := e.send(t, owner, cid, "o-4", "@all wake up"); r.Code != http.StatusCreated {
		t.Fatalf("post with @all: %d %s", r.Code, r.Body)
	}
	if c := entry(); c["unread_count"] != float64(3) || c["unread_mentions_count"] != float64(0) {
		t.Fatalf("@all is plain text in a channel: %v", c)
	}
	if r := e.send(t, owner, cid, "o-5", "@bob thanks"); r.Code != http.StatusCreated {
		t.Fatalf("post with a mention: %d %s", r.Code, r.Body)
	}
	if c := entry(); c["unread_count"] != float64(4) || c["unread_mentions_count"] != float64(1) {
		t.Fatalf("a personal mention still counts: %v", c)
	}
}

func TestChannelPostStatsCountViewsAndReactionsWithoutNames(t *testing.T) {
	e := newChatEnv(t)
	owner, bob, carol := e.register(t, "owner"), e.register(t, "bob"), e.register(t, "carol")
	cid := e.channel(t, owner, "News", bob, carol)
	p1 := e.send(t, owner, cid, "o-1", "first").json()["id"].(string)
	p2 := e.send(t, owner, cid, "o-2", "second").json()["id"].(string)
	read := func(s session, id string) {
		t.Helper()
		if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + cid + "/read", token: s.access, body: map[string]any{"message_id": id}}); r.Code != http.StatusOK {
			t.Fatalf("read: %d %s", r.Code, r.Body)
		}
	}
	read(bob, p2)
	read(carol, p1)
	read(carol, p2)
	read(carol, p2)
	read(owner, p2)

	num := func(s string) int64 {
		t.Helper()
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	react := func(s session, id, emoji string, add bool) {
		t.Helper()
		if err := e.msgs.React(t.Context(), num(e.uid(t, s)), num(cid), num(id), emoji, add); err != nil {
			t.Fatalf("react %s: %v", emoji, err)
		}
	}
	react(bob, p2, "👍", true)
	react(bob, p2, "👍", true)
	react(carol, p2, "👍", true)
	react(carol, p2, "🔥", true)
	react(carol, p2, "😂", true)
	react(carol, p2, "😂", false)

	byID := func(s session) map[string]map[string]any {
		t.Helper()
		all, _ := e.history(t, s, cid, "")
		out := map[string]map[string]any{}
		for _, m := range all {
			out[m["id"].(string)] = m
		}
		return out
	}
	seen := byID(bob)
	if seen[p1]["view_count"] != float64(1) || seen[p2]["view_count"] != float64(2) {
		t.Fatalf("views: p1=%v p2=%v", seen[p1]["view_count"], seen[p2]["view_count"])
	}
	counts := seen[p2]["reaction_counts"].([]any)
	if len(counts) != 2 || counts[0].(map[string]any)["emoji"] != "👍" || counts[0].(map[string]any)["count"] != float64(2) || counts[1].(map[string]any)["count"] != float64(1) {
		t.Fatalf("reaction counts: %v", counts)
	}
	mine := seen[p2]["reactions"].([]any)
	if len(mine) != 1 || mine[0].(map[string]any)["user_id"] != e.uid(t, bob) {
		t.Fatalf("a subscriber sees others' reactions: %v", mine)
	}
	if got := byID(owner)[p2]["reactions"].([]any); len(got) != 0 {
		t.Fatalf("the owner sees who reacted: %v", got)
	}

	gid := e.group(t, owner, "Team", bob)
	gm := e.send(t, owner, gid, "g-1", "hello").json()["id"].(string)
	all, _ := e.history(t, bob, gid, "")
	for _, m := range all {
		if m["id"] == gm && (m["view_count"] != nil || m["reaction_counts"] != nil) {
			t.Fatalf("group message carries channel stats: %v", m)
		}
	}
}

func TestChannelCategoryTagsAndSearch(t *testing.T) {
	e := newChatEnv(t)
	owner, bob := e.register(t, "owner"), e.register(t, "bob")
	cid := e.channel(t, owner, "Rust weekly", bob)
	patch := func(s session, id string, body map[string]any) reply {
		t.Helper()
		return e.do(t, request{method: http.MethodPatch, path: "/groups/" + id, token: s.access, body: body})
	}
	if r := patch(owner, cid, map[string]any{"category": "tech", "tags": []string{"rust"}}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("tags on a private channel: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPut, path: "/groups/" + cid + "/public-name", token: owner.access, body: map[string]any{"public_name": "rust_weekly"}}); r.Code != http.StatusOK {
		t.Fatalf("public name: %d %s", r.Code, r.Body)
	}
	r := patch(owner, cid, map[string]any{"category": "tech", "tags": []string{"#Rust", "Systems Programming", "rust"}})
	if r.Code != http.StatusOK || r.json()["category"] != "tech" {
		t.Fatalf("set topics: %d %s", r.Code, r.Body)
	}
	if tags := r.json()["tags"].([]any); len(tags) != 2 || tags[0] != "rust" || tags[1] != "systemsprogramming" {
		t.Fatalf("cleaned tags: %v", tags)
	}
	if r := patch(bob, cid, map[string]any{"tags": []string{"spam"}}); r.Code != http.StatusForbidden {
		t.Fatalf("a subscriber sets tags: %d %s", r.Code, r.Body)
	}
	if r := patch(owner, cid, map[string]any{"category": "cooking"}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown category: %d %s", r.Code, r.Body)
	}
	if r := patch(owner, cid, map[string]any{"tags": []string{"a", "b", "c", "d", "e", "f"}}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("six tags: %d %s", r.Code, r.Body)
	}
	if _, err := e.store.ChannelTopics().Block(t.Context(), "badword", nil); err != nil {
		t.Fatal(err)
	}
	if r := patch(owner, cid, map[string]any{"tags": []string{"rust", "BadWord"}}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a blocked tag: %d %s", r.Code, r.Body)
	}

	other := e.channel(t, owner, "Daily cooking", bob)
	e.do(t, request{method: http.MethodPut, path: "/groups/" + other + "/public-name", token: owner.access, body: map[string]any{"public_name": "daily_cooking"}})
	patch(owner, other, map[string]any{"category": "food", "tags": []string{"recipes"}})

	search := func(query string) []map[string]any {
		t.Helper()
		r := e.do(t, request{method: http.MethodGet, path: "/public-groups?" + query, token: bob.access})
		if r.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", query, r.Code, r.Body)
		}
		return items(t, r)
	}
	if got := search("category=tech"); len(got) != 1 || got[0]["group"].(map[string]any)["category"] != "tech" {
		t.Fatalf("by category: %v", got)
	}
	if got := search("tag=%23Rust"); len(got) != 1 {
		t.Fatalf("by tag: %v", got)
	}
	if got := search("q=recip"); len(got) != 1 || got[0]["group"].(map[string]any)["public_name"] != "daily_cooking" {
		t.Fatalf("q matches a tag: %v", got)
	}
	if got := search("mode=channel&category=food"); len(got) != 1 {
		t.Fatalf("discover by category: %v", got)
	}
	if r := e.do(t, request{method: http.MethodGet, path: "/public-groups?category=cooking", token: bob.access}); r.Code != http.StatusUnprocessableEntity && r.Code != http.StatusBadRequest {
		t.Fatalf("unknown category filter: %d %s", r.Code, r.Body)
	}

	if r := patch(owner, cid, map[string]any{"category": nil, "tags": []string{}}); r.Code != http.StatusOK || r.json()["category"] != nil || len(r.json()["tags"].([]any)) != 0 {
		t.Fatalf("clear topics: %d %s", r.Code, r.Body)
	}
}

func TestChannelSensitiveAndRecommendable(t *testing.T) {
	e := newChatEnv(t)
	owner, admin, bob := e.register(t, "owner"), e.register(t, "alice"), e.register(t, "bob")
	cid := e.channel(t, owner, "Late night", admin, bob)
	if g := e.do(t, request{method: http.MethodGet, path: "/groups/" + cid, token: bob.access}).json(); g["sensitive"] != false || g["recommendable"] != true {
		t.Fatalf("defaults: %v", g)
	}
	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + cid + "/participants/" + e.uid(t, admin), token: owner.access, body: map[string]any{"role": "admin"}}); r.Code != http.StatusOK {
		t.Fatalf("make admin: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + cid, token: admin.access, body: map[string]any{"sensitive": true}}); r.Code != http.StatusForbidden {
		t.Fatalf("an admin marks the channel sensitive: %d %s", r.Code, r.Body)
	}
	r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + cid, token: owner.access, body: map[string]any{"sensitive": true, "recommendable": false}})
	if r.Code != http.StatusOK || r.json()["sensitive"] != true || r.json()["recommendable"] != false {
		t.Fatalf("owner sets both: %d %s", r.Code, r.Body)
	}
	e.do(t, request{method: http.MethodPut, path: "/groups/" + cid + "/public-name", token: owner.access, body: map[string]any{"public_name": "late_night"}})
	if card := e.do(t, request{method: http.MethodGet, path: "/public-groups/late_night", token: bob.access}).json()["group"].(map[string]any); card["sensitive"] != true {
		t.Fatalf("public card: %v", card)
	}
	gid := e.group(t, owner, "Team", bob)
	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + gid, token: owner.access, body: map[string]any{"sensitive": true}}); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("sensitive on a group: %d %s", r.Code, r.Body)
	}
}

func TestChannelPostsShowTheChannelUnlessSigned(t *testing.T) {
	e := newChatEnv(t)
	owner, bob := e.register(t, "owner"), e.register(t, "bob")
	cid := e.channel(t, owner, "News", bob)
	post := e.send(t, owner, cid, "o-1", "Hello").json()["id"].(string)
	find := func(s session) map[string]any {
		t.Helper()
		all, _ := e.history(t, s, cid, "")
		for _, m := range all {
			if m["id"] == post {
				return m
			}
		}
		t.Fatal("post missing")
		return nil
	}
	if m := find(bob); m["sender"] != nil || m["signature"] != nil {
		t.Fatalf("an unsigned post names its author: %v %v", m["sender"], m["signature"])
	}
	if m := find(owner); m["sender"] == nil {
		t.Fatal("the author lost their own post")
	}
	for _, c := range items(t, e.do(t, request{method: http.MethodGet, path: "/chats", token: bob.access})) {
		if c["id"] == cid && c["last_message"].(map[string]any)["sender"] != nil {
			t.Fatalf("chat list names the author: %v", c["last_message"])
		}
	}
	direct := e.create(t, bob, e.uid(t, owner), "").json()["id"].(string)
	fw := e.do(t, request{method: http.MethodPost, path: "/messages/" + post + "/forward", token: bob.access, body: map[string]any{"chat_ids": []string{direct}}})
	if fw.Code != http.StatusCreated {
		t.Fatalf("forward: %d %s", fw.Code, fw.Body)
	}
	all, _ := e.history(t, bob, direct, "")
	from := all[len(all)-1]["forwarded_from"].(map[string]any)
	if from["sender_name"] != "News" || from["sender_id"] != nil {
		t.Fatalf("forwarded from: %v", from)
	}

	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + cid, token: bob.access, body: map[string]any{"sign_posts": true}}); r.Code != http.StatusForbidden {
		t.Fatalf("a subscriber turns on signing: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + cid, token: owner.access, body: map[string]any{"sign_posts": true}}); r.Code != http.StatusOK || r.json()["sign_posts"] != true {
		t.Fatalf("turn on signing: %d %s", r.Code, r.Body)
	}
	if m := find(bob); m["signature"] != "Display owner" || m["sender"] == nil {
		t.Fatalf("a signed post: %v %v", m["signature"], m["sender"])
	}
}

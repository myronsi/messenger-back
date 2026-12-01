package httpapi

import (
	"context"
	"net/http"
	"testing"
)

func (e *chatEnv) comment(t *testing.T, s session, chatID, root, temp, text string, replyTo string) reply {
	t.Helper()
	body := map[string]any{"client_temp_id": temp, "type": "text", "content": text, "thread_root_id": root}
	if replyTo != "" {
		body["reply_to"] = replyTo
	}
	return e.do(t, request{method: http.MethodPost, path: "/chats/" + chatID + "/messages", token: s.access, body: body})
}

func (e *chatEnv) comments(t *testing.T, s session, chatID, head, query string) []map[string]any {
	t.Helper()
	r := e.do(t, request{method: http.MethodGet, path: "/chats/" + chatID + "/messages/" + head + "/comments" + query, token: s.access})
	if r.Code != http.StatusOK {
		t.Fatalf("comments of %s: %d %s", head, r.Code, r.Body)
	}
	return items(t, r)
}

func TestChannelCommentsTwoLevelsDeep(t *testing.T) {
	e := newChatEnv(t)
	owner, bob, carol := e.register(t, "owner"), e.register(t, "bob"), e.register(t, "carol")
	cid := e.channel(t, owner, "News", bob, carol)
	post := e.send(t, owner, cid, "o-1", "Big news").json()["id"].(string)

	top := e.comment(t, bob, cid, post, "b-1", "Great!", "")
	if top.Code != http.StatusCreated || top.json()["thread_root_id"] != post || top.json()["parent_id"] != nil {
		t.Fatalf("top-level comment: %d %s", top.Code, top.Body)
	}
	topID := top.json()["id"].(string)
	reply := e.comment(t, carol, cid, post, "c-1", "Agreed", topID)
	if reply.Code != http.StatusCreated || reply.json()["parent_id"] != topID {
		t.Fatalf("reply: %d %s", reply.Code, reply.Body)
	}
	replyID := reply.json()["id"].(string)
	deeper := e.comment(t, bob, cid, post, "b-2", "Thanks", replyID)
	if deeper.Code != http.StatusCreated || deeper.json()["parent_id"] != topID || deeper.json()["reply_to"] != replyID {
		t.Fatalf("reply to a reply stays on the second level: %d %s", deeper.Code, deeper.Body)
	}

	timeline, _ := e.history(t, bob, cid, "")
	if len(timeline) != 1 || timeline[0]["id"] != post {
		t.Fatalf("comments leaked into the timeline: %v", timeline)
	}
	if timeline[0]["comment_count"] != float64(3) || timeline[0]["comments_enabled"] != true {
		t.Fatalf("post comment info: %v", timeline[0])
	}
	first := e.comments(t, carol, cid, post, "?after=1")
	if len(first) != 1 || first[0]["id"] != topID || first[0]["comment_count"] != float64(2) {
		t.Fatalf("top-level comments: %v", first)
	}
	if first[0]["sender"].(map[string]any)["username"] != "bob" {
		t.Fatalf("a commenter is shown by name: %v", first[0]["sender"])
	}
	replies := e.comments(t, owner, cid, topID, "")
	if len(replies) != 2 || replies[0]["id"] != replyID {
		t.Fatalf("replies: %v", replies)
	}
	if r := e.do(t, request{method: http.MethodGet, path: "/chats/" + cid + "/messages/" + replyID + "/comments", token: bob.access}); r.Code != http.StatusUnprocessableEntity && r.Code != http.StatusBadRequest {
		t.Fatalf("replies of a reply: %d %s", r.Code, r.Body)
	}
	for _, c := range e.do(t, request{method: http.MethodGet, path: "/chats", token: carol.access}).json()["items"].([]any) {
		if ch := c.(map[string]any); ch["id"] == cid && ch["unread_count"] != float64(1) {
			t.Fatalf("comments count as unread: %v", ch)
		}
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + cid + "/read", token: carol.access, body: map[string]any{"message_id": topID}}); r.Code != http.StatusUnprocessableEntity && r.Code != http.StatusBadRequest {
		t.Fatalf("read marker on a comment: %d %s", r.Code, r.Body)
	}

	if r := e.do(t, request{method: http.MethodPatch, path: "/messages/" + topID, token: bob.access, body: map[string]any{"content": "Great news!"}}); r.Code != http.StatusOK {
		t.Fatalf("author edits own comment: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPatch, path: "/messages/" + topID, token: carol.access, body: map[string]any{"content": "mine now"}}); r.Code != http.StatusForbidden {
		t.Fatalf("someone else edits a comment: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodDelete, path: "/messages/" + topID + "?scope=everyone", token: carol.access}); r.Code != http.StatusForbidden {
		t.Fatalf("a subscriber deletes someone else's comment: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodDelete, path: "/messages/" + replyID + "?scope=everyone", token: owner.access}); r.Code != http.StatusNoContent {
		t.Fatalf("owner deletes a comment: %d %s", r.Code, r.Body)
	}
	timeline, _ = e.history(t, bob, cid, "")
	if timeline[0]["comment_count"] != float64(2) {
		t.Fatalf("count after a delete: %v", timeline[0]["comment_count"])
	}
	if got := e.comments(t, bob, cid, post, ""); got[0]["comment_count"] != float64(1) {
		t.Fatalf("reply count after a delete: %v", got[0]["comment_count"])
	}
	if r := e.do(t, request{method: http.MethodPut, path: "/chats/" + cid + "/messages/" + topID + "/pin", token: owner.access, body: map[string]any{"scope": "everyone"}}); r.Code != http.StatusUnprocessableEntity && r.Code != http.StatusBadRequest {
		t.Fatalf("pin a comment: %d %s", r.Code, r.Body)
	}

	gid := e.group(t, owner, "Team", bob)
	gpost := e.send(t, owner, gid, "g-1", "hello").json()["id"].(string)
	if r := e.comment(t, bob, gid, gpost, "g-c", "nope", ""); r.Code != http.StatusUnprocessableEntity && r.Code != http.StatusBadRequest {
		t.Fatalf("comment in a group: %d %s", r.Code, r.Body)
	}
}

func TestChannelCommentControls(t *testing.T) {
	e := newChatEnv(t)
	owner, bob, carol := e.register(t, "owner"), e.register(t, "bob"), e.register(t, "carol")
	cid := e.channel(t, owner, "News", bob, carol)
	post := e.send(t, owner, cid, "o-1", "Post").json()["id"].(string)

	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + cid, token: owner.access, body: map[string]any{"comment_slow_mode": 30}}); r.Code != http.StatusOK || r.json()["comment_slow_mode"] != float64(30) || r.json()["comments_enabled"] != true {
		t.Fatalf("slow mode: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + cid, token: owner.access, body: map[string]any{"comment_slow_mode": 7}}); r.Code != http.StatusUnprocessableEntity && r.Code != http.StatusBadRequest {
		t.Fatalf("unknown slow mode: %d %s", r.Code, r.Body)
	}
	if r := e.comment(t, bob, cid, post, "b-1", "one", ""); r.Code != http.StatusCreated {
		t.Fatalf("first comment: %d %s", r.Code, r.Body)
	}
	if r := e.comment(t, bob, cid, post, "b-2", "two", ""); r.Code != http.StatusTooManyRequests {
		t.Fatalf("slow mode lets a second comment through: %d %s", r.Code, r.Body)
	}
	for i, temp := range []string{"o-c1", "o-c2"} {
		if r := e.comment(t, owner, cid, post, temp, "owner", ""); r.Code != http.StatusCreated {
			t.Fatalf("owner comment %d under slow mode: %d %s", i, r.Code, r.Body)
		}
	}

	carolID := e.uid(t, carol)
	if r := e.do(t, request{method: http.MethodPut, path: "/groups/" + cid + "/comment-bans/" + carolID, token: bob.access}); r.Code != http.StatusForbidden {
		t.Fatalf("a subscriber bans: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPut, path: "/groups/" + cid + "/comment-bans/" + carolID, token: owner.access}); r.Code != http.StatusNoContent {
		t.Fatalf("ban: %d %s", r.Code, r.Body)
	}
	if r := e.comment(t, carol, cid, post, "c-1", "hi", ""); r.Code != http.StatusForbidden {
		t.Fatalf("a banned subscriber comments: %d %s", r.Code, r.Body)
	}
	if bans := items(t, e.do(t, request{method: http.MethodGet, path: "/groups/" + cid + "/comment-bans", token: owner.access})); len(bans) != 1 || bans[0]["user"].(map[string]any)["id"] != carolID {
		t.Fatalf("bans: %v", bans)
	}
	if r := e.do(t, request{method: http.MethodDelete, path: "/groups/" + cid + "/comment-bans/" + carolID, token: owner.access}); r.Code != http.StatusNoContent {
		t.Fatalf("unban: %d %s", r.Code, r.Body)
	}
	if r := e.comment(t, carol, cid, post, "c-2", "back", ""); r.Code != http.StatusCreated {
		t.Fatalf("comment after unban: %d %s", r.Code, r.Body)
	}

	if r := e.do(t, request{method: http.MethodPut, path: "/chats/" + cid + "/messages/" + post + "/comments-enabled", token: bob.access, body: map[string]any{"enabled": false}}); r.Code != http.StatusForbidden {
		t.Fatalf("a subscriber turns comments off: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPut, path: "/chats/" + cid + "/messages/" + post + "/comments-enabled", token: owner.access, body: map[string]any{"enabled": false}}); r.Code != http.StatusNoContent {
		t.Fatalf("turn comments off on a post: %d %s", r.Code, r.Body)
	}
	if r := e.comment(t, carol, cid, post, "c-3", "again", ""); r.Code != http.StatusForbidden {
		t.Fatalf("comment on a post without comments: %d %s", r.Code, r.Body)
	}
	if timeline, _ := e.history(t, carol, cid, ""); timeline[0]["comments_enabled"] != false {
		t.Fatalf("post shows comments enabled: %v", timeline[0])
	}
	other := e.send(t, owner, cid, "o-2", "Second").json()["id"].(string)
	if r := e.do(t, request{method: http.MethodPatch, path: "/groups/" + cid, token: owner.access, body: map[string]any{"comments_enabled": false}}); r.Code != http.StatusOK || r.json()["comments_enabled"] != false {
		t.Fatalf("turn comments off for the channel: %d %s", r.Code, r.Body)
	}
	if r := e.comment(t, carol, cid, other, "c-4", "x", ""); r.Code != http.StatusForbidden {
		t.Fatalf("comment while the channel has comments off: %d %s", r.Code, r.Body)
	}

	if r := e.do(t, request{method: http.MethodPut, path: "/groups/" + cid + "/comment-notifications", token: owner.access, body: map[string]any{"enabled": true}}); r.Code != http.StatusNoContent {
		t.Fatalf("opt in to comment pushes: %d %s", r.Code, r.Body)
	}
	if g := e.do(t, request{method: http.MethodGet, path: "/groups/" + cid, token: owner.access}).json(); g["notify_comments"] != true {
		t.Fatalf("notify_comments: %v", g)
	}
	if g := e.do(t, request{method: http.MethodGet, path: "/groups/" + cid, token: bob.access}).json(); g["notify_comments"] != false {
		t.Fatalf("notify_comments of someone else: %v", g)
	}
}

func TestChannelSearchCoversComments(t *testing.T) {
	e := newChatEnvWith(t, true)
	owner, bob := e.register(t, "owner"), e.register(t, "bob")
	cid := e.channel(t, owner, "News", bob)
	post := e.send(t, owner, cid, "o-1", "Rocket launch today").json()["id"].(string)
	if r := e.comment(t, bob, cid, post, "b-1", "Which rocket exactly", ""); r.Code != http.StatusCreated {
		t.Fatalf("comment: %d %s", r.Code, r.Body)
	}
	gid := e.group(t, owner, "Team", bob)
	e.send(t, owner, gid, "g-1", "rocket emoji")
	if err := e.index.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	get := func(path string) []map[string]any {
		t.Helper()
		r := e.do(t, request{method: http.MethodGet, path: path, token: bob.access})
		if r.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, r.Code, r.Body)
		}
		return items(t, r)
	}
	if got := get("/chats/" + cid + "/messages/search?q=rocket"); len(got) != 2 {
		t.Fatalf("channel search over posts and comments: %v", got)
	}
	if got := get("/chats/" + cid + "/messages/search?q=rocket&in=comments"); len(got) != 1 {
		t.Fatalf("comments only: %v", got)
	}
	if got := get("/chats/" + cid + "/messages/search?q=rocket&in=posts"); len(got) != 1 {
		t.Fatalf("posts only: %v", got)
	}
	if got := get("/search/messages?q=rocket"); len(got) != 2 {
		t.Fatalf("global search leaves comments out: %v", got)
	}
	if got := get("/search/messages?q=rocket&include_comments=true"); len(got) != 3 {
		t.Fatalf("global search with comments: %v", got)
	}
	if got := get("/search/messages?q=rocket&chat_kind=channel"); len(got) != 1 {
		t.Fatalf("channels filter: %v", got)
	}

	name := "rocket_news"
	if r := e.do(t, request{method: http.MethodPut, path: "/groups/" + cid + "/public-name", token: owner.access, body: map[string]any{"public_name": name}}); r.Code != http.StatusOK {
		t.Fatalf("public name: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPut, path: "/groups/" + gid + "/public-name", token: owner.access, body: map[string]any{"public_name": "rocket_team"}}); r.Code != http.StatusOK {
		t.Fatalf("group public name: %d %s", r.Code, r.Body)
	}
	found := get("/public-groups?mode=channel")
	if len(found) != 1 || found[0]["group"].(map[string]any)["group_mode"] != "channel" {
		t.Fatalf("discover: %v", found)
	}
}

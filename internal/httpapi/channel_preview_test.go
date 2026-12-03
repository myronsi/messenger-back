package httpapi

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestPublicChannelPreview(t *testing.T) {
	e := newChatEnv(t)
	owner, bob, carol := e.register(t, "owner"), e.register(t, "bob"), e.register(t, "carol")
	cid := e.channel(t, owner, "News", bob)
	preview := func(s session, query string) reply {
		return e.do(t, request{method: http.MethodGet, path: "/public-groups/daily_news/posts" + query, token: s.access})
	}
	if r := preview(carol, ""); r.Code != http.StatusNotFound {
		t.Fatalf("a channel without a public name: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodPut, path: "/groups/" + cid + "/public-name", token: owner.access, body: map[string]any{"public_name": "daily_news"}}); r.Code != http.StatusOK {
		t.Fatalf("public name: %d %s", r.Code, r.Body)
	}
	file := e.uploadAs(t, owner, "message", "image")
	sent := e.do(t, request{method: http.MethodPost, path: "/chats/" + cid + "/messages", token: owner.access,
		body: map[string]any{"client_temp_id": "o-1", "type": "file", "attachment_id": file, "content": "Photo"}})
	if sent.Code != http.StatusCreated {
		t.Fatalf("post with a photo: %d %s", sent.Code, sent.Body)
	}
	post := sent.json()["id"].(string)
	latest := e.send(t, owner, cid, "o-2", "Second").json()["id"].(string)
	comment := e.comment(t, bob, cid, post, "b-1", "Nice", "")
	if comment.Code != http.StatusCreated {
		t.Fatalf("comment: %d %s", comment.Code, comment.Body)
	}
	commentID := comment.json()["id"].(string)

	r := preview(carol, "")
	if r.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", r.Code, r.Body)
	}
	page := r.json()
	got := items(t, r)
	if len(got) < 2 || got[len(got)-1]["id"] != latest || page["next_cursor"] != nil || page["prev_cursor"] != nil {
		t.Fatalf("preview page: %v", page)
	}
	for _, m := range got {
		if m["id"] == commentID {
			t.Fatal("a comment is in the preview")
		}
		if m["id"] == post && (m["sender"] != nil || m["comment_count"] != float64(1)) {
			t.Fatalf("post as a reader sees it: %v", m)
		}
	}
	if one := items(t, preview(carol, "?limit=1")); len(one) != 1 || one[0]["id"] != latest {
		t.Fatalf("limit 1: %v", one)
	}

	report := func(s session, id string) reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + cid + "/messages/" + id + "/report", token: s.access, body: map[string]any{"reason": "spam"}})
	}
	if r := report(carol, post); r.Code != http.StatusNoContent {
		t.Fatalf("a reader reports a post: %d %s", r.Code, r.Body)
	}
	if r := report(carol, commentID); r.Code != http.StatusNotFound {
		t.Fatalf("a reader reports a comment: %d %s", r.Code, r.Body)
	}

	cidN, carolID, bobID := idOf(t, cid), idOf(t, e.uid(t, carol)), idOf(t, e.uid(t, bob))
	if ok, err := e.msgs.VisibleAttachment(t.Context(), carolID, cidN, idOf(t, post), uuid.MustParse(file)); err != nil || !ok {
		t.Fatalf("a reader opens the photo: %v %v", ok, err)
	}
	links, err := e.store.Attachments().LinksForViewer(t.Context(), uuid.MustParse(file), carolID)
	if err != nil || len(links) != 1 {
		t.Fatalf("links for a reader: %v %v", links, err)
	}

	if r := e.do(t, request{method: http.MethodDelete, path: "/groups/" + cid + "/participants/" + e.uid(t, bob), token: owner.access}); r.Code != http.StatusNoContent {
		t.Fatalf("remove bob: %d %s", r.Code, r.Body)
	}
	if r := preview(bob, ""); r.Code != http.StatusNotFound {
		t.Fatalf("a banned user reads the channel: %d %s", r.Code, r.Body)
	}
	if ok, err := e.msgs.VisibleAttachment(t.Context(), bobID, cidN, idOf(t, post), uuid.MustParse(file)); err != nil || ok {
		t.Fatalf("a banned user opens the photo: %v %v", ok, err)
	}
	if r := report(bob, post); r.Code != http.StatusNotFound {
		t.Fatalf("a banned user reports: %d %s", r.Code, r.Body)
	}

	gid := e.do(t, request{method: http.MethodPost, path: "/groups", token: owner.access, body: map[string]any{"name": "Team"}}).json()["id"].(string)
	if r := e.do(t, request{method: http.MethodPut, path: "/groups/" + gid + "/public-name", token: owner.access, body: map[string]any{"public_name": "open_team"}}); r.Code != http.StatusOK {
		t.Fatalf("group public name: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodGet, path: "/public-groups/open_team/posts", token: carol.access}); r.Code != http.StatusNotFound {
		t.Fatalf("a public group that is not a channel: %d %s", r.Code, r.Body)
	}
}

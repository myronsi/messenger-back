package httpapi

import (
	"errors"
	"net/http"
	"testing"

	"github.com/myronsi/messenger-back/internal/chats"
	"github.com/myronsi/messenger-back/internal/moderation"
)

func TestChannelStaffActions(t *testing.T) {
	e := newChatEnv(t)
	owner, bob, carol := e.register(t, "owner"), e.register(t, "bob"), e.register(t, "carol")
	cid := e.channel(t, owner, "News", bob)
	chatID := idOf(t, cid)
	patch := func(body map[string]any) reply {
		return e.do(t, request{method: http.MethodPatch, path: "/groups/" + cid, token: owner.access, body: body})
	}
	setName := func(name string) reply {
		return e.do(t, request{method: http.MethodPut, path: "/groups/" + cid + "/public-name", token: owner.access, body: map[string]any{"public_name": name}})
	}
	group := func() map[string]any {
		t.Helper()
		r := e.do(t, request{method: http.MethodGet, path: "/groups/" + cid, token: owner.access})
		if r.Code != http.StatusOK {
			t.Fatalf("group: %d %s", r.Code, r.Body)
		}
		return r.json()
	}
	staff := func(action string, extra func(*chats.StaffRequest)) chats.StaffResult {
		t.Helper()
		req := chats.StaffRequest{Action: action, ReasonCode: "spam", ReasonText: "case"}
		if extra != nil {
			extra(&req)
		}
		res, err := e.chats.StaffChannel(t.Context(), chatID, req)
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return res
	}
	if r := setName("daily_news"); r.Code != http.StatusOK {
		t.Fatalf("public name: %d %s", r.Code, r.Body)
	}
	if r := patch(map[string]any{"category": "tech", "tags": []string{"go", "rust"}}); r.Code != http.StatusOK {
		t.Fatalf("topics: %d %s", r.Code, r.Body)
	}
	post := e.send(t, owner, cid, "o-1", "Hello").json()["id"].(string)

	staff(chats.StaffRemoveTopics, func(r *chats.StaffRequest) { r.Category, r.Tags = true, []string{"Go"} })
	if g := group(); g["category"] != nil || len(g["tags"].([]any)) != 1 || g["tags"].([]any)[0] != "rust" {
		t.Fatalf("after removing topics: %v %v", g["category"], g["tags"])
	}

	staff(chats.StaffMarkSensitive, nil)
	if r := patch(map[string]any{"sensitive": false}); r.Code != http.StatusOK || r.json()["sensitive"] != false || r.json()["sensitive_by_staff"] != true {
		t.Fatalf("owner turns off 18+: %d %s", r.Code, r.Body)
	}
	if r := e.do(t, request{method: http.MethodGet, path: "/public-groups/daily_news", token: carol.access}); r.Code != http.StatusOK || r.json()["group"].(map[string]any)["sensitive"] != true {
		t.Fatalf("public card of a staff-marked channel: %d %s", r.Code, r.Body)
	}

	if res := staff(chats.StaffSuspend, nil); !res.Changed {
		t.Fatal("suspend changed nothing")
	}
	if res := staff(chats.StaffSuspend, nil); res.Changed {
		t.Fatal("a second suspend changed the channel")
	}
	if g := group(); g["suspended"] != true {
		t.Fatalf("suspended flag: %v", g["suspended"])
	}
	if r := e.send(t, owner, cid, "o-2", "During"); r.Code != http.StatusForbidden {
		t.Fatalf("post in a suspended channel: %d %s", r.Code, r.Body)
	}
	if r := e.comment(t, bob, cid, post, "b-1", "Hi", ""); r.Code != http.StatusForbidden {
		t.Fatalf("comment in a suspended channel: %d %s", r.Code, r.Body)
	}
	if all, _ := e.history(t, bob, cid, ""); len(all) == 0 {
		t.Fatal("a member lost the history of a suspended channel")
	}
	for _, path := range []string{"/public-groups/daily_news", "/public-groups/daily_news/posts"} {
		if r := e.do(t, request{method: http.MethodGet, path: path, token: carol.access}); r.Code != http.StatusNotFound {
			t.Fatalf("%s of a suspended channel: %d %s", path, r.Code, r.Body)
		}
	}
	if r := e.do(t, request{method: http.MethodPost, path: "/public-groups/daily_news/join", token: carol.access}); r.Code != http.StatusNotFound {
		t.Fatalf("join a suspended channel: %d %s", r.Code, r.Body)
	}
	if got := items(t, e.do(t, request{method: http.MethodGet, path: "/public-groups?q=daily", token: carol.access})); len(got) != 0 {
		t.Fatalf("search finds a suspended channel: %v", got)
	}
	staff(chats.StaffUnsuspend, nil)
	if r := e.send(t, owner, cid, "o-3", "Back"); r.Code != http.StatusCreated {
		t.Fatalf("post after unsuspend: %d %s", r.Code, r.Body)
	}

	staff(chats.StaffRemovePublicName, nil)
	if g := group(); g["public_name"] != nil || g["public_name_locked"] != true {
		t.Fatalf("after removing the public name: %v %v", g["public_name"], g["public_name_locked"])
	}
	if r := setName("daily_news_2"); r.Code != http.StatusForbidden {
		t.Fatalf("owner sets a name after removal: %d %s", r.Code, r.Body)
	}
	staff(chats.StaffUnlockPublicName, nil)
	if r := setName("daily_news"); r.Code != http.StatusOK {
		t.Fatalf("owner sets a name after unlock: %d %s", r.Code, r.Body)
	}

	_, list, err := e.chats.StaffActions(t.Context(), chatID)
	if err != nil || len(list) != 7 || list[0].Action != chats.StaffUnlockPublicName || list[len(list)-1].Detail != "category #go" {
		t.Fatalf("staff actions: %v %v", list, err)
	}
	var field *moderation.FieldError
	if _, err := e.chats.StaffChannel(t.Context(), chatID, chats.StaffRequest{Action: "delete", ReasonCode: "spam"}); !errors.As(err, &field) || field.Field != "action" {
		t.Fatalf("unknown action: %v", err)
	}
	if _, err := e.chats.StaffChannel(t.Context(), chatID, chats.StaffRequest{Action: chats.StaffSuspend, ReasonCode: "boring"}); !errors.As(err, &field) || field.Field != "reason_code" {
		t.Fatalf("unknown reason: %v", err)
	}
	gid := e.do(t, request{method: http.MethodPost, path: "/groups", token: owner.access, body: map[string]any{"name": "Team"}}).json()["id"].(string)
	if _, err := e.chats.StaffChannel(t.Context(), idOf(t, gid), chats.StaffRequest{Action: chats.StaffSuspend, ReasonCode: "spam"}); !errors.Is(err, chats.ErrNotFound) {
		t.Fatalf("suspend a group that is not a channel: %v", err)
	}
}

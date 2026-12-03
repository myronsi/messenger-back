package internalapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/myronsi/messenger-back/internal/chats"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

type fakeChannelStaff struct{ got chats.StaffRequest }

func (f *fakeChannelStaff) StaffChannel(_ context.Context, chatID int64, r chats.StaffRequest) (chats.StaffResult, error) {
	if chatID != 7 {
		return chats.StaffResult{}, chats.ErrNotFound
	}
	if r.Action == "nope" {
		return chats.StaffResult{}, &moderation.FieldError{Field: "action", Message: "unknown action"}
	}
	f.got = r
	return chats.StaffResult{Chat: postgres.Chat{ID: 7, PublicNameLocked: true}, Changed: true}, nil
}

func (f *fakeChannelStaff) StaffActions(_ context.Context, chatID int64) (postgres.Chat, []postgres.ChannelStaffAction, error) {
	if chatID != 7 {
		return postgres.Chat{}, nil, chats.ErrNotFound
	}
	return postgres.Chat{ID: 7}, []postgres.ChannelStaffAction{{ID: 3, Action: chats.StaffSuspend, ReasonCode: "spam"}}, nil
}

func TestChannelStaffRoutes(t *testing.T) {
	staff := &fakeChannelStaff{}
	h := Handler(Options{Token: token, Channels: staff})
	auth := "Bearer " + token
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, BasePath+path, strings.NewReader(body))
		req.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := post("/channels/7/actions", `{"action":"remove_topics","reason_code":"spam","staff_ref":"case-9","category":true,"tags":["bad"]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"public_name_locked":true`) || !strings.Contains(rec.Body.String(), `"changed":true`) {
		t.Fatalf("action: %d %s", rec.Code, rec.Body)
	}
	if !staff.got.Category || len(staff.got.Tags) != 1 || staff.got.StaffRef == nil || *staff.got.StaffRef != "case-9" {
		t.Fatalf("request passed on: %+v", staff.got)
	}
	if rec := post("/channels/7/actions", `{"action":"nope","reason_code":"spam"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"field":"action"`) {
		t.Fatalf("bad action: %d %s", rec.Code, rec.Body)
	}
	if rec := post("/channels/8/actions", `{"action":"suspend","reason_code":"spam"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown channel: %d %s", rec.Code, rec.Body)
	}
	if rec := post("/channels/7/actions", `{"action":"suspend","extra":1}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, h, http.MethodGet, BasePath+"/channels/7", auth); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"action":"suspend"`) {
		t.Fatalf("view: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, h, http.MethodGet, BasePath+"/channels/7", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("without the token: %d", rec.Code)
	}
}

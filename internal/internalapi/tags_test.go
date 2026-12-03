package internalapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

type fakeBlocklist struct{ tags map[string]bool }

func (f *fakeBlocklist) Blocklist(context.Context) ([]postgres.BlockedTag, error) {
	out := []postgres.BlockedTag{}
	for t := range f.tags {
		out = append(out, postgres.BlockedTag{Tag: t})
	}
	return out, nil
}

func (f *fakeBlocklist) Block(_ context.Context, tag string, _ *string) (int64, error) {
	f.tags[tag] = true
	return 2, nil
}

func (f *fakeBlocklist) Unblock(_ context.Context, tag string) (bool, error) {
	had := f.tags[tag]
	delete(f.tags, tag)
	return had, nil
}

func TestTagBlocklistRoutes(t *testing.T) {
	list := &fakeBlocklist{tags: map[string]bool{}}
	h := Handler(Options{Token: token, Tags: list})
	auth := "Bearer " + token
	req := httptest.NewRequest(http.MethodPut, BasePath+"/channel-tag-blocklist/Bad%20Word", strings.NewReader(`{"staff_ref":"case-7"}`))
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !list.tags["badword"] || !strings.Contains(rec.Body.String(), `"removed_from_channels":2`) {
		t.Fatalf("block: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, h, http.MethodGet, BasePath+"/channel-tag-blocklist", auth); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "badword") {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, h, http.MethodDelete, BasePath+"/channel-tag-blocklist/badword", auth); rec.Code != http.StatusOK || list.tags["badword"] {
		t.Fatalf("unblock: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, h, http.MethodPut, BasePath+"/channel-tag-blocklist/%21%21", auth); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty tag: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, h, http.MethodGet, BasePath+"/channel-tag-blocklist", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("without the token: %d", rec.Code)
	}
}

package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/myronsi/messenger-back/internal/contentreports"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func TestReportEncryptedRequestOverHTTP(t *testing.T) {
	e := newChatEnv(t)
	alice, bob, carol := e.register(t, "alice_rr"), e.register(t, "bob_rr"), e.register(t, "carol_rr")
	e.finishE2EESetup(t, alice, true)
	e.finishE2EESetup(t, bob, true)
	if r := e.do(t, request{method: http.MethodPatch, path: "/me/privacy", token: bob.access, body: map[string]any{"direct_messages": "wait_approval"}}); r.Code != http.StatusOK {
		t.Fatalf("privacy: %d %s", r.Code, r.Body)
	}
	key := []byte(strings.Repeat("r", 32))
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("send me money"))
	asked := e.do(t, request{method: http.MethodPost, path: "/chats", token: alice.access, body: map[string]any{
		"user_id": e.uid(t, bob), "initial_encrypted": map[string]any{
			"encrypted": e.envelope(t, alice, "c2VhbGVk"), "franking_commitment": base64.RawStdEncoding.EncodeToString(mac.Sum(nil)),
		},
	}})
	if asked.Code != http.StatusAccepted {
		t.Fatalf("request: %d %s", asked.Code, asked.Body)
	}
	requestID := asked.json()["id"].(string)
	path := "/requests/" + requestID + "/report"
	franked := func(text string, k []byte) map[string]any {
		return map[string]any{"text": text, "franking_key": base64.RawStdEncoding.EncodeToString(k)}
	}

	for name, body := range map[string]map[string]any{
		"a short franking key": {"reason": "scam", "franked": map[string]any{"text": "send me money", "franking_key": "c2hvcnQ"}},
		"another text":         {"reason": "scam", "franked": franked("hello", key)},
		"illegal without note": {"reason": "illegal"},
	} {
		if r := e.do(t, request{method: http.MethodPost, path: path, token: bob.access, body: body}); r.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	for name, s := range map[string]session{"the requester": alice, "someone else": carol} {
		if r := e.do(t, request{method: http.MethodPost, path: path, token: s.access, body: map[string]any{"reason": "spam"}}); r.Code != http.StatusNotFound {
			t.Fatalf("%s: %d %s", name, r.Code, r.Body)
		}
	}

	if r := e.do(t, request{method: http.MethodPost, path: path, token: bob.access, body: map[string]any{
		"reason": "scam", "franked": franked("send me money", key), "reject": true,
	}}); r.Code != http.StatusNoContent {
		t.Fatalf("report: %d %s", r.Code, r.Body)
	}
	id, _ := strconv.ParseInt(requestID, 10, 64)
	ctx := context.Background()
	if req, err := e.store.Approvals().Get(ctx, id); err != nil || req.Status != postgres.RequestRejected || req.Envelope != nil {
		t.Fatalf("the request was not rejected: %+v %v", req, err)
	}
	bobID, _ := strconv.ParseInt(e.uid(t, bob), 10, 64)
	rep, err := e.store.ContentReports().Get(ctx, bobID, 0, id)
	if err != nil || rep.Kind != postgres.ContentReportRequest {
		t.Fatalf("report %+v %v", rep, err)
	}
	var c contentreports.Copy
	if err := json.Unmarshal(rep.Content, &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Messages) != 1 || !c.Messages[0].Verified || c.Messages[0].Text == nil || *c.Messages[0].Text != "send me money" {
		t.Fatalf("copy %+v", c)
	}
	if r := e.do(t, request{method: http.MethodPost, path: path, token: bob.access, body: map[string]any{"reason": "spam"}}); r.Code != http.StatusNotFound {
		t.Fatalf("a rejected request: %d %s", r.Code, r.Body)
	}
}

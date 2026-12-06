package contentreports_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/myronsi/messenger-back/internal/contentreports"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func (f *fixture) encryptedRequest(from, to int64, text string) (postgres.ApprovalRequest, []byte) {
	f.t.Helper()
	key := []byte(strings.Repeat("f", 32))
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(text))
	stored, err := json.Marshal(map[string]any{
		"algorithm": "m.megolm.v1.aes-sha2", "ciphertext": base64.RawStdEncoding.EncodeToString([]byte("sealed " + text)),
		"session_id": "s", "sender_key": "k", "device_id": "00000000-0000-0000-0000-000000000001",
		"franking_commitment": base64.RawStdEncoding.EncodeToString(mac.Sum(nil)),
	})
	if err != nil {
		f.t.Fatal(err)
	}
	envelope := string(stored)
	r, _, err := f.pg.Approvals().RequestDirect(context.Background(), postgres.DirectRequest{RequesterID: from, RecipientID: to, Envelope: &envelope, Ready: true})
	if err != nil {
		f.t.Fatal(err)
	}
	if r.ReservedChatID == nil || r.Envelope == nil {
		f.t.Fatalf("the request is not encrypted: %+v", r)
	}
	return r, key
}

func TestReportEncryptedRequestKeepsTheVerifiedTextAfterReject(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bob := f.user("alice"), f.user("bob")
	req, key := f.encryptedRequest(alice, bob, "send me money")

	var field *moderation.FieldError
	wrongKey := []byte(strings.Repeat("g", 32))
	refused := map[string]*contentreports.RequestFranked{
		"another text":        {Text: "hello", Key: key},
		"another key":         {Text: "send me money", Key: wrongKey},
		"a NUL in the text":   {Text: "send me\x00 money", Key: key},
		"a text over the cap": {Text: strings.Repeat("a", contentreports.MaxFrankedText+1), Key: key},
	}
	for name, fr := range refused {
		if err := f.svc.ReportRequest(ctx, bob, req.ID, "scam", nil, fr, true); !errors.As(err, &field) || field.Field != "franked" {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := f.pg.ContentReports().Get(ctx, bob, 0, req.ID); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("a refused report was saved: %v", err)
	}

	if err := f.svc.ReportRequest(ctx, bob, req.ID, "scam", str(" asks for money "), &contentreports.RequestFranked{Text: "send me money", Key: key}, true); err != nil {
		t.Fatal(err)
	}
	got, err := f.pg.Approvals().Get(ctx, req.ID)
	if err != nil || got.Status != postgres.RequestRejected || got.Envelope != nil {
		t.Fatalf("reject: true did not reject the request: %+v %v", got, err)
	}
	rep, c := f.copyOf(bob, 0, req.ID)
	if rep.Kind != postgres.ContentReportRequest || rep.TargetID == nil || *rep.TargetID != alice || rep.Note == nil || *rep.Note != "asks for money" {
		t.Fatalf("report %+v", rep)
	}
	if c.Request == nil || c.Request.ID != strconv.FormatInt(req.ID, 10) || c.Request.ReservedChatID == nil || *c.Request.ReservedChatID != strconv.FormatInt(*req.ReservedChatID, 10) {
		t.Fatalf("request in the copy: %+v", c.Request)
	}
	if len(c.Messages) != 1 {
		t.Fatalf("messages %+v", c.Messages)
	}
	m := c.Messages[0]
	if !m.Encrypted || !m.Verified || !m.Reported || m.Text == nil || *m.Text != "send me money" || m.SenderName != "alice" || m.SenderID == nil || *m.SenderID != strconv.FormatInt(alice, 10) {
		t.Fatalf("message %+v", m)
	}
	if !m.SentAt.Equal(req.CreatedAt.UTC()) {
		t.Fatalf("sent at %v, request created at %v", m.SentAt, req.CreatedAt)
	}
	if len(f.metrics.got) != 1 || f.metrics.got[0] != "request:scam" {
		t.Fatalf("metrics %v", f.metrics.got)
	}
}

func TestReportEncryptedRequestWithoutFrankedKeepsNoText(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bob := f.user("alice"), f.user("bob")
	req, _ := f.encryptedRequest(alice, bob, "hi")
	if err := f.svc.ReportRequest(ctx, bob, req.ID, "spam", nil, nil, false); err != nil {
		t.Fatal(err)
	}
	got, err := f.pg.Approvals().Get(ctx, req.ID)
	if err != nil || got.Status != postgres.RequestPending {
		t.Fatalf("a report without reject changed the request: %+v %v", got, err)
	}
	_, c := f.copyOf(bob, 0, req.ID)
	if m := c.Messages[0]; !m.Encrypted || m.Verified || m.Text != nil {
		t.Fatalf("message %+v", m)
	}
}

func TestReportPlainRequestCopiesItsPreview(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bob := f.user("alice"), f.user("bob")
	text := "buy followers"
	req, _, err := f.pg.Approvals().RequestDirect(ctx, postgres.DirectRequest{RequesterID: alice, RecipientID: bob, MessageText: &text})
	if err != nil {
		t.Fatal(err)
	}
	var field *moderation.FieldError
	if err := f.svc.ReportRequest(ctx, bob, req.ID, "spam", nil, &contentreports.RequestFranked{Text: text, Key: []byte(strings.Repeat("f", 32))}, false); !errors.As(err, &field) || field.Field != "franked" {
		t.Fatalf("franked on a plain request: %v", err)
	}
	if err := f.svc.ReportRequest(ctx, bob, req.ID, "illegal", nil, nil, false); !errors.As(err, &field) || field.Field != "note" {
		t.Fatalf("illegal without a note: %v", err)
	}
	if err := f.svc.ReportRequest(ctx, bob, req.ID, "spam", nil, nil, false); err != nil {
		t.Fatal(err)
	}
	_, c := f.copyOf(bob, 0, req.ID)
	if m := c.Messages[0]; m.Encrypted || m.Verified || m.Text == nil || *m.Text != text {
		t.Fatalf("message %+v", m)
	}
	if c.Request == nil || c.Request.ReservedChatID != nil {
		t.Fatalf("request in the copy: %+v", c.Request)
	}
	if err := f.svc.ReportRequest(ctx, bob, req.ID, "scam", nil, nil, true); err != nil {
		t.Fatal(err)
	}
	rep, c := f.copyOf(bob, 0, req.ID)
	if rep.Reason != "scam" || *c.Messages[0].Text != text {
		t.Fatalf("reporting again: %+v %+v", rep, c)
	}
}

func TestReportRequestOnlyForTheRecipientOfAPendingRequest(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bob, carol := f.user("alice"), f.user("bob"), f.user("carol")
	req, _ := f.encryptedRequest(alice, bob, "hi")
	for name, reporter := range map[string]int64{"the requester": alice, "someone else": carol} {
		if err := f.svc.ReportRequest(ctx, reporter, req.ID, "spam", nil, nil, false); !errors.Is(err, moderation.ErrNotFound) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := f.svc.ReportRequest(ctx, bob, req.ID+1000, "spam", nil, nil, false); !errors.Is(err, moderation.ErrNotFound) {
		t.Fatalf("an unknown request: %v", err)
	}
	if _, err := f.pg.Approvals().Reject(ctx, req.ID, bob); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ReportRequest(ctx, bob, req.ID, "spam", nil, nil, false); !errors.Is(err, moderation.ErrNotFound) {
		t.Fatalf("an answered request: %v", err)
	}
}

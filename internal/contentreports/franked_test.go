package contentreports_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/contentreports"
	"github.com/myronsi/messenger-back/internal/franking"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

func testFranking(t *testing.T) *franking.Keys {
	t.Helper()
	k, err := franking.Parse("t1:"+base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32))), nil)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

type frankedText struct {
	text string
	key  []byte
}

func (f *fixture) sendFranked(chatID, sender int64, device uuid.UUID, text string, stamped bool) (scylla.Message, frankedText) {
	f.t.Helper()
	key := []byte(uuid.NewString()[:32])
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(text))
	r := messages.SendRequest{
		ChatID: chatID, SenderID: sender, ClientTempID: uuid.NewString(), Type: scylla.TypeText, SessionID: device,
		Encrypted: &messages.Envelope{
			Algorithm: messages.MegolmAlgorithm, Ciphertext: base64.RawStdEncoding.EncodeToString([]byte("sealed " + text)),
			SessionID: "s", SenderKey: "k", DeviceID: device,
		},
	}
	r.FrankingCommitment = base64.RawStdEncoding.EncodeToString(mac.Sum(nil))
	svc := f.msgs
	if !stamped {
		svc = f.legacy
	}
	sent, err := svc.Send(context.Background(), r)
	if err != nil {
		f.t.Fatal(err)
	}
	return sent.Message, frankedText{text, key}
}

func TestFrankedReportCarriesOnlyVerifiedText(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bob := f.user("alice"), f.user("bob")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	if _, _, err := f.pg.Chats().Encrypt(ctx, chat.ID); err != nil {
		t.Fatal(err)
	}
	device := uuid.New()
	before, beforeText := f.sendFranked(chat.ID, alice, device, "hi bob", true)
	unstamped, unstampedText := f.sendFranked(chat.ID, alice, device, "no commitment", false)
	bad, badText := f.sendFranked(chat.ID, alice, device, "send me money", true)
	if e, _ := messages.ParseEnvelope(bad.Envelope); e.Franking == nil || e.Franking.KeyID != "t1" {
		t.Fatalf("no stamp on the stored envelope: %+v", e)
	}

	franked := func(m scylla.Message, ft frankedText) contentreports.Franked {
		return contentreports.Franked{MessageID: m.ID, Text: ft.text, Key: ft.key}
	}
	var field *moderation.FieldError
	refused := map[string][]contentreports.Franked{
		"other text":      {{MessageID: bad.ID, Text: "send me flowers", Key: badText.key}},
		"other key":       {{MessageID: bad.ID, Text: badText.text, Key: beforeText.key}},
		"no stamp":        {franked(unstamped, unstampedText)},
		"not in report":   {{MessageID: bad.ID + 999, Text: "x", Key: badText.key}},
		"listed twice":    {franked(bad, badText), franked(bad, badText)},
		"text of another": {{MessageID: before.ID, Text: badText.text, Key: badText.key}},
	}
	for name, list := range refused {
		if err := f.svc.ReportMessage(ctx, bob, chat.ID, bad.ID, "scam", nil, list); !errors.As(err, &field) || field.Field != "franked" {
			t.Errorf("%s: %v", name, err)
		}
	}

	if err := f.svc.ReportMessage(ctx, bob, chat.ID, bad.ID, "scam", nil, []contentreports.Franked{franked(bad, badText), franked(before, beforeText)}); err != nil {
		t.Fatal(err)
	}
	_, c := f.copyOf(bob, chat.ID, bad.ID)
	got := map[string]contentreports.CopyMessage{}
	for _, m := range c.Messages {
		got[m.ID] = m
	}
	id := func(m scylla.Message) string { return strconv.FormatInt(m.ID, 10) }
	if m := got[id(bad)]; !m.Encrypted || !m.Verified || m.Text == nil || *m.Text != "send me money" || !m.Reported {
		t.Fatalf("reported message: %+v", m)
	}
	if m := got[id(before)]; !m.Verified || m.Text == nil || *m.Text != "hi bob" {
		t.Fatalf("context message: %+v", m)
	}
	if m := got[id(unstamped)]; !m.Encrypted || m.Verified || m.Text != nil {
		t.Fatalf("unverified message carries text: %+v", m)
	}
}

package contentreports_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/contentreports"
	"github.com/myronsi/messenger-back/internal/e2ee"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

func (f *fixture) sticker(owner int64) int64 {
	f.t.Helper()
	ctx := context.Background()
	side := int32(512)
	a, err := f.pg.Attachments().Create(ctx, postgres.NewAttachment{
		UploaderID: &owner, Purpose: postgres.PurposeSticker, Kind: "image", Filename: "sticker.webp",
		StorageKey: "stickers/" + uuid.NewString(), MimeType: "image/webp", Size: 100, Width: &side, Height: &side,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	pack, err := f.pg.Stickers().CreatePack(ctx, owner, "Mine", "p"+uuid.NewString()[:8], 50)
	if err != nil {
		f.t.Fatal(err)
	}
	id, err := f.pg.Stickers().AddSticker(ctx, owner, pack.ID, a.ID, "🙂", 120)
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) sendSealed(r messages.SendRequest, content map[string]any) (scylla.Message, contentreports.Franked) {
	f.t.Helper()
	raw, _ := json.Marshal(content)
	canonical, err := e2ee.Canonical(raw)
	if err != nil {
		f.t.Fatal(err)
	}
	key := bytes.Repeat([]byte("s"), 32)
	mac := hmac.New(sha256.New, key)
	mac.Write(canonical)
	r.ClientTempID = uuid.NewString()
	r.FrankingCommitment = base64.RawStdEncoding.EncodeToString(mac.Sum(nil))
	r.Encrypted = &messages.Envelope{
		Algorithm: messages.MegolmAlgorithm, Ciphertext: "c2VhbGVk", SessionID: "s", SenderKey: "k", DeviceID: r.SessionID,
	}
	sent, err := f.msgs.Send(context.Background(), r)
	if err != nil {
		f.t.Fatal(err)
	}
	return sent.Message, contentreports.Franked{MessageID: sent.Message.ID, Content: raw, Key: key}
}

func TestFrankedReportVerifiesEverySealedKind(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bob := f.user("alice"), f.user("bob")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	if _, _, err := f.pg.Chats().Encrypt(ctx, chat.ID); err != nil {
		t.Fatal(err)
	}
	device := uuid.New()
	send := func(typ string) messages.SendRequest {
		return messages.SendRequest{ChatID: chat.ID, SenderID: alice, Type: typ, SessionID: device}
	}
	header, headerFranked := f.sendSealed(send(scylla.TypeText), map[string]any{
		"msgtype": "io.messenger.import.header", "body": "Imported chat", "names": map[string]any{"1": "Carol"},
	})
	location, locationFranked := f.sendSealed(send(scylla.TypeText), map[string]any{
		"msgtype": "m.location", "body": "Meet here", "geo_uri": "geo:52.52,13.405",
	})
	contact, contactFranked := f.sendSealed(send(scylla.TypeText), map[string]any{
		"msgtype": "io.messenger.contact", "body": "Carol", "user_id": "42",
	})
	stickerReq := send(scylla.TypeSticker)
	stickerID := f.sticker(alice)
	stickerReq.StickerID = &stickerID
	sticker, stickerFranked := f.sendSealed(stickerReq, map[string]any{"msgtype": "io.messenger.sticker", "body": "🙂"})
	pollReq := send(scylla.TypePoll)
	pollReq.SealedPoll = &messages.SealedPollInput{}
	poll, pollFranked := f.sendSealed(pollReq, map[string]any{
		"msgtype": "io.messenger.poll", "body": "Send me your password?", "options": []any{"yes", "no"},
	})
	after, afterText := f.sendFranked(chat.ID, alice, device, "now", true)

	tampered := pollFranked
	tampered.Content = json.RawMessage(`{"body":"Lunch?","msgtype":"io.messenger.poll","options":["yes","no"]}`)
	var field *moderation.FieldError
	refused := map[string][]contentreports.Franked{
		"tampered poll":          {tampered},
		"sticker as text":        {{MessageID: sticker.ID, Text: "🙂", Key: stickerFranked.Key}},
		"content of another":     {{MessageID: poll.ID, Content: locationFranked.Content, Key: locationFranked.Key}},
		"content without a body": {{MessageID: poll.ID, Content: json.RawMessage(`{"msgtype":"io.messenger.poll"}`), Key: pollFranked.Key}},
	}
	for name, list := range refused {
		if err := f.svc.ReportMessage(ctx, bob, chat.ID, poll.ID, "scam", nil, list); !errors.As(err, &field) || field.Field != "franked" {
			t.Errorf("%s: %v", name, err)
		}
	}

	all := []contentreports.Franked{
		headerFranked, locationFranked, contactFranked, stickerFranked, pollFranked,
		{MessageID: after.ID, Text: afterText.text, Key: afterText.key},
	}
	if err := f.svc.ReportMessage(ctx, bob, chat.ID, poll.ID, "scam", nil, all); err != nil {
		t.Fatal(err)
	}
	_, c := f.copyOf(bob, chat.ID, poll.ID)
	got := map[string]contentreports.CopyMessage{}
	for _, m := range c.Messages {
		got[m.ID] = m
	}
	want := map[int64]string{
		header.ID: "Imported chat", location.ID: "Meet here", contact.ID: "Carol", sticker.ID: "🙂",
		poll.ID: "Send me your password?", after.ID: "now",
	}
	for msgID, text := range want {
		m := got[idString(msgID)]
		if !m.Encrypted || !m.Verified || m.Text == nil || *m.Text != text {
			t.Errorf("message %d: %+v", msgID, m)
		}
	}
	if !got[idString(poll.ID)].Reported {
		t.Fatalf("the poll is not the reported message: %+v", got[idString(poll.ID)])
	}
}

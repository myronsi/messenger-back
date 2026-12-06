package messages_test

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

const testCommitment = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc"

func envelope(device uuid.UUID, text string) messages.Envelope {
	return messages.Envelope{
		Algorithm: messages.MegolmAlgorithm, Ciphertext: base64.RawStdEncoding.EncodeToString([]byte(text)),
		SessionID: "megolm-session", SenderKey: "curve25519-key", DeviceID: device,
	}
}

func (f *fixture) history(viewer, chatID int64) []scylla.Message {
	f.t.Helper()
	p, err := f.svc.History(context.Background(), viewer, scylla.PageQuery{ChatID: chatID, Limit: 50})
	if err != nil {
		f.t.Fatal(err)
	}
	return p.Messages
}

func TestEncryptedChatTakesOnlyEnvelopes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bob := f.user("alice"), f.user("bob")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	device := uuid.New()
	env := envelope(device, "hello")
	encrypted := func(temp string, e messages.Envelope) messages.SendRequest {
		return messages.SendRequest{ChatID: chat.ID, SenderID: alice, ClientTempID: temp, Type: scylla.TypeText, Encrypted: &e, SessionID: device, FrankingCommitment: testCommitment}
	}

	if _, err := f.svc.Send(ctx, encrypted("early", env)); !errors.Is(err, messages.ErrChatNotEncrypted) {
		t.Fatalf("envelope before the switch: %v", err)
	}
	plain := f.send(chat.ID, alice, "plain", "before the switch")
	if _, switched, err := f.pg.Chats().Encrypt(ctx, chat.ID); err != nil || !switched {
		t.Fatalf("switch: %v %v", switched, err)
	}
	if c, switched, err := f.pg.Chats().Encrypt(ctx, chat.ID); err != nil || switched || c.EncryptedSince == nil {
		t.Fatalf("second switch: %v %v", switched, err)
	}
	if _, err := f.svc.Send(ctx, messages.SendRequest{ChatID: chat.ID, SenderID: alice, ClientTempID: "p", Type: scylla.TypeText, Content: str("plain")}); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("plain send: %v", err)
	}

	padded := env
	padded.Ciphertext = "YQ=="
	wrongAlg := env
	wrongAlg.Algorithm = "m.olm.v1.curve25519-aes-sha2"
	invalid := map[string]messages.SendRequest{
		"other device":    encrypted("d", envelope(uuid.New(), "x")),
		"padded base64":   encrypted("b", padded),
		"wrong algorithm": encrypted("a", wrongAlg),
		"with content": func() messages.SendRequest {
			r := encrypted("c", env)
			r.Content = str("leak")
			return r
		}(),
		"file type": func() messages.SendRequest {
			r := encrypted("f", env)
			r.Type = scylla.TypeFile
			return r
		}(),
		"repeated mentions": func() messages.SendRequest {
			r := encrypted("m", env)
			r.Mentions = []int64{bob, bob}
			return r
		}(),
		"mentions without envelope": {ChatID: chat.ID, SenderID: alice, ClientTempID: "n", Type: scylla.TypeText, Content: str("x"), Mentions: []int64{bob}},
	}
	for name, r := range invalid {
		if _, err := f.svc.Send(ctx, r); !errors.Is(err, messages.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}

	sent, err := f.svc.Send(ctx, encrypted("ok", env))
	if err != nil {
		t.Fatal(err)
	}
	if sent.Message.Content != nil || sent.Message.Envelope == nil {
		t.Fatalf("stored %+v", sent.Message)
	}
	reply := encrypted("reply", envelope(device, "reply"))
	reply.ReplyTo = &sent.Message.ID
	if _, err := f.svc.Send(ctx, reply); err != nil {
		t.Fatalf("encrypted reply: %v", err)
	}
	var stored scylla.Message
	for _, m := range f.history(bob, chat.ID) {
		if m.ID == sent.Message.ID {
			stored = m
		}
	}
	if got, ok := messages.ParseEnvelope(stored.Envelope); !ok || got.Envelope != env || got.Franking != nil || stored.Content != nil {
		t.Fatalf("history envelope %+v %v", got, ok)
	}

	if _, err := f.svc.Edit(ctx, alice, chat.ID, sent.Message.ID, "plain edit"); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("plain edit of an envelope: %v", err)
	}
	if _, err := f.svc.Edit(ctx, alice, chat.ID, plain.ID, "plain edit"); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("plain edit in an encrypted chat: %v", err)
	}
	newEnv := envelope(device, "hello again")
	if _, err := f.svc.EditEncrypted(ctx, bob, chat.ID, sent.Message.ID, messages.EncryptedEdit{Envelope: newEnv, SessionID: device, FrankingCommitment: testCommitment}); !errors.Is(err, messages.ErrForbidden) {
		t.Fatalf("edit of someone else's envelope: %v", err)
	}
	if _, err := f.svc.EditEncrypted(ctx, alice, chat.ID, plain.ID, messages.EncryptedEdit{Envelope: newEnv, SessionID: device, FrankingCommitment: testCommitment}); !errors.Is(err, messages.ErrChatNotEncrypted) {
		t.Fatalf("envelope edit of a plain message: %v", err)
	}
	if _, err := f.svc.EditEncrypted(ctx, alice, chat.ID, sent.Message.ID, messages.EncryptedEdit{Envelope: newEnv, SessionID: uuid.New(), FrankingCommitment: testCommitment}); !errors.Is(err, messages.ErrInvalid) {
		t.Fatalf("edit from another session: %v", err)
	}
	edited, err := f.svc.EditEncrypted(ctx, alice, chat.ID, sent.Message.ID, messages.EncryptedEdit{Envelope: newEnv, SessionID: device, FrankingCommitment: testCommitment})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := messages.ParseEnvelope(edited.Envelope); got.Envelope != newEnv || edited.EditedAt == nil {
		t.Fatalf("edited %+v", edited)
	}
	for _, m := range f.history(bob, chat.ID) {
		if m.ID == sent.Message.ID {
			if got, _ := messages.ParseEnvelope(m.Envelope); got.Envelope != newEnv || m.EditedAt == nil {
				t.Fatalf("history after edit %+v", m)
			}
		}
	}

	other, _, _ := f.pg.Chats().CreateDirect(ctx, alice, f.user("carol"))
	if _, err := f.svc.Forward(ctx, alice, sent.Message.ID, []int64{other.ID}); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("forward out: %v", err)
	}
	outside := f.send(other.ID, alice, "o", "outside")
	if _, err := f.svc.Forward(ctx, alice, outside.ID, []int64{chat.ID}); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("forward in: %v", err)
	}

	if err := f.svc.Delete(ctx, alice, chat.ID, sent.Message.ID, messages.ScopeEveryone); err != nil {
		t.Fatal(err)
	}
	for _, m := range f.history(bob, chat.ID) {
		if m.ID == sent.Message.ID && (!m.Deleted || m.Envelope != nil) {
			t.Fatalf("deleted message keeps its envelope: %+v", m)
		}
	}
}

func TestOnlyDirectChatsSwitch(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.user("owner")
	group, err := f.pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: owner, Name: "G", MemberIDs: []int64{f.user("member")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.pg.Chats().Encrypt(ctx, group.ID); !errors.Is(err, postgres.ErrConflict) {
		t.Fatalf("group switch: %v", err)
	}
}

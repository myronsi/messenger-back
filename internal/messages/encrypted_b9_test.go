package messages_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

type switchHook struct {
	scylla.MessageRepository
	before func(scylla.Message)
}

func (h switchHook) Insert(ctx context.Context, m scylla.Message) error {
	if h.before != nil {
		h.before(m)
	}
	return h.MessageRepository.Insert(ctx, m)
}

func (f *fixture) encryptGroup(chatID int64) {
	f.t.Helper()
	if _, err := f.pg.Pool().Exec(context.Background(), `UPDATE chats SET encrypted_since = now() WHERE id = $1`, chatID); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) encryptedSend(chatID, sender int64, device uuid.UUID, temp string) scylla.Message {
	f.t.Helper()
	env := envelope(device, temp)
	sent, err := f.svc.Send(context.Background(), messages.SendRequest{ChatID: chatID, SenderID: sender, ClientTempID: temp, Type: scylla.TypeText, Encrypted: &env, SessionID: device, FrankingCommitment: testCommitment})
	if err != nil {
		f.t.Fatalf("encrypted send: %v", err)
	}
	return sent.Message
}

func (f *fixture) ownSticker(owner int64) int64 {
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

func (f *fixture) encryptedUpload(owner int64) uuid.UUID {
	f.t.Helper()
	a, err := f.pg.Attachments().Create(context.Background(), postgres.NewAttachment{
		UploaderID: &owner, Purpose: postgres.PurposeMessage, Kind: "image", StorageKey: "test/" + uuid.NewString(),
		MimeType: "application/octet-stream", Size: 100, Encrypted: true,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return a.ID
}

func TestEncryptedReactions(t *testing.T) {
	var repo scylla.MessageRepository
	f := newFixtureWith(t, func(r scylla.MessageRepository) scylla.MessageRepository { repo = r; return r })
	ctx := context.Background()
	alice, bob, carol, dave := f.user("alice_rx"), f.user("bob_rx"), f.user("carol_rx"), f.user("dave_rx")
	group, err := f.pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: alice, Name: "G", MemberIDs: []int64{bob, carol}})
	if err != nil {
		t.Fatal(err)
	}
	device := uuid.New()
	react := func(user, messageID int64) (int64, error) {
		return f.svc.ReactEncrypted(ctx, user, group.ID, messageID, messages.EncryptedReaction{Envelope: envelope(device, "👍"), SessionID: device, FrankingCommitment: testCommitment})
	}

	before := f.send(group.ID, alice, "plain", "before")
	if _, err := react(alice, before.ID); !errors.Is(err, messages.ErrChatNotEncrypted) {
		t.Fatalf("envelope reaction in a plain chat: %v", err)
	}
	if err := f.svc.React(ctx, bob, group.ID, before.ID, "👍", true); err != nil {
		t.Fatal(err)
	}
	f.encryptGroup(group.ID)
	m := f.encryptedSend(group.ID, alice, device, "target")
	if err := f.svc.React(ctx, alice, group.ID, m.ID, "👍", true); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("plain emoji in an encrypted chat: %v", err)
	}
	if err := f.svc.React(ctx, bob, group.ID, before.ID, "👍", false); err != nil {
		t.Fatalf("removing an old plain reaction: %v", err)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 30 {
		wg.Go(func() {
			if _, err := react(bob, m.ID); err == nil {
				mu.Lock()
				won++
				mu.Unlock()
			} else if !errors.Is(err, messages.ErrLimit) {
				t.Errorf("concurrent add: %v", err)
			}
		})
	}
	wg.Wait()
	n, err := repo.CountReactionEnvelopes(ctx, group.ID, m.ID, bob)
	if err != nil || n != won || n == 0 {
		t.Fatalf("concurrent adds kept %d rows for %d wins: %v", n, won, err)
	}
	for n < messages.MaxReactionsPerUser {
		if _, err := react(bob, m.ID); err != nil {
			t.Fatal(err)
		}
		n++
	}
	var aliceIDs []int64
	for range messages.MaxReactionsPerUser {
		id, err := react(alice, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		aliceIDs = append(aliceIDs, id)
		if _, err := react(carol, m.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := react(alice, m.ID); !errors.Is(err, messages.ErrLimit) {
		t.Fatalf("21st reaction: %v", err)
	}

	deco, err := f.svc.Decorate(ctx, bob, group.ID, []scylla.Message{m})
	if err != nil {
		t.Fatal(err)
	}
	want := n + 2*messages.MaxReactionsPerUser
	if len(deco.Envelopes[m.ID]) != messages.ReactionsPerMessage || deco.EnvelopeTotals[m.ID] != want {
		t.Fatalf("history carries %d of %d", len(deco.Envelopes[m.ID]), deco.EnvelopeTotals[m.ID])
	}
	seen := map[int64]bool{}
	var after *scylla.ReactionCursor
	for {
		page, err := f.svc.ListEncryptedReactions(ctx, carol, group.ID, m.ID, after, 25)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range page.Items {
			seen[r.ReactionID] = true
		}
		if page.Next == nil {
			break
		}
		after = page.Next
	}
	if len(seen) != want {
		t.Fatalf("paging saw %d reactions", len(seen))
	}
	if _, err := f.svc.ListEncryptedReactions(ctx, dave, group.ID, m.ID, nil, 25); err == nil {
		t.Fatal("a non-member listed reactions")
	}

	if err := f.svc.RemoveEncryptedReaction(ctx, bob, group.ID, m.ID, aliceIDs[0]); !errors.Is(err, messages.ErrNotFound) {
		t.Fatalf("removing someone else's reaction: %v", err)
	}
	if err := f.svc.RemoveEncryptedReaction(ctx, alice, group.ID, m.ID, aliceIDs[0]); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RemoveEncryptedReaction(ctx, alice, group.ID, m.ID, aliceIDs[0]); !errors.Is(err, messages.ErrNotFound) {
		t.Fatalf("second remove: %v", err)
	}
	if _, err := react(alice, m.ID); err != nil {
		t.Fatalf("a freed slot: %v", err)
	}

	total := func(id int64) int {
		_, totals, err := repo.ReactionEnvelopes(ctx, group.ID, []int64{id}, messages.ReactionsPerMessage)
		if err != nil {
			t.Fatal(err)
		}
		return totals[id]
	}
	if err := f.svc.Delete(ctx, alice, group.ID, m.ID, messages.ScopeEveryone); err != nil {
		t.Fatal(err)
	}
	if n := total(m.ID); n != 0 {
		t.Fatalf("delete for everyone left %d reaction rows", n)
	}
	removed := f.encryptedSend(group.ID, bob, device, "removed")
	if _, err := react(carol, removed.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.RemoveByModeration(ctx, group.ID, removed.ID, scylla.ModerationRemoval{Code: "spam"}); err != nil {
		t.Fatal(err)
	}
	if n := total(removed.ID); n != 0 {
		t.Fatalf("moderation removal left %d reaction rows", n)
	}
}

func TestEncryptedStickersAndAppForwards(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice, bob, carol, dave := f.user("alice_fw"), f.user("bob_fw"), f.user("carol_fw"), f.user("dave_fw")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	source, _, _ := f.pg.Chats().CreateDirect(ctx, alice, carol)
	hidden, _, _ := f.pg.Chats().CreateDirect(ctx, carol, dave)
	plain, _, _ := f.pg.Chats().CreateDirect(ctx, alice, dave)
	for _, c := range []int64{chat.ID, source.ID, hidden.ID} {
		if _, _, err := f.pg.Chats().Encrypt(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	device := uuid.New()
	env := envelope(device, "x")
	sticker := f.ownSticker(alice)

	stickerReq := func(chatID int64, temp string) messages.SendRequest {
		return messages.SendRequest{ChatID: chatID, SenderID: alice, ClientTempID: temp, Type: scylla.TypeSticker, Encrypted: &env, SessionID: device, FrankingCommitment: testCommitment}
	}
	sent, err := f.svc.Send(ctx, stickerReq(chat.ID, "st"))
	if err != nil {
		t.Fatal(err)
	}
	if m := sent.Message; m.StickerID != nil || m.AttachmentID != nil || m.Content != nil || m.Envelope == nil {
		t.Fatalf("sticker envelope stored as %+v", m)
	}
	leaky := stickerReq(chat.ID, "st2")
	leaky.StickerID = &sticker
	if _, err := f.svc.Send(ctx, leaky); !errors.Is(err, messages.ErrInvalid) {
		t.Fatalf("cleartext sticker_id next to the envelope: %v", err)
	}
	withFile := stickerReq(chat.ID, "st2b")
	upload0 := f.encryptedUpload(alice)
	withFile.AttachmentID = &upload0
	if _, err := f.svc.Send(ctx, withFile); !errors.Is(err, messages.ErrInvalid) {
		t.Fatalf("encrypted sticker with an attachment: %v", err)
	}
	if _, err := f.svc.Send(ctx, stickerReq(plain.ID, "st3")); !errors.Is(err, messages.ErrChatNotEncrypted) {
		t.Fatalf("sticker envelope in a plain chat: %v", err)
	}
	if recent, err := f.pg.Stickers().Recent(ctx, alice, 20); err != nil || len(recent) != 0 {
		t.Fatalf("an encrypted sticker told the server which sticker it was: %v %v", recent, err)
	}
	if _, err := f.svc.Send(ctx, messages.SendRequest{ChatID: chat.ID, SenderID: alice, ClientTempID: "st4", Type: scylla.TypeSticker, StickerID: &sticker}); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("plain sticker in an encrypted chat: %v", err)
	}

	upload := f.encryptedUpload(carol)
	carolEnv := envelope(device, "photo")
	original, err := f.svc.Send(ctx, messages.SendRequest{ChatID: source.ID, SenderID: carol, ClientTempID: "src", Type: scylla.TypeFile, AttachmentID: &upload, Encrypted: &carolEnv, SessionID: device, FrankingCommitment: testCommitment})
	if err != nil {
		t.Fatal(err)
	}
	secret := f.encryptedSend(hidden.ID, carol, device, "secret")
	forward := func(temp string, from messages.ForwardRef, attachment *uuid.UUID) (messages.Sent, error) {
		typ := scylla.TypeText
		if attachment != nil {
			typ = scylla.TypeFile
		}
		return f.svc.Send(ctx, messages.SendRequest{ChatID: chat.ID, SenderID: alice, ClientTempID: temp, Type: typ, AttachmentID: attachment, Encrypted: &env, SessionID: device, ForwardedFrom: &from, FrankingCommitment: testCommitment})
	}
	copied, err := forward("fw", messages.ForwardRef{ChatID: source.ID, MessageID: original.Message.ID}, &upload)
	if err != nil {
		t.Fatal(err)
	}
	if fw := copied.Message.Forwarded; fw == nil || fw.SenderID == nil || *fw.SenderID != carol || fw.MessageID != original.Message.ID {
		t.Fatalf("forwarded origin %+v", copied.Message.Forwarded)
	}
	if _, err := forward("fw2", messages.ForwardRef{ChatID: source.ID, MessageID: original.Message.ID}, &upload); err != nil {
		t.Fatalf("second copy of the same file: %v", err)
	}
	if _, err := forward("fw3", messages.ForwardRef{ChatID: hidden.ID, MessageID: secret.ID}, nil); !errors.Is(err, messages.ErrNotFound) {
		t.Fatalf("forward of an invisible message: %v", err)
	}
	other := f.encryptedUpload(dave)
	if _, err := forward("fw4", messages.ForwardRef{ChatID: source.ID, MessageID: original.Message.ID}, &other); !errors.Is(err, messages.ErrInvalid) {
		t.Fatalf("attachment outside the source: %v", err)
	}
	if _, err := f.svc.Send(ctx, messages.SendRequest{ChatID: plain.ID, SenderID: alice, ClientTempID: "fw5", Type: scylla.TypeText, Content: str("x"), ForwardedFrom: &messages.ForwardRef{ChatID: source.ID, MessageID: original.Message.ID}}); !errors.Is(err, messages.ErrInvalid) {
		t.Fatalf("forwarded_from on a plain send: %v", err)
	}
	if _, err := f.svc.Forward(ctx, alice, original.Message.ID, []int64{chat.ID}); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("server copy of an envelope: %v", err)
	}
}

func TestPlainSendRacingASwitch(t *testing.T) {
	var f *fixture
	var target int64
	f = newFixtureWith(t, func(r scylla.MessageRepository) scylla.MessageRepository {
		return switchHook{MessageRepository: r, before: func(m scylla.Message) {
			if m.ChatID == target && m.Envelope == nil {
				if _, _, err := f.pg.Chats().Encrypt(context.Background(), m.ChatID); err != nil {
					t.Error(err)
				}
			}
		}}
	})
	ctx := context.Background()
	alice, bob := f.user("alice_race"), f.user("bob_race")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	target = chat.ID
	_, err := f.svc.Send(ctx, messages.SendRequest{ChatID: chat.ID, SenderID: alice, ClientTempID: "race", Type: scylla.TypeText, Content: str("racing https://example.com/raced")})
	if !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("plain send racing a switch: %v", err)
	}
	var links int
	if err := f.pg.Pool().QueryRow(ctx, `SELECT count(*) FROM chat_links WHERE chat_id = $1`, chat.ID).Scan(&links); err != nil || links != 0 {
		t.Fatalf("the racing message left %d chat links behind (%v)", links, err)
	}
	for _, m := range f.history(bob, chat.ID) {
		if m.Content != nil && strings.HasPrefix(*m.Content, "racing") {
			t.Fatalf("the racing plain message is readable: %+v", m)
		}
	}
	if len(f.rec.created) != 0 {
		t.Fatalf("the racing message was delivered: %+v", f.rec.created)
	}

	f.svc.KeepUnsent(ctx, messages.SendRequest{ChatID: chat.ID, SenderID: alice, ClientTempID: "late", Type: scylla.TypeText, Content: str("late")}, messages.ErrRateLimited)
	if unsent, err := f.svc.ListUnsent(ctx, alice, chat.ID); err != nil || len(unsent) != 0 {
		t.Fatalf("a plain send to an encrypted chat was kept unsent: %+v %v", unsent, err)
	}
}

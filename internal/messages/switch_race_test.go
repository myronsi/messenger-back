package messages_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

type editHook struct {
	scylla.MessageRepository
	before func(chatID int64)
}

func (h editHook) Edit(ctx context.Context, chatID, messageID int64, content string, at time.Time, mentions []int64, all bool) error {
	if h.before != nil {
		h.before(chatID)
	}
	return h.MessageRepository.Edit(ctx, chatID, messageID, content, at, mentions, all)
}

func TestPlainForwardRacingASwitch(t *testing.T) {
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
	alice, bob, carol := f.user("alice_fwd_race"), f.user("bob_fwd_race"), f.user("carol_fwd_race")
	source, _, _ := f.pg.Chats().CreateDirect(ctx, alice, carol)
	src := f.send(source.ID, alice, "src", "forward me https://example.com/fwd")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	target = chat.ID
	if _, err := f.svc.Forward(ctx, alice, src.ID, []int64{chat.ID}); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("plain forward racing a switch: %v", err)
	}
	for _, m := range f.history(bob, chat.ID) {
		if m.Content != nil && *m.Content == *src.Content {
			t.Fatalf("the racing forward is readable: %+v", m)
		}
	}
	var links int
	if err := f.pg.Pool().QueryRow(ctx, `SELECT count(*) FROM chat_links WHERE chat_id = $1`, chat.ID).Scan(&links); err != nil || links != 0 {
		t.Fatalf("the racing forward left %d chat links behind (%v)", links, err)
	}
}

func TestPlainEditRacingASwitch(t *testing.T) {
	var f *fixture
	var target int64
	switched := false
	f = newFixtureWith(t, func(r scylla.MessageRepository) scylla.MessageRepository {
		return editHook{MessageRepository: r, before: func(chatID int64) {
			if chatID == target && !switched {
				switched = true
				if _, _, err := f.pg.Chats().Encrypt(context.Background(), chatID); err != nil {
					t.Error(err)
				}
			}
		}}
	})
	ctx := context.Background()
	alice, bob := f.user("alice_edit_race"), f.user("bob_edit_race")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	sent := f.send(chat.ID, alice, "orig", "before the switch")
	target = chat.ID
	if _, err := f.svc.Edit(ctx, alice, chat.ID, sent.ID, "typed after the switch"); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("plain edit racing a switch: %v", err)
	}
	for _, m := range f.history(bob, chat.ID) {
		if m.ID == sent.ID && (m.Content == nil || *m.Content != "before the switch") {
			t.Fatalf("the racing edit is readable: %+v", m)
		}
	}
}

func TestPlainImportFinishAfterASwitch(t *testing.T) {
	f := newImportFixture(t)
	ctx := context.Background()
	alice, bob := f.user("alice_imp_race"), f.user("bob_imp_race")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	ci := f.start(chat.ID, alice, importStart, importEnd, bob)
	if _, err := f.svc.AddImportBatch(ctx, alice, ci.ID, 0, importBatch(importStart)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.pg.Chats().Encrypt(ctx, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.FinishImport(ctx, alice, ci.ID); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("finishing a plain import after a switch: %v", err)
	}
	for _, m := range f.history(chat.ID, bob) {
		if m.Content != nil && *m.Content == "hello Anna" {
			t.Fatalf("the plain import became visible: %+v", m)
		}
	}
}

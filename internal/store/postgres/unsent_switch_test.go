package postgres

import (
	"context"
	"testing"
)

func TestUnsentSendsDoNotOutliveASwitch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	alice, bob, carol := mustUser(t, s, "alice_unsent_sw"), mustUser(t, s, "bob_unsent_sw"), mustUser(t, s, "carol_unsent_sw")
	text := "kept"
	keep := func(chatID int64, temp string) {
		t.Helper()
		if err := s.Unsent().Save(ctx, UnsentMessage{UserID: alice.ID, ChatID: chatID, ClientTempID: temp, Type: "text", Content: &text, ErrorCode: "rate_limited"}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(chatID int64) int {
		t.Helper()
		kept, err := s.Unsent().List(ctx, alice.ID, chatID)
		if err != nil {
			t.Fatal(err)
		}
		return len(kept)
	}

	direct, _, err := s.Chats().CreateDirect(ctx, alice.ID, bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	keep(direct.ID, "before")
	if count(direct.ID) != 1 {
		t.Fatal("a plain chat kept nothing")
	}
	if _, _, err := s.Chats().Encrypt(ctx, direct.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(direct.ID); n != 0 {
		t.Fatalf("%d plain sends kept after the direct chat switched", n)
	}
	keep(direct.ID, "after")
	if n := count(direct.ID); n != 0 {
		t.Fatalf("%d plain sends kept in an encrypted chat", n)
	}

	group, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: alice.ID, Name: "Unsent", MemberIDs: []int64{carol.ID}})
	if err != nil {
		t.Fatal(err)
	}
	keep(group.ID, "before")
	makeE2EEReady(t, s, alice.ID)
	if _, _, _, err := s.Chats().EncryptGroupAs(ctx, group.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(group.ID); n != 0 {
		t.Fatalf("%d plain sends kept after the group switched", n)
	}
	if _, _, err := s.Chats().DisableEncryptionAs(ctx, group.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	keep(group.ID, "off")
	if count(group.ID) != 1 {
		t.Fatal("a group switched off again kept nothing")
	}
}

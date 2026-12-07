package postgres

import (
	"context"
	"testing"
)

func TestAttachmentLinkedOutsideChatIgnoresMembership(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	alice, bob, carol := mustUser(t, s, "alice_outside"), mustUser(t, s, "bob_outside"), mustUser(t, s, "carol_outside")
	left, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: bob.ID, Name: "Left", MemberIDs: []int64{alice.ID}})
	if err != nil {
		t.Fatal(err)
	}
	direct, _, err := s.Chats().CreateDirect(ctx, alice.ID, carol.ID)
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.Attachments().Create(ctx, NewAttachment{UploaderID: &alice.ID, Purpose: PurposeMessage, Kind: "file", StorageKey: "test/outside", MimeType: "application/octet-stream", Size: 1, Encrypted: true})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := s.Attachments().LinkedOutsideChat(ctx, a.ID, direct.ID); err != nil || out {
		t.Fatalf("unlinked upload: %v %v", out, err)
	}
	if err := s.Attachments().Link(ctx, a.ID, left.ID, 1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `DELETE FROM participants WHERE chat_id = $1 AND user_id = $2`, left.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	if out, err := s.Attachments().LinkedOutsideChat(ctx, a.ID, direct.ID); err != nil || !out {
		t.Fatalf("linked in a chat the sender left: %v %v", out, err)
	}
	if out, err := s.Attachments().LinkedOutsideChat(ctx, a.ID, left.ID); err != nil || out {
		t.Fatalf("linked only in this chat: %v %v", out, err)
	}
}

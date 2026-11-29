package postgres

import (
	"context"
	"errors"
	"testing"
)

func TestChannelModeIsStored(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	owner := mustUser(t, s, "owner")
	ch, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "News", Mode: ModeChannel})
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "Team"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Chats().Get(ctx, ch.ID); err != nil || !got.IsChannel() {
		t.Fatalf("channel read back as %q (%v)", got.GroupMode, err)
	}
	if got, err := s.Chats().Get(ctx, g.ID); err != nil || got.GroupMode != ModeGroup {
		t.Fatalf("group read back as %q (%v)", got.GroupMode, err)
	}
	other := mustUser(t, s, "other")
	direct, _, err := s.Chats().CreateDirect(ctx, owner.ID, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `UPDATE chats SET group_mode = 'channel' WHERE id = $1`, direct.ID); err == nil {
		t.Fatal("a direct chat became a channel")
	}
}

func TestGroupHoldsAtMostMaxGroupMembers(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	owner := mustUser(t, s, "owner")
	g, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "Crowd", Mode: ModeChannel})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `INSERT INTO users (username, display_name, password_hash)
		SELECT 'bulk' || g, 'Bulk', 'x' FROM generate_series(1, $1::int) g`, MaxGroupMembers-1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `INSERT INTO participants (chat_id, user_id)
		SELECT $1, id FROM users WHERE username LIKE 'bulk%'`, g.ID); err != nil {
		t.Fatal(err)
	}
	late := mustUser(t, s, "late")
	if err := s.Chats().AddMemberAs(ctx, g.ID, owner.ID, late.ID); !errors.Is(err, ErrGroupFull) || !errors.Is(err, ErrLimit) {
		t.Fatalf("add to a full group: %v", err)
	}
	name := "crowd_news"
	if _, err := s.Sharing().SetPublicNameAs(ctx, g.ID, owner.ID, &name); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Sharing().JoinPublic(ctx, late.ID, name); !errors.Is(err, ErrGroupFull) {
		t.Fatalf("join a full group: %v", err)
	}
	member, err := s.Users().GetByUsername(ctx, "bulk1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Chats().AddMemberAs(ctx, g.ID, owner.ID, member.ID); !errors.Is(err, ErrAlreadyParticipant) {
		t.Fatalf("add a member again to a full group: %v", err)
	}
	if err := s.Chats().RemoveMemberAs(ctx, g.ID, member.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	if _, joined, err := s.Sharing().JoinPublic(ctx, late.ID, name); err != nil || !joined {
		t.Fatalf("join after a member left: joined=%v err=%v", joined, err)
	}
}

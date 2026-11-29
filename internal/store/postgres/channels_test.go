package postgres

import (
	"context"
	"errors"
	"testing"
	"time"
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

func TestChannelReactionCountsFollowReactionsAndDeletedAccounts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	owner, bob, carol := mustUser(t, s, "owner"), mustUser(t, s, "bob"), mustUser(t, s, "carol")
	ch, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "News", Mode: ModeChannel, MemberIDs: []int64{bob.ID, carol.ID}})
	if err != nil {
		t.Fatal(err)
	}
	stats := s.ChannelStats()
	now := time.Now()
	for _, r := range []struct {
		user  int64
		emoji string
		new   bool
	}{{bob.ID, "👍", true}, {bob.ID, "👍", false}, {carol.ID, "👍", true}, {carol.ID, "🔥", true}} {
		added, err := stats.AddReaction(ctx, ch.ID, 7, r.user, r.emoji, now)
		if err != nil || added != r.new {
			t.Fatalf("add %s by %d: added=%v err=%v", r.emoji, r.user, added, err)
		}
	}
	count := func() map[string]int {
		t.Helper()
		got, err := stats.Stats(ctx, ch.ID, []int64{7})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int{}
		for _, rc := range got[7].Reactions {
			out[rc.Emoji] = rc.Count
		}
		return out
	}
	if c := count(); c["👍"] != 2 || c["🔥"] != 1 {
		t.Fatalf("counts: %v", c)
	}
	if removed, err := stats.RemoveReaction(ctx, ch.ID, 7, carol.ID, "🔥"); err != nil || !removed {
		t.Fatalf("remove: %v %v", removed, err)
	}
	if removed, err := stats.RemoveReaction(ctx, ch.ID, 7, carol.ID, "🔥"); err != nil || removed {
		t.Fatalf("remove twice: %v %v", removed, err)
	}
	if _, err := s.Pool().Exec(ctx, `DELETE FROM users WHERE id = $1`, carol.ID); err != nil {
		t.Fatal(err)
	}
	if c := count(); c["👍"] != 1 || len(c) != 1 {
		t.Fatalf("counts after carol's account is gone: %v", c)
	}
	own, err := stats.OwnReactions(ctx, ch.ID, bob.ID, []int64{7, 8})
	if err != nil || len(own[7]) != 1 || own[7][0].Emoji != "👍" || len(own[8]) != 0 {
		t.Fatalf("own: %v %v", own, err)
	}
}

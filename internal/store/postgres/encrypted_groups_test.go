package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"
)

func makeE2EEReady(t *testing.T, s *Store, userID int64) {
	t.Helper()
	ctx := context.Background()
	keys := []E2EECrossSigningKey{
		{UserID: userID, Usage: "master", PublicKey: "master-" + strconv.FormatInt(userID, 10), JSON: json.RawMessage(`{}`)},
		{UserID: userID, Usage: "self_signing", PublicKey: "master-" + strconv.FormatInt(userID, 10) + "-ss", JSON: json.RawMessage(`{}`)},
	}
	if err := s.E2EE().ReplaceCrossSigningKeys(ctx, userID, keys, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.E2EE().CreateBackup(ctx, userID, "m.megolm_backup.v1.curve25519-aes-sha2", json.RawMessage(`{"public_key":"pk"}`), nil); err != nil {
		t.Fatal(err)
	}
}

func bulkMembers(t *testing.T, s *Store, chatID int64, prefix string, n int) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.Pool().Exec(ctx, `INSERT INTO users (username, display_name, password_hash)
		SELECT $1 || g, 'Bulk', 'x' FROM generate_series(1, $2::int) g`, prefix, n); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `INSERT INTO participants (chat_id, user_id)
		SELECT $1, id FROM users WHERE username LIKE $2 || '%'`, chatID, prefix); err != nil {
		t.Fatal(err)
	}
}

func TestEncryptGroupRulesAndHistoryRequests(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	owner, admin, bob, carol := mustUser(t, s, "owner"), mustUser(t, s, "admin"), mustUser(t, s, "bob"), mustUser(t, s, "carol")
	g, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "Team", MemberIDs: []int64{admin.ID, bob.ID, carol.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Chats().SetRoleAs(ctx, g.ID, owner.ID, admin.ID, RoleAdmin); err != nil {
		t.Fatal(err)
	}
	chats := s.Chats()

	if _, _, _, err := chats.EncryptGroupAs(ctx, g.ID, admin.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("admin switches: %v", err)
	}
	if _, _, _, err := chats.EncryptGroupAs(ctx, g.ID, owner.ID); !errors.Is(err, ErrE2EENotReady) {
		t.Fatalf("owner not ready: %v", err)
	}
	makeE2EEReady(t, s, owner.ID)
	makeE2EEReady(t, s, admin.ID)
	makeE2EEReady(t, s, carol.ID)
	name := "team_public"
	if _, err := s.Sharing().SetPublicNameAs(ctx, g.ID, owner.ID, &name); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := chats.EncryptGroupAs(ctx, g.ID, owner.ID); !errors.Is(err, ErrChatPublic) {
		t.Fatalf("public group: %v", err)
	}
	if _, err := s.Sharing().SetPublicNameAs(ctx, g.ID, owner.ID, nil); err != nil {
		t.Fatal(err)
	}
	pv, err := chats.EncryptionPreview(ctx, g.ID)
	if err != nil || pv.Members != 4 || pv.NotReady != 1 {
		t.Fatalf("preview = %+v, %v", pv, err)
	}

	chat, switched, notReady, err := chats.EncryptGroupAs(ctx, g.ID, owner.ID)
	if err != nil || !switched || !chat.Encrypted() || !slices.Equal(notReady, []int64{bob.ID}) {
		t.Fatalf("switch: %+v %v %v %v", chat, switched, notReady, err)
	}
	if _, switched, _, err := chats.EncryptGroupAs(ctx, g.ID, owner.ID); err != nil || switched {
		t.Fatalf("second switch: %v %v", switched, err)
	}
	if p, err := chats.Participant(ctx, g.ID, bob.ID); err != nil || !p.HistoryPending {
		t.Fatalf("bob pending: %+v %v", p, err)
	}
	if p, err := chats.Participant(ctx, g.ID, carol.ID); err != nil || p.HistoryPending {
		t.Fatalf("carol pending: %+v %v", p, err)
	}
	if _, err := s.Sharing().SetPublicNameAs(ctx, g.ID, owner.ID, &name); !errors.Is(err, ErrChatEncrypted) {
		t.Fatalf("public name on an encrypted group: %v", err)
	}
	if _, err := s.Pool().Exec(ctx, `UPDATE chats SET public_name = 'sneaky' WHERE id = $1`, g.ID); err == nil {
		t.Fatal("an encrypted group got a public name")
	}

	if ids, err := chats.HistoryRequests(ctx, g.ID); err != nil || len(ids) != 0 {
		t.Fatalf("requests before bob is ready: %v %v", ids, err)
	}
	if err := chats.HistoryDoneAs(ctx, g.ID, admin.ID, bob.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("done before bob is ready: %v", err)
	}
	makeE2EEReady(t, s, bob.ID)
	if ids, err := chats.HistoryRequests(ctx, g.ID); err != nil || !slices.Equal(ids, []int64{bob.ID}) {
		t.Fatalf("requests: %v %v", ids, err)
	}
	if ids, err := chats.HistoryPendingChats(ctx, bob.ID); err != nil || !slices.Equal(ids, []int64{g.ID}) {
		t.Fatalf("pending chats: %v %v", ids, err)
	}
	managers, err := chats.ReadyManagers(ctx, g.ID)
	slices.Sort(managers)
	if want := []int64{owner.ID, admin.ID}; err != nil || !slices.Equal(managers, sortedCopy(want)) {
		t.Fatalf("managers = %v %v", managers, err)
	}
	if err := chats.HistoryDoneAs(ctx, g.ID, carol.ID, bob.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member answers: %v", err)
	}
	if err := chats.HistoryDoneAs(ctx, g.ID, admin.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	var doneBy *int64
	var doneAt *time.Time
	if err := s.Pool().QueryRow(ctx, `SELECT history_done_by, history_done_at FROM participants WHERE chat_id = $1 AND user_id = $2`, g.ID, bob.ID).Scan(&doneBy, &doneAt); err != nil {
		t.Fatal(err)
	}
	if doneBy == nil || *doneBy != admin.ID || doneAt == nil || time.Since(*doneAt) > time.Minute {
		t.Fatalf("done recorded as %v at %v, want admin %d now", doneBy, doneAt, admin.ID)
	}
	if err := chats.HistoryDoneAs(ctx, g.ID, admin.ID, bob.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("second done: %v", err)
	}

	if _, _, err := chats.DisableEncryptionAs(ctx, g.ID, admin.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("admin switches off: %v", err)
	}
	off, switched, err := chats.DisableEncryptionAs(ctx, g.ID, owner.ID)
	if err != nil || !switched || off.EncryptedUntil == nil || off.Encrypted() {
		t.Fatalf("switch off: %+v %v %v", off, switched, err)
	}
	if _, switched, err := chats.DisableEncryptionAs(ctx, g.ID, owner.ID); err != nil || switched {
		t.Fatalf("second switch off: %v %v", switched, err)
	}
	if _, _, _, err := chats.EncryptGroupAs(ctx, g.ID, owner.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("switch on again: %v", err)
	}
	if _, err := s.Sharing().SetPublicNameAs(ctx, g.ID, owner.ID, &name); err != nil {
		t.Fatalf("public name after switch-off: %v", err)
	}

	plain, err := chats.CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "Plain"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := chats.DisableEncryptionAs(ctx, plain.ID, owner.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("switch off a plain group: %v", err)
	}
	if err := chats.SetHistoryForLinkJoinsAs(ctx, plain.ID, admin.ID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outsider sets history_for_link_joins: %v", err)
	}
	if err := chats.SetHistoryForLinkJoinsAs(ctx, g.ID, admin.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, err := chats.Get(ctx, g.ID); err != nil || !got.HistoryForLinkJoins {
		t.Fatalf("history_for_link_joins: %+v %v", got, err)
	}
}

func sortedCopy(ids []int64) []int64 {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

func TestEncryptedGroupCapAndReadiness(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	owner, ready, late, unready := mustUser(t, s, "owner"), mustUser(t, s, "ready"), mustUser(t, s, "late"), mustUser(t, s, "unready")
	for _, u := range []User{owner, ready, late} {
		makeE2EEReady(t, s, u.ID)
	}
	g, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "Secret", Encrypted: true})
	if err != nil {
		t.Fatal(err)
	}
	if !g.Encrypted() || g.EncryptedSince == nil {
		t.Fatalf("created group: %+v", g)
	}
	if err := s.Chats().AddMemberAs(ctx, g.ID, owner.ID, unready.ID); !errors.Is(err, ErrE2EENotReady) {
		t.Fatalf("add a user without setup: %v", err)
	}
	if err := s.Chats().AddMemberAs(ctx, g.ID, owner.ID, ready.ID); err != nil {
		t.Fatal(err)
	}
	bulkMembers(t, s, g.ID, "crowd", MaxEncryptedGroupMembers-2)
	if err := s.Chats().AddMemberAs(ctx, g.ID, owner.ID, late.ID); !errors.Is(err, ErrGroupFull) {
		t.Fatalf("add to a full encrypted group: %v", err)
	}
	if _, _, err := s.Chats().DisableEncryptionAs(ctx, g.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Chats().AddMemberAs(ctx, g.ID, owner.ID, late.ID); err != nil {
		t.Fatalf("add after switch-off: %v", err)
	}
	if err := s.Chats().AddMemberAs(ctx, g.ID, owner.ID, unready.ID); err != nil {
		t.Fatalf("add a user without setup after switch-off: %v", err)
	}

	big, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "Big"})
	if err != nil {
		t.Fatal(err)
	}
	bulkMembers(t, s, big.ID, "huge", MaxEncryptedGroupMembers)
	if _, _, _, err := s.Chats().EncryptGroupAs(ctx, big.ID, owner.ID); !errors.Is(err, ErrGroupFull) {
		t.Fatalf("switch a group over the cap: %v", err)
	}

	channel, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "News", Mode: ModeChannel})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.Chats().EncryptGroupAs(ctx, channel.ID, owner.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("switch a channel: %v", err)
	}
	if _, err := s.Pool().Exec(ctx, `UPDATE chats SET encrypted_since = now() WHERE id = $1`, channel.ID); err == nil {
		t.Fatal("a channel became encrypted")
	}
	if _, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "Bad", Mode: ModeChannel, Encrypted: true}); err == nil {
		t.Fatal("an encrypted channel was created")
	}
}

func TestPublicJoinNeverReachesAnEncryptedGroup(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	owner, bob := mustUser(t, s, "owner"), mustUser(t, s, "bob")
	makeE2EEReady(t, s, owner.ID)
	makeE2EEReady(t, s, bob.ID)
	g, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "Team"})
	if err != nil {
		t.Fatal(err)
	}
	name := "team_name"
	if _, err := s.Sharing().SetPublicNameAs(ctx, g.ID, owner.ID, &name); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `ALTER TABLE chats DROP CONSTRAINT chats_encrypted_private`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `UPDATE chats SET encrypted_since = now() WHERE id = $1`, g.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Sharing().JoinPublic(ctx, bob.ID, name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("public join into an encrypted group: %v", err)
	}
}

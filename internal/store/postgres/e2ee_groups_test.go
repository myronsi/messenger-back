package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestE2EEReachThroughEncryptedGroups(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	names := []string{"owner", "anna", "boris", "blocker", "blocked", "plain", "subscriber", "switched"}
	u := map[string]int64{}
	for _, n := range names {
		u[n] = mustUser(t, s, n).ID
		makeE2EEReady(t, s, u[n])
	}
	chats := s.Chats()
	secret, err := chats.CreateGroup(ctx, NewGroup{OwnerID: u["owner"], Name: "Secret", Encrypted: true,
		MemberIDs: []int64{u["anna"], u["boris"], u["blocker"], u["blocked"]}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chats.CreateGroup(ctx, NewGroup{OwnerID: u["owner"], Name: "Plain", MemberIDs: []int64{u["plain"]}}); err != nil {
		t.Fatal(err)
	}
	if _, err := chats.CreateGroup(ctx, NewGroup{OwnerID: u["owner"], Name: "News", Mode: ModeChannel, MemberIDs: []int64{u["subscriber"]}}); err != nil {
		t.Fatal(err)
	}
	off, err := chats.CreateGroup(ctx, NewGroup{OwnerID: u["owner"], Name: "Was secret", Encrypted: true, MemberIDs: []int64{u["switched"]}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := chats.DisableEncryptionAs(ctx, off.ID, u["owner"]); err != nil {
		t.Fatal(err)
	}
	if err := s.Social().Block(ctx, u["blocker"], u["owner"]); err != nil {
		t.Fatal(err)
	}
	if err := s.Social().Block(ctx, u["owner"], u["blocked"]); err != nil {
		t.Fatal(err)
	}
	repo := s.E2EE()
	others := make([]int64, 0, len(names)-1)
	for _, n := range names[1:] {
		others = append(others, u[n])
	}
	want := []int64{u["anna"], u["boris"]}
	slices.Sort(want)

	peers, err := repo.Peers(ctx, u["owner"], others)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for id, ok := range peers {
		if ok {
			got = append(got, id)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("peers = %v, want anna and boris %v", got, want)
	}
	all, err := repo.PeersOfUser(ctx, u["owner"])
	if err != nil || !slices.Equal(all, want) {
		t.Fatalf("peers of owner = %v %v, want %v", all, err, want)
	}
	for _, n := range []string{"blocker", "blocked"} {
		if p, err := repo.Peers(ctx, u[n], []int64{u["owner"]}); err != nil || p[u["owner"]] {
			t.Fatalf("%s sees the owner: %v %v", n, p, err)
		}
	}

	devOwner := e2eeDevice(t, s, u["owner"], 0)
	start, err := repo.Sync(ctx, E2EESyncRequest{SessionID: devOwner, UserID: u["owner"], MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names[1:] {
		e2eeDevice(t, s, u[n], 0)
	}
	res, err := repo.Sync(ctx, E2EESyncRequest{SessionID: devOwner, UserID: u["owner"], HasSince: true, DeviceListFrom: start.DeviceListPosition, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.ChangedUsers, want) {
		t.Fatalf("changed = %v, want %v", res.ChangedUsers, want)
	}

	if err := chats.RemoveMember(ctx, secret.ID, u["boris"]); err != nil {
		t.Fatal(err)
	}
	if p, err := repo.Peers(ctx, u["owner"], []int64{u["boris"]}); err != nil || p[u["boris"]] {
		t.Fatalf("removed member still a peer: %v %v", p, err)
	}
	e2eeDevice(t, s, u["boris"], 0)
	e2eeDevice(t, s, u["anna"], 0)
	after, err := repo.Sync(ctx, E2EESyncRequest{SessionID: devOwner, UserID: u["owner"], HasSince: true, DeviceListFrom: res.DeviceListPosition, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(after.ChangedUsers, []int64{u["anna"]}) {
		t.Fatalf("changed after removal = %v, want anna only", after.ChangedUsers)
	}
}

func TestE2EEInboxTakesTenThousandEntries(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a := mustUser(t, s, "anna")
	from, to := e2eeDevice(t, s, a.ID, 0), e2eeDevice(t, s, a.ID, 0)
	const entries = 10_000
	batch := E2EEToDeviceBatch{
		SenderUserID: a.ID, SenderSessionID: from, TxnID: "fill", EventType: "m.room_key",
		MaxEntries: entries, MaxBytes: 64 << 20, MaxFromPeer: 200,
	}
	for i := range entries {
		batch.Messages = append(batch.Messages, E2EEToDeviceMessage{SessionID: to, Content: json.RawMessage(fmt.Sprintf(`{"n":%d}`, i))})
	}
	delivered, _, err := s.E2EE().SendToDevice(ctx, batch)
	if err != nil || len(delivered) != entries {
		t.Fatalf("filled %d of %d: %v", len(delivered), entries, err)
	}
	batch.TxnID = "over"
	batch.Messages = batch.Messages[:1]
	if delivered, _, err = s.E2EE().SendToDevice(ctx, batch); err != nil || len(delivered) != 0 {
		t.Fatalf("over the cap: delivered=%v err=%v", delivered, err)
	}
}

func sqlcQuery(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("sqlcdb", "e2ee.sql.go"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)const " + name + " = `(.*?)`").FindSubmatch(src)
	if m == nil {
		t.Fatalf("query %s not found", name)
	}
	return string(m[1])
}

func TestE2EEPeerQueriesUseParticipantIndexes(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	owner := mustUser(t, s, "owner")
	makeE2EEReady(t, s, owner.ID)
	g, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: owner.ID, Name: "Big secret", Encrypted: true})
	if err != nil {
		t.Fatal(err)
	}
	bulkMembers(t, s, g.ID, "member", 999)
	if _, err := s.Pool().Exec(ctx, `
		WITH c AS (
			INSERT INTO chats (type, name) SELECT 'group', 'noise ' || g FROM generate_series(1, 200) g RETURNING id
		)
		INSERT INTO participants (chat_id, user_id)
		SELECT c.id, u.id FROM c JOIN LATERAL (SELECT id FROM users WHERE username LIKE 'member%' ORDER BY random() LIMIT 50) u ON true`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `ANALYZE`); err != nil {
		t.Fatal(err)
	}
	var member int64
	if err := s.Pool().QueryRow(ctx, `SELECT id FROM users WHERE username = 'member1'`).Scan(&member); err != nil {
		t.Fatal(err)
	}
	ids := []int64{member, owner.ID}
	var report strings.Builder
	for _, q := range []struct {
		name string
		args []any
	}{
		{"changedE2EEDeviceListUsers", []any{owner.ID, int64(0), int64(1 << 40)}},
		{"e2EEPeers", []any{owner.ID, ids}},
		{"listE2EEPeersOfUser", []any{owner.ID}},
	} {
		rows, err := s.Pool().Query(ctx, "EXPLAIN "+sqlcQuery(t, q.name), q.args...)
		if err != nil {
			t.Fatalf("%s: %v", q.name, err)
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatalf("%s: %v", q.name, err)
		}
		plan := strings.Join(lines, "\n")
		if strings.Contains(plan, "Seq Scan on participants") {
			t.Errorf("%s scans participants sequentially:\n%s", q.name, plan)
		}
		fmt.Fprintf(&report, "## %s\n%s\n\n", q.name, plan)
	}
	if out := os.Getenv("E2EE_EXPLAIN_OUT"); out != "" {
		if err := os.WriteFile(out, []byte(report.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKeyBundleRows(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mustUser(t, s, "anna"), mustUser(t, s, "boris")
	makeE2EEReady(t, s, a.ID)
	makeE2EEReady(t, s, b.ID)
	g, err := s.Chats().CreateGroup(ctx, NewGroup{OwnerID: a.ID, Name: "Secret", Encrypted: true, MemberIDs: []int64{b.ID}})
	if err != nil {
		t.Fatal(err)
	}
	bundle := func(chatID *int64, encrypted bool) (Attachment, error) {
		return s.Attachments().Create(ctx, NewAttachment{UploaderID: &a.ID, ChatID: chatID, RecipientID: &b.ID, Purpose: "key_bundle", Kind: "file",
			StorageKey: "attachments/" + uuid.NewString(), MimeType: "application/octet-stream", Size: 10, Encrypted: encrypted})
	}
	if _, err := bundle(nil, true); err == nil {
		t.Fatal("a bundle without a group was stored")
	}
	if _, err := bundle(&g.ID, false); err == nil {
		t.Fatal("a plain bundle was stored")
	}
	if _, err := s.Attachments().Create(ctx, NewAttachment{UploaderID: &a.ID, RecipientID: &b.ID, Purpose: "message", Kind: "file",
		StorageKey: "attachments/" + uuid.NewString(), MimeType: "application/octet-stream", Size: 10}); err == nil {
		t.Fatal("a message with a recipient was stored")
	}
	kept, err := bundle(&g.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if kept.RecipientID == nil || *kept.RecipientID != b.ID {
		t.Fatalf("recipient = %v", kept.RecipientID)
	}
	unused, err := s.Attachments().Unreferenced(ctx, time.Now().Add(time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range unused {
		if u.ID == kept.ID {
			t.Fatal("a bundle counts as an unused upload")
		}
	}
	if ids, err := s.Attachments().ExpiredKeyBundles(ctx, time.Now().Add(-time.Hour), 100); err != nil || len(ids) != 0 {
		t.Fatalf("expired before its time: %v %v", ids, err)
	}
	if ids, err := s.Attachments().ExpiredKeyBundles(ctx, time.Now().Add(time.Hour), 100); err != nil || !slices.Equal(ids, []uuid.UUID{kept.ID}) {
		t.Fatalf("expired after its time: %v %v", ids, err)
	}

	dbURL := newDatabase(t)
	if err := migrate(t, dbURL, ".up.sql"); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `
		WITH u AS (INSERT INTO users (username, display_name, password_hash) VALUES ('downuser1', 'X', 'h'), ('downuser2', 'Y', 'h') RETURNING id),
		     c AS (INSERT INTO chats (type, name, encrypted_since) VALUES ('group', 'G', now()) RETURNING id)
		INSERT INTO attachments (uploader_id, recipient_id, chat_id, storage_key, mime_type, size, purpose, kind, filename, encrypted)
		SELECT (SELECT min(id) FROM u), (SELECT max(id) FROM u), c.id, 'attachments/k', 'application/octet-stream', 1, 'key_bundle', 'file', '', true FROM c`); err != nil {
		t.Fatal(err)
	}
	down := filepath.Join(migrationsDir, "000078_key_bundles.down.sql")
	if err := applyFiles(ctx, conn, []string{down}); err == nil || !strings.Contains(err.Error(), "key bundles") {
		t.Fatalf("down migration with bundles: %v", err)
	}
	if _, err := conn.Exec(ctx, `DELETE FROM attachments WHERE purpose = 'key_bundle'`); err != nil {
		t.Fatal(err)
	}
	if err := applyFiles(ctx, conn, []string{down}); err != nil {
		t.Fatalf("down migration without bundles: %v", err)
	}
}

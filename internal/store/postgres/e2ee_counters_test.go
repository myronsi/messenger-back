package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func assertInboxCountersExact(t *testing.T, s *Store) {
	t.Helper()
	var wrong []string
	rows, err := s.Pool().Query(context.Background(), `SELECT d.session_id::text, d.to_device_entries, d.to_device_bytes, COALESCE(u.entries, 0), COALESCE(u.bytes, 0)
		FROM e2ee_devices d
		LEFT JOIN (SELECT session_id, count(*)::INT AS entries, sum(size_bytes)::BIGINT AS bytes FROM e2ee_to_device GROUP BY session_id) u
		ON u.session_id = d.session_id
		WHERE d.to_device_entries <> COALESCE(u.entries, 0) OR d.to_device_bytes <> COALESCE(u.bytes, 0)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var entries, wantEntries int32
		var bytes, wantBytes int64
		if err := rows.Scan(&id, &entries, &bytes, &wantEntries, &wantBytes); err != nil {
			t.Fatal(err)
		}
		wrong = append(wrong, fmt.Sprintf("%s: %d/%d entries, %d/%d bytes", id, entries, wantEntries, bytes, wantBytes))
	}
	if len(wrong) > 0 {
		t.Fatalf("counters differ from a fresh count: %v", wrong)
	}
}

func TestE2EEInboxCountersStayExact(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo := s.E2EE()
	anna, boris, clara := mustUser(t, s, "cnt_anna"), mustUser(t, s, "cnt_boris"), mustUser(t, s, "cnt_clara")
	annaDev := e2eeDevice(t, s, anna.ID, 0)
	borisPhone, borisLaptop, borisTablet := e2eeDevice(t, s, boris.ID, 0), e2eeDevice(t, s, boris.ID, 0), e2eeDevice(t, s, boris.ID, 0)
	claraDev := e2eeDevice(t, s, clara.ID, 0)
	send := func(txn string, from int64, fromDev uuid.UUID, size int, to ...uuid.UUID) {
		t.Helper()
		batch := E2EEToDeviceBatch{SenderUserID: from, SenderSessionID: fromDev, TxnID: txn, EventType: "m.room.encrypted", MaxEntries: 100, MaxBytes: 1 << 20, MaxFromPeer: 100}
		content := json.RawMessage(fmt.Sprintf(`{"ciphertext":%q}`, strings.Repeat("x", size)))
		for _, d := range to {
			batch.Messages = append(batch.Messages, E2EEToDeviceMessage{SessionID: d, Content: content})
		}
		if delivered, _, err := repo.SendToDevice(ctx, batch); err != nil || len(delivered) != len(to) {
			t.Fatalf("send %s: %v %v", txn, delivered, err)
		}
	}

	send("a1", anna.ID, annaDev, 10, borisPhone, borisLaptop, borisTablet, claraDev)
	send("a2", anna.ID, annaDev, 300, borisPhone, borisTablet)
	send("c1", clara.ID, claraDev, 50, annaDev, borisPhone, borisTablet)
	assertInboxCountersExact(t, s)

	if _, err := repo.Sync(ctx, E2EESyncRequest{SessionID: borisPhone, UserID: boris.ID, HasSince: true, ToDeviceSince: 2, MaxEvents: 10}); err != nil {
		t.Fatal(err)
	}
	assertInboxCountersExact(t, s)

	if _, err := s.Pool().Exec(ctx, `UPDATE e2ee_to_device SET created_at = now() - interval '2 hours' WHERE session_id = $1 AND seq = 1`, borisTablet); err != nil {
		t.Fatal(err)
	}
	if purged, err := repo.Purge(ctx, time.Now().Add(-time.Hour), time.Time{}, time.Time{}); err != nil || purged.ToDevice != 1 {
		t.Fatalf("age purge: %+v %v", purged, err)
	}
	assertInboxCountersExact(t, s)

	if _, err := repo.DeleteDevices(ctx, []uuid.UUID{borisLaptop}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(ctx, `UPDATE user_sessions SET revoked_at = now() WHERE id = $1`, borisPhone); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Purge(ctx, time.Time{}, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	assertInboxCountersExact(t, s)

	if _, err := s.Users().DeleteAccount(ctx, clara.ID); err != nil {
		t.Fatal(err)
	}
	assertInboxCountersExact(t, s)
	var annaEntries, tabletEntries int
	_ = s.Pool().QueryRow(ctx, `SELECT to_device_entries FROM e2ee_devices WHERE session_id = $1`, annaDev).Scan(&annaEntries)
	_ = s.Pool().QueryRow(ctx, `SELECT to_device_entries FROM e2ee_devices WHERE session_id = $1`, borisTablet).Scan(&tabletEntries)
	if annaEntries != 0 || tabletEntries != 1 {
		t.Fatalf("after the sender's account went: anna %d, tablet %d", annaEntries, tabletEntries)
	}
}

func TestE2EEInboxCountersUnderConcurrentSendsAcksAndPurges(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo := s.E2EE()
	crowd := mustUser(t, s, "cnt_crowd")
	devices := bulkE2EEDevices(t, s, crowd.ID, 60)
	type sender struct {
		id  int64
		dev uuid.UUID
	}
	senders := make([]sender, 8)
	for i := range senders {
		u := mustUser(t, s, fmt.Sprintf("cnt_sender%d", i))
		senders[i] = sender{u.ID, e2eeDevice(t, s, u.ID, 0)}
	}
	fillE2EEInboxes(t, s, senders[0].id, senders[0].dev, devices, 40)
	if _, err := s.Pool().Exec(ctx, `UPDATE e2ee_to_device SET created_at = now() - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	assertInboxCountersExact(t, s)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i, snd := range senders {
		wg.Go(func() {
			for round := range 4 {
				targets := devices
				if i%2 == 1 {
					targets = append([]uuid.UUID{}, devices[30:]...)
					targets = append(targets, devices[:30]...)
				}
				batch := shareBatch(snd.id, snd.dev, fmt.Sprintf("r%d", round), targets)
				if _, _, err := repo.SendToDevice(ctx, batch); err != nil {
					errs <- fmt.Errorf("sender %d round %d: %w", i, round, err)
				}
			}
		})
	}
	for _, d := range devices[:10] {
		wg.Go(func() {
			for upto := int64(41); upto <= 52; upto += 3 {
				if _, err := repo.Sync(ctx, E2EESyncRequest{SessionID: d, UserID: crowd.ID, HasSince: true, ToDeviceSince: upto, MaxEvents: 5}); err != nil {
					errs <- fmt.Errorf("ack %s: %w", d, err)
				}
			}
		})
	}
	wg.Go(func() {
		for range 3 {
			if _, err := s.E2EE().Purge(ctx, time.Now().Add(-time.Hour), time.Time{}, time.Time{}); err != nil {
				errs <- fmt.Errorf("purge: %w", err)
			}
		}
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	var old int
	_ = s.Pool().QueryRow(ctx, `SELECT count(*) FROM e2ee_to_device WHERE created_at < now() - interval '1 hour'`).Scan(&old)
	if old != 0 {
		t.Fatalf("%d old entries left after the purges", old)
	}
	assertInboxCountersExact(t, s)
}

func TestE2EEInboxCountersMigrationBackfills(t *testing.T) {
	dbURL := newDatabase(t)
	if err := migrate(t, dbURL, ".up.sql"); err != nil {
		t.Fatal(err)
	}
	s, err := New(context.Background(), dbURL, Options{MaxConns: 4, QueryTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	ctx := context.Background()
	crowd, sharer := mustUser(t, s, "bf_crowd"), mustUser(t, s, "bf_sharer")
	devices := bulkE2EEDevices(t, s, crowd.ID, 5)
	sharerDevice := e2eeDevice(t, s, sharer.ID, 0)
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if err := applyFiles(ctx, conn, []string{filepath.Join(migrationsDir, "000085_e2ee_inbox_counters.down.sql")}); err != nil {
		t.Fatal(err)
	}
	fillE2EEInboxes(t, s, sharer.ID, sharerDevice, devices[:3], 7)
	if err := applyFiles(ctx, conn, []string{filepath.Join(migrationsDir, "000085_e2ee_inbox_counters.up.sql")}); err != nil {
		t.Fatal(err)
	}
	assertInboxCountersExact(t, s)
	var entries int
	if err := s.Pool().QueryRow(ctx, `SELECT to_device_entries FROM e2ee_devices WHERE session_id = $1`, devices[0]).Scan(&entries); err != nil || entries != 7 {
		t.Fatalf("backfilled %d entries, want 7: %v", entries, err)
	}
	if delivered, _, err := s.E2EE().SendToDevice(ctx, shareBatch(sharer.ID, sharerDevice, "after", devices)); err != nil || len(delivered) != 5 {
		t.Fatalf("send after the migration: %d %v", len(delivered), err)
	}
	assertInboxCountersExact(t, s)
}

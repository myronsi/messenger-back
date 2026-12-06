package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func fillE2EEInboxes(t testing.TB, s *Store, sender int64, senderSession uuid.UUID, sessions []uuid.UUID, perInbox int) {
	t.Helper()
	if _, err := s.Pool().Exec(context.Background(), `INSERT INTO e2ee_to_device (session_id, seq, sender_user_id, sender_session_id, event_type, content, size_bytes)
		SELECT d, n, $2, $3, 'm.room.encrypted', '{"ciphertext":"old"}'::jsonb, 1200
		FROM unnest($1::uuid[]) d, generate_series(1, $4::int) n`, sessions, sender, senderSession, perInbox); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool().Exec(context.Background(), `UPDATE e2ee_devices SET to_device_seq = $2 WHERE session_id = ANY($1::uuid[])`, sessions, perInbox); err != nil {
		t.Fatal(err)
	}
}

func shareBatch(sender int64, senderSession uuid.UUID, txn string, sessions []uuid.UUID) E2EEToDeviceBatch {
	b := E2EEToDeviceBatch{SenderUserID: sender, SenderSessionID: senderSession, TxnID: txn, EventType: "m.room.encrypted", MaxEntries: 10_000, MaxBytes: 64 << 20, MaxFromPeer: 200_000}
	content := json.RawMessage(fmt.Sprintf(`{"algorithm":"m.olm.v1.curve25519-aes-sha2","ciphertext":%q}`, string(slices.Repeat([]byte("x"), 1100))))
	for _, d := range sessions {
		b.Messages = append(b.Messages, E2EEToDeviceMessage{SessionID: d, Content: content})
	}
	return b
}

func TestE2EESendTimingsForLargeShares(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	crowd, sharer := mustUser(t, s, "send_crowd"), mustUser(t, s, "send_sharer")
	devices := bulkE2EEDevices(t, s, crowd.ID, 1500)
	sharerDevice := e2eeDevice(t, s, sharer.ID, 0)
	fillE2EEInboxes(t, s, sharer.ID, sharerDevice, devices, 300)
	group := devices[:250]
	repo := s.E2EE()
	run := func(name string, batches []E2EEToDeviceBatch) {
		t.Helper()
		took := make([]time.Duration, len(batches))
		var wg sync.WaitGroup
		for i, b := range batches {
			wg.Go(func() {
				t0 := time.Now()
				if delivered, _, err := repo.SendToDevice(ctx, b); err != nil || len(delivered) != len(b.Messages) {
					t.Errorf("%s %d: %d %v", name, i, len(delivered), err)
				}
				took[i] = time.Since(t0)
			})
		}
		wg.Wait()
		slices.Sort(took)
		t.Logf("%s: fastest %v, slowest %v", name, took[0], took[len(took)-1])
	}
	run("one send to 250 devices", []E2EEToDeviceBatch{shareBatch(sharer.ID, sharerDevice, "alone", group)})
	var disjoint, shared []E2EEToDeviceBatch
	for i := range 6 {
		disjoint = append(disjoint, shareBatch(sharer.ID, sharerDevice, fmt.Sprintf("disjoint-%d", i), devices[i*250:(i+1)*250]))
		other := mustUser(t, s, fmt.Sprintf("send_other%d", i))
		shared = append(shared, shareBatch(other.ID, e2eeDevice(t, s, other.ID, 0), fmt.Sprintf("shared-%d", i), group))
	}
	run("6 at once from one sender, disjoint devices", disjoint)
	run("6 senders at once to the same 250 devices", shared)
}

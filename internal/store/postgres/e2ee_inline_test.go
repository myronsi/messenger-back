package postgres

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
)

func TestE2EEOlmSizedEntriesStayInline(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	sender, crowd := mustUser(t, s, "inl_sender"), mustUser(t, s, "inl_crowd")
	senderDev := e2eeDevice(t, s, sender.ID, 0)
	devices := bulkE2EEDevices(t, s, crowd.ID, 20)
	batch := E2EEToDeviceBatch{SenderUserID: sender.ID, SenderSessionID: senderDev, TxnID: "inline", EventType: "m.room.encrypted",
		MaxEntries: 100, MaxBytes: 1 << 20, MaxFromPeer: 100}
	for _, d := range devices {
		body := make([]byte, 1650)
		if _, err := rand.Read(body); err != nil {
			t.Fatal(err)
		}
		content := json.RawMessage(fmt.Sprintf(`{"algorithm":"m.olm.v1.curve25519-aes-sha2","ciphertext":{"key":{"type":0,"body":%q}}}`,
			base64.RawStdEncoding.EncodeToString(body)))
		batch.Messages = append(batch.Messages, E2EEToDeviceMessage{SessionID: d, Content: content})
	}
	if delivered, _, err := s.E2EE().SendToDevice(ctx, batch); err != nil || len(delivered) != len(devices) {
		t.Fatalf("send: %v %v", delivered, err)
	}
	var smallest, toasted int64
	if err := s.Pool().QueryRow(ctx, `SELECT min(size_bytes) FROM e2ee_to_device`).Scan(&smallest); err != nil {
		t.Fatal(err)
	}
	if smallest < 2200 {
		t.Fatalf("entries of %d bytes are below the TOAST threshold and prove nothing", smallest)
	}
	if err := s.Pool().QueryRow(ctx, `SELECT pg_relation_size(reltoastrelid) FROM pg_class WHERE relname = 'e2ee_to_device'`).Scan(&toasted); err != nil {
		t.Fatal(err)
	}
	if toasted != 0 {
		t.Fatalf("olm-sized entries moved to TOAST storage: %d bytes", toasted)
	}
}

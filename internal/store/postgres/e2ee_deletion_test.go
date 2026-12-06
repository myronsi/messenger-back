package postgres

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestE2EEInboxGoesWithTheDeviceTheSessionAndTheAccount(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	repo := s.E2EE()
	anna, boris, clara := mustUser(t, s, "anna"), mustUser(t, s, "boris"), mustUser(t, s, "clara")
	annaDev := e2eeDevice(t, s, anna.ID, 0)
	borisPhone, borisLaptop := e2eeDevice(t, s, boris.ID, 0), e2eeDevice(t, s, boris.ID, 0)
	claraDev := e2eeDevice(t, s, clara.ID, 0)

	send := func(txn string, from int64, fromDev uuid.UUID, to ...uuid.UUID) {
		t.Helper()
		batch := E2EEToDeviceBatch{SenderUserID: from, SenderSessionID: fromDev, TxnID: txn, EventType: "m.room.encrypted", MaxEntries: 100, MaxBytes: 1 << 20, MaxFromPeer: 100}
		for _, d := range to {
			batch.Messages = append(batch.Messages, E2EEToDeviceMessage{SessionID: d, Content: json.RawMessage(`{"ciphertext":"x"}`)})
		}
		if delivered, _, err := repo.SendToDevice(ctx, batch); err != nil || len(delivered) != len(to) {
			t.Fatalf("send %s: %v %v", txn, delivered, err)
		}
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := s.Pool().QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	inbox := func(dev uuid.UUID) int {
		return count(`SELECT count(*) FROM e2ee_to_device WHERE session_id = $1`, dev)
	}

	send("a1", anna.ID, annaDev, borisPhone, borisLaptop, claraDev)
	send("c1", clara.ID, claraDev, annaDev, borisPhone)
	if inbox(borisPhone) != 2 || inbox(borisLaptop) != 1 || inbox(claraDev) != 1 || inbox(annaDev) != 1 {
		t.Fatalf("inboxes before: phone %d, laptop %d, clara %d, anna %d", inbox(borisPhone), inbox(borisLaptop), inbox(claraDev), inbox(annaDev))
	}

	if _, err := repo.DeleteDevices(ctx, []uuid.UUID{borisLaptop}); err != nil {
		t.Fatal(err)
	}
	if inbox(borisLaptop) != 0 || inbox(borisPhone) != 2 {
		t.Fatalf("after deleting the laptop: laptop %d, phone %d", inbox(borisLaptop), inbox(borisPhone))
	}

	if _, err := s.Pool().Exec(ctx, `UPDATE user_sessions SET revoked_at = now() WHERE id = $1`, borisPhone); err != nil {
		t.Fatal(err)
	}
	purged, err := repo.Purge(ctx, time.Time{}, time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(purged.Devices) != 1 || purged.Devices[0].SessionID != borisPhone || inbox(borisPhone) != 0 {
		t.Fatalf("after the purge of the ended session: %+v, phone inbox %d", purged.Devices, inbox(borisPhone))
	}

	if _, err := s.Users().DeleteAccount(ctx, clara.ID); err != nil {
		t.Fatal(err)
	}
	if inbox(claraDev) != 0 {
		t.Fatalf("deleted account's inbox: %d", inbox(claraDev))
	}
	if n := count(`SELECT count(*) FROM e2ee_to_device WHERE sender_user_id = $1`, clara.ID); n != 0 || inbox(annaDev) != 0 {
		t.Fatalf("messages sent by the deleted account: %d left, anna's inbox %d", n, inbox(annaDev))
	}
	if n := count(`SELECT count(*) FROM e2ee_to_device`); n != 0 {
		t.Fatalf("%d to-device entries left", n)
	}
}

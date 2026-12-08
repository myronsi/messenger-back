package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var accountDataLimits = E2EEAccountDataLimits{MaxTypes: 3, MaxBytes: 1 << 10}

func TestE2EEAccountDataQuota(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a := mustUser(t, s, "anna")
	repo := s.E2EE()
	for i := range 3 {
		if _, err := repo.SetAccountData(ctx, a.ID, fmt.Sprintf("m.secret_storage.key.k%d", i), json.RawMessage(`{"a":1}`), accountDataLimits, E2EEAccountDataCondition{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.SetAccountData(ctx, a.ID, "m.secret_storage.key.k3", json.RawMessage(`{"a":1}`), accountDataLimits, E2EEAccountDataCondition{}); !errors.Is(err, ErrLimit) {
		t.Fatalf("fourth type: err = %v, want ErrLimit", err)
	}
	if _, err := repo.SetAccountData(ctx, a.ID, "m.secret_storage.key.k0", json.RawMessage(`{"a":2}`), accountDataLimits, E2EEAccountDataCondition{}); err != nil {
		t.Fatalf("overwriting an existing type: %v", err)
	}
	big := json.RawMessage(fmt.Sprintf(`{"a":%q}`, strings.Repeat("x", 1020)))
	if _, err := repo.SetAccountData(ctx, a.ID, "m.secret_storage.key.k1", big, accountDataLimits, E2EEAccountDataCondition{}); !errors.Is(err, ErrLimit) {
		t.Fatalf("over the byte total: err = %v, want ErrLimit", err)
	}
}

func TestE2EEBackupKeysPages(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a := mustUser(t, s, "anna")
	repo := s.E2EE()
	v, err := repo.CreateBackup(ctx, a.ID, "alg", json.RawMessage(`{"public_key":"p"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var keys []E2EEBackupKey
	for i := range 5 {
		keys = append(keys, E2EEBackupKey{RoomID: fmt.Sprintf("!r%d", i%2), MegolmSessionID: fmt.Sprintf("s%d", i), SessionData: json.RawMessage(`{"c":1}`)})
	}
	if _, err = repo.PutBackupKeys(ctx, a.ID, v.Version, keys, 100, 1<<20); err != nil {
		t.Fatal(err)
	}
	again, err := repo.PutBackupKeys(ctx, a.ID, v.Version, keys, 5, 1<<20)
	if err != nil || again.Keys != 5 {
		t.Fatalf("uploading the same keys again must not count them twice: %+v %v", again, err)
	}
	var seen []string
	room, session := "", ""
	for range 10 {
		page, err := repo.BackupKeys(ctx, a.ID, v.Version, room, session, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range page.Keys {
			seen = append(seen, k.RoomID+"/"+k.MegolmSessionID)
		}
		if !page.More {
			break
		}
		last := page.Keys[len(page.Keys)-1]
		room, session = last.RoomID, last.MegolmSessionID
	}
	want := []string{"!r0/s0", "!r0/s2", "!r0/s4", "!r1/s1", "!r1/s3"}
	if !slices.Equal(seen, want) {
		t.Fatalf("pages = %v, want %v", seen, want)
	}
	other := mustUser(t, s, "boris")
	ov, err := repo.CreateBackup(ctx, other.ID, "alg", json.RawMessage(`{"public_key":"q"}`), nil)
	if err != nil || ov.Version != 1 {
		t.Fatalf("every user's backups count from 1: %+v %v", ov, err)
	}
}

func TestE2EEToDeviceCommitOrder(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mustUser(t, s, "anna"), mustUser(t, s, "boris")
	from, to := e2eeDevice(t, s, a.ID, 0), e2eeDevice(t, s, b.ID, 0)
	batch := func(txn string) E2EEToDeviceBatch {
		return E2EEToDeviceBatch{
			SenderUserID: a.ID, SenderSessionID: from, TxnID: txn, EventType: "m.room.encrypted",
			Messages:   []E2EEToDeviceMessage{{SessionID: to, Content: json.RawMessage(fmt.Sprintf(`{"txn":%q}`, txn))}},
			MaxEntries: 100, MaxBytes: 1 << 20,
		}
	}

	slow, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = slow.Rollback(ctx) }()
	if _, _, err = sendToDevice(ctx, s.q.WithTx(slow), batch("slow")); err != nil {
		t.Fatal(err)
	}
	fast := make(chan error, 1)
	go func() {
		_, _, err := s.E2EE().SendToDevice(ctx, batch("fast"))
		fast <- err
	}()
	select {
	case err := <-fast:
		t.Fatalf("a second sender committed while the first was still open: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	early, err := s.E2EE().Sync(ctx, E2EESyncRequest{SessionID: to, UserID: b.ID, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(early.Events) != 0 {
		t.Fatalf("events visible before any commit: %+v", early.Events)
	}
	if err = slow.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-fast; err != nil {
		t.Fatal(err)
	}
	res, err := s.E2EE().Sync(ctx, E2EESyncRequest{SessionID: to, UserID: b.ID, HasSince: true, ToDeviceSince: early.ToDevicePosition, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 || !strings.Contains(string(res.Events[0].Content), "slow") || !strings.Contains(string(res.Events[1].Content), "fast") {
		t.Fatalf("events after both commits = %+v", res.Events)
	}
}

func TestE2EEDeviceListCommitOrder(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b, c := mustUser(t, s, "anna"), mustUser(t, s, "boris"), mustUser(t, s, "clara")
	for _, peer := range []User{b, c} {
		if _, _, err := s.Chats().CreateDirect(ctx, a.ID, peer.ID); err != nil {
			t.Fatal(err)
		}
	}
	devA := e2eeDevice(t, s, a.ID, 0)
	claraSession := newSession(t, s, c.ID, uuid.NewString())

	slow, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = slow.Rollback(ctx) }()
	if err = recordDeviceListChanges(ctx, s.q.WithTx(slow), []int64{b.ID}, nil); err != nil {
		t.Fatal(err)
	}
	fast := make(chan error, 1)
	go func() {
		_, err := s.E2EE().UploadKeys(ctx, E2EEKeyUpload{
			SessionID: claraSession.ID, UserID: c.ID, MaxOneTimeKeys: 100, DeviceKeys: json.RawMessage(`{}`),
		})
		fast <- err
	}()
	select {
	case err := <-fast:
		t.Fatalf("a second device-list change committed while the first was still open: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	early, err := s.E2EE().Sync(ctx, E2EESyncRequest{SessionID: devA, UserID: a.ID, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if err = slow.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-fast; err != nil {
		t.Fatal(err)
	}
	res, err := s.E2EE().Sync(ctx, E2EESyncRequest{SessionID: devA, UserID: a.ID, HasSince: true, DeviceListFrom: early.DeviceListPosition, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.ChangedUsers, []int64{b.ID, c.ID}) {
		t.Fatalf("changed after both commits = %v, want boris and clara", res.ChangedUsers)
	}
}

func TestE2EEDeviceListChangesRespectBlocksAndSigners(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b, c := mustUser(t, s, "anna"), mustUser(t, s, "boris"), mustUser(t, s, "clara")
	for _, peer := range []User{b, c} {
		if _, _, err := s.Chats().CreateDirect(ctx, a.ID, peer.ID); err != nil {
			t.Fatal(err)
		}
	}
	devA, devB, devC := e2eeDevice(t, s, a.ID, 0), e2eeDevice(t, s, b.ID, 0), e2eeDevice(t, s, c.ID, 0)
	if err := s.Social().Block(ctx, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	start := map[uuid.UUID]int64{}
	for _, dev := range []struct {
		id  uuid.UUID
		uid int64
	}{{devA, a.ID}, {devB, b.ID}, {devC, c.ID}} {
		res, err := s.E2EE().Sync(ctx, E2EESyncRequest{SessionID: dev.id, UserID: dev.uid, MaxEvents: 10})
		if err != nil {
			t.Fatal(err)
		}
		start[dev.id] = res.DeviceListPosition
	}
	changed := func(dev uuid.UUID, uid int64) []int64 {
		t.Helper()
		res, err := s.E2EE().Sync(ctx, E2EESyncRequest{SessionID: dev, UserID: uid, HasSince: true, DeviceListFrom: start[dev], MaxEvents: 10})
		if err != nil {
			t.Fatal(err)
		}
		return res.ChangedUsers
	}

	e2eeDevice(t, s, a.ID, 0)
	if got := changed(devB, b.ID); len(got) != 0 {
		t.Fatalf("blocked boris sees changes of %v", got)
	}
	if got := changed(devC, c.ID); !slices.Equal(got, []int64{a.ID}) {
		t.Fatalf("clara sees %v, want anna", got)
	}
	if err := s.E2EE().AddSignatures(ctx, c.ID, []E2EESignature{{TargetUserID: a.ID, TargetKeyID: "AM", SigningKeyID: "ed25519:CU", Signature: "sig"}}); err != nil {
		t.Fatal(err)
	}
	if got := changed(devA, a.ID); !slices.Equal(got, []int64{a.ID}) {
		t.Fatalf("anna sees %v, want only her own new device: clara's signature of anna is only for clara", got)
	}
	peers, err := s.E2EE().PeersOfUser(ctx, a.ID)
	if err != nil || !slices.Equal(peers, []int64{c.ID}) {
		t.Fatalf("peers of anna = %v, want clara only", peers)
	}
}

func TestE2EESyncReportsMoreAndPeerShare(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mustUser(t, s, "anna"), mustUser(t, s, "boris")
	from, to := e2eeDevice(t, s, a.ID, 0), e2eeDevice(t, s, b.ID, 0)
	for i := range 3 {
		if _, _, err := s.E2EE().SendToDevice(ctx, E2EEToDeviceBatch{
			SenderUserID: a.ID, SenderSessionID: from, TxnID: fmt.Sprint(i), EventType: "m.room.encrypted",
			Messages: []E2EEToDeviceMessage{{SessionID: to, Content: json.RawMessage(`{}`)}}, MaxEntries: 10, MaxBytes: 1 << 20, MaxFromPeer: 2,
		}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.E2EE().Sync(ctx, E2EESyncRequest{SessionID: to, UserID: b.ID, MaxEvents: 1})
	if err != nil || len(res.Events) != 1 || !res.More {
		t.Fatalf("first page: %+v %v", res, err)
	}
	res, err = s.E2EE().Sync(ctx, E2EESyncRequest{SessionID: to, UserID: b.ID, HasSince: true, ToDeviceSince: res.ToDevicePosition, MaxEvents: 1})
	if err != nil || len(res.Events) != 1 || res.More {
		t.Fatalf("second page, the third message was over anna's share of the inbox: %+v %v", res, err)
	}
}

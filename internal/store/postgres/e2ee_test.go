package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func e2eeDevice(t *testing.T, s *Store, userID int64, otks int) uuid.UUID {
	t.Helper()
	sess := newSession(t, s, userID, uuid.NewString())
	up := E2EEKeyUpload{
		SessionID: sess.ID, UserID: userID, MaxOneTimeKeys: 100,
		DeviceKeys:   json.RawMessage(fmt.Sprintf(`{"device_id":%q}`, sess.ID)),
		FallbackKeys: []E2EEKey{{KeyID: "fallback1", Algorithm: "signed_curve25519", JSON: json.RawMessage(`{"key":"fb1","fallback":true}`)}},
	}
	for i := range otks {
		id := fmt.Sprintf("key%d", i)
		up.OneTimeKeys = append(up.OneTimeKeys, E2EEKey{KeyID: id, Algorithm: "signed_curve25519", JSON: json.RawMessage(fmt.Sprintf(`{"key":%q}`, id))})
	}
	if _, err := s.E2EE().UploadKeys(context.Background(), up); err != nil {
		t.Fatalf("upload keys: %v", err)
	}
	return sess.ID
}

func TestE2EEUploadKeys(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mustUser(t, s, "anna"), mustUser(t, s, "boris")
	dev := e2eeDevice(t, s, a.ID, 3)
	repo := s.E2EE()

	counts, err := repo.UploadKeys(ctx, E2EEKeyUpload{
		SessionID: dev, UserID: a.ID, MaxOneTimeKeys: 100,
		OneTimeKeys: []E2EEKey{{KeyID: "key9", Algorithm: "signed_curve25519", JSON: json.RawMessage(`{}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if counts.OneTimeKeys["signed_curve25519"] != 4 || !slices.Equal(counts.UnusedFallback, []string{"signed_curve25519"}) {
		t.Fatalf("counts = %+v", counts)
	}

	_, err = repo.UploadKeys(ctx, E2EEKeyUpload{
		SessionID: dev, UserID: a.ID, DeviceKeys: json.RawMessage(`{"other":true}`),
		SameDevice: func(json.RawMessage) bool { return false },
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("changed device keys: err = %v, want ErrConflict", err)
	}
	_, err = repo.UploadKeys(ctx, E2EEKeyUpload{SessionID: dev, UserID: b.ID, MaxOneTimeKeys: 100})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("other user's device: err = %v, want ErrForbidden", err)
	}
	_, err = repo.UploadKeys(ctx, E2EEKeyUpload{SessionID: uuid.New(), UserID: a.ID, MaxOneTimeKeys: 100})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("keys without a device: err = %v, want ErrNotFound", err)
	}
	many := make([]E2EEKey, 97)
	for i := range many {
		many[i] = E2EEKey{KeyID: fmt.Sprintf("more%d", i), Algorithm: "signed_curve25519", JSON: json.RawMessage(`{}`)}
	}
	counts, err = repo.UploadKeys(ctx, E2EEKeyUpload{SessionID: dev, UserID: a.ID, MaxOneTimeKeys: 100, OneTimeKeys: many})
	if err != nil || counts.OneTimeKeys["signed_curve25519"] != 100 {
		t.Fatalf("over the one-time key limit: counts = %+v, err = %v", counts, err)
	}
}

func TestE2EEUploadKeysOverTheOneTimeKeyCap(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a := mustUser(t, s, "anna")
	sess := newSession(t, s, a.ID, uuid.NewString())
	repo := s.E2EE()
	up := E2EEKeyUpload{
		SessionID: sess.ID, UserID: a.ID, MaxOneTimeKeys: 5,
		DeviceKeys:   json.RawMessage(fmt.Sprintf(`{"device_id":%q}`, sess.ID)),
		FallbackKeys: []E2EEKey{{KeyID: "fallback1", Algorithm: "signed_curve25519", JSON: json.RawMessage(`{"key":"fb1","fallback":true}`)}},
	}
	for i := range 8 {
		id := fmt.Sprintf("key%d", i)
		up.OneTimeKeys = append(up.OneTimeKeys, E2EEKey{KeyID: id, Algorithm: "signed_curve25519", JSON: json.RawMessage(fmt.Sprintf(`{"key":%q}`, id))})
	}
	counts, err := repo.UploadKeys(ctx, up)
	if err != nil {
		t.Fatal(err)
	}
	if !counts.DeviceCreated || counts.OneTimeKeys["signed_curve25519"] != 5 || !slices.Equal(counts.UnusedFallback, []string{"signed_curve25519"}) {
		t.Fatalf("counts = %+v", counts)
	}
	var devices int
	if err = s.Pool().QueryRow(ctx, `SELECT count(*) FROM e2ee_devices WHERE session_id=$1`, sess.ID).Scan(&devices); err != nil || devices != 1 {
		t.Fatalf("device keys stored: %d, %v", devices, err)
	}
	rows, err := s.Pool().Query(ctx, `SELECT key_id FROM e2ee_one_time_keys WHERE session_id=$1 ORDER BY key_id`, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var stored []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		stored = append(stored, id)
	}
	rows.Close()
	if !slices.Equal(stored, []string{"key0", "key1", "key2", "key3", "key4"}) {
		t.Fatalf("stored one-time keys: %v", stored)
	}

	more := E2EEKeyUpload{SessionID: sess.ID, UserID: a.ID, MaxOneTimeKeys: 5, OneTimeKeys: up.OneTimeKeys[5:]}
	if counts, err = repo.UploadKeys(ctx, more); err != nil || counts.OneTimeKeys["signed_curve25519"] != 5 {
		t.Fatalf("upload at the cap: counts = %+v, err = %v", counts, err)
	}
}

func TestE2EEClaimKeysConcurrently(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a := mustUser(t, s, "anna")
	dev := e2eeDevice(t, s, a.ID, 3)
	repo := s.E2EE()

	const claimers = 6
	var mu sync.Mutex
	var got []string
	var wg sync.WaitGroup
	for range claimers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			keys, err := repo.ClaimKeys(ctx, []E2EEKeyClaim{{UserID: a.ID, SessionID: dev, Algorithm: "signed_curve25519"}})
			if err != nil {
				t.Errorf("claim: %v", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, k := range keys {
				got = append(got, k.KeyID)
			}
		}()
	}
	wg.Wait()
	if len(got) != claimers {
		t.Fatalf("claimed %d keys, want %d: %v", len(got), claimers, got)
	}
	seen := map[string]int{}
	for _, id := range got {
		seen[id]++
	}
	for _, id := range []string{"key0", "key1", "key2"} {
		if seen[id] != 1 {
			t.Fatalf("one-time key %s claimed %d times: %v", id, seen[id], got)
		}
	}
	if seen["fallback1"] != claimers-3 {
		t.Fatalf("fallback claimed %d times, want %d: %v", seen["fallback1"], claimers-3, got)
	}
	res, err := repo.Sync(ctx, E2EESyncRequest{SessionID: dev, UserID: a.ID, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if res.Counts.OneTimeKeys["signed_curve25519"] != 0 || len(res.Counts.UnusedFallback) != 0 {
		t.Fatalf("counts after claims = %+v", res.Counts)
	}
}

func TestE2EEToDevice(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mustUser(t, s, "anna"), mustUser(t, s, "boris")
	from, to := e2eeDevice(t, s, a.ID, 0), e2eeDevice(t, s, b.ID, 0)
	repo := s.E2EE()

	batch := E2EEToDeviceBatch{
		SenderUserID: a.ID, SenderSessionID: from, TxnID: "t1", EventType: "m.room.encrypted",
		Messages:   []E2EEToDeviceMessage{{SessionID: to, Content: json.RawMessage(`{"n":1}`)}},
		MaxEntries: 2, MaxBytes: 1 << 20,
	}
	delivered, dup, err := repo.SendToDevice(ctx, batch)
	if err != nil || dup || len(delivered) != 1 {
		t.Fatalf("send: delivered=%v dup=%v err=%v", delivered, dup, err)
	}
	delivered, dup, err = repo.SendToDevice(ctx, batch)
	if err != nil || !dup || len(delivered) != 0 {
		t.Fatalf("resend of txn t1: delivered=%v dup=%v err=%v", delivered, dup, err)
	}
	batch.TxnID = "t2"
	batch.Messages = append(batch.Messages, E2EEToDeviceMessage{SessionID: to, Content: json.RawMessage(`{"n":2}`)})
	delivered, _, err = repo.SendToDevice(ctx, batch)
	if err != nil || len(delivered) != 1 {
		t.Fatalf("send over the inbox limit: delivered=%v err=%v", delivered, err)
	}

	first, err := repo.Sync(ctx, E2EESyncRequest{SessionID: to, UserID: b.ID, MaxEvents: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Events) != 1 || first.Events[0].SenderUserID != a.ID || first.Events[0].Type != "m.room.encrypted" {
		t.Fatalf("first page = %+v", first.Events)
	}
	second, err := repo.Sync(ctx, E2EESyncRequest{SessionID: to, UserID: b.ID, HasSince: true, ToDeviceSince: first.ToDevicePosition, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Events) != 1 || string(second.Events[0].Content) != `{"n": 1}` && string(second.Events[0].Content) != `{"n":1}` {
		t.Fatalf("second page = %+v", second.Events)
	}
	third, err := repo.Sync(ctx, E2EESyncRequest{SessionID: to, UserID: b.ID, HasSince: true, ToDeviceSince: second.ToDevicePosition, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(third.Events) != 0 || third.ToDevicePosition != second.ToDevicePosition {
		t.Fatalf("after acknowledging everything: %+v", third)
	}

	batch.TxnID = "t3"
	batch.Messages = batch.Messages[:1]
	if delivered, _, err = repo.SendToDevice(ctx, batch); err != nil || len(delivered) != 1 {
		t.Fatalf("send after the inbox drained: delivered=%v err=%v", delivered, err)
	}
}

func TestE2EEPeersAndDeviceListChanges(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b, c := mustUser(t, s, "anna"), mustUser(t, s, "boris"), mustUser(t, s, "clara")
	if _, _, err := s.Chats().CreateDirect(ctx, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	repo := s.E2EE()

	peers, err := repo.Peers(ctx, a.ID, []int64{b.ID, c.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !peers[b.ID] || peers[c.ID] {
		t.Fatalf("peers = %v, want only boris", peers)
	}

	devA := e2eeDevice(t, s, a.ID, 0)
	start, err := repo.Sync(ctx, E2EESyncRequest{SessionID: devA, UserID: a.ID, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	devB := e2eeDevice(t, s, b.ID, 0)
	e2eeDevice(t, s, c.ID, 0)
	res, err := repo.Sync(ctx, E2EESyncRequest{SessionID: devA, UserID: a.ID, HasSince: true, DeviceListFrom: start.DeviceListPosition, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.ChangedUsers, []int64{b.ID}) {
		t.Fatalf("changed = %v, want boris only", res.ChangedUsers)
	}

	if err := s.Sessions().Revoke(ctx, b.ID, devB); err != nil {
		t.Fatal(err)
	}
	devices, err := repo.Devices(ctx, []int64{b.ID})
	if err != nil || len(devices) != 0 {
		t.Fatalf("devices of a revoked session = %v, err %v", devices, err)
	}
	purged, err := repo.Purge(ctx, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(purged.Devices) != 1 || purged.Devices[0].SessionID != devB {
		t.Fatalf("purged = %+v", purged)
	}
	after, err := repo.Sync(ctx, E2EESyncRequest{SessionID: devA, UserID: a.ID, HasSince: true, DeviceListFrom: res.DeviceListPosition, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(after.ChangedUsers, []int64{b.ID}) {
		t.Fatalf("changed after revoke = %v, want boris", after.ChangedUsers)
	}

	if err := s.Social().Block(ctx, b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if peers, err = repo.Peers(ctx, a.ID, []int64{b.ID}); err != nil || peers[b.ID] {
		t.Fatalf("peers after block = %v, err %v", peers, err)
	}
}

func TestE2EESyncAfterRetention(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mustUser(t, s, "anna"), mustUser(t, s, "boris")
	if _, _, err := s.Chats().CreateDirect(ctx, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	devA := e2eeDevice(t, s, a.ID, 0)
	e2eeDevice(t, s, b.ID, 0)
	e2eeDevice(t, s, b.ID, 0)
	if _, err := s.E2EE().Purge(ctx, time.Now(), time.Now(), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	e2eeDevice(t, s, b.ID, 0)
	res, err := s.E2EE().Sync(ctx, E2EESyncRequest{SessionID: devA, UserID: a.ID, HasSince: true, DeviceListFrom: 1, MaxEvents: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.ChangedUsers, []int64{a.ID, b.ID}) {
		t.Fatalf("changed after retention = %v, want the caller and every peer", res.ChangedUsers)
	}
}

func TestE2EECrossSigning(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mustUser(t, s, "anna"), mustUser(t, s, "boris")
	repo := s.E2EE()
	keys := func(master string) []E2EECrossSigningKey {
		return []E2EECrossSigningKey{
			{UserID: a.ID, Usage: "master", PublicKey: master, JSON: json.RawMessage(`{}`)},
			{UserID: a.ID, Usage: "self_signing", PublicKey: master + "-ss", JSON: json.RawMessage(`{}`)},
		}
	}
	if err := repo.ReplaceCrossSigningKeys(ctx, a.ID, keys("M1"), nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.ReplaceCrossSigningKeys(ctx, a.ID, keys("M2"), nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("second first-time upload: err = %v, want ErrConflict", err)
	}
	if err := repo.AddSignatures(ctx, a.ID, []E2EESignature{
		{TargetUserID: a.ID, TargetKeyID: "DEV", SigningKeyID: "ed25519:M1-ss", Signature: "own"},
		{TargetUserID: b.ID, TargetKeyID: "BM", SigningKeyID: "ed25519:A-us", Signature: "of-boris"},
	}); err != nil {
		t.Fatal(err)
	}
	visible, err := repo.SignaturesVisibleTo(ctx, b.ID, []int64{a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 1 || visible[0].Signature != "own" {
		t.Fatalf("boris sees %+v, want only anna's self-signature", visible)
	}
	old := "M1"
	if err := repo.ReplaceCrossSigningKeys(ctx, a.ID, keys("M2"), &old); err != nil {
		t.Fatal(err)
	}
	if visible, err = repo.SignaturesVisibleTo(ctx, a.ID, []int64{a.ID}); err != nil || len(visible) != 0 {
		t.Fatalf("signatures by the replaced key = %+v, err %v", visible, err)
	}
	if err := repo.ReplaceCrossSigningKeys(ctx, a.ID, keys("M3"), &old); !errors.Is(err, ErrConflict) {
		t.Fatalf("replace with a stale master: err = %v, want ErrConflict", err)
	}
}

func TestE2EEBackup(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mustUser(t, s, "anna"), mustUser(t, s, "boris")
	repo := s.E2EE()

	if _, err := repo.CurrentBackup(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no backup yet: err = %v", err)
	}
	v1, err := repo.CreateBackup(ctx, a.ID, "m.megolm_backup.v1.curve25519-aes-sha2", json.RawMessage(`{"public_key":"x"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.CreateBackup(ctx, a.ID, "alg", json.RawMessage(`{}`), nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("second backup without replacing: err = %v", err)
	}
	if _, err = repo.Backup(ctx, b.ID, v1.Version); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user's backup: err = %v", err)
	}

	key := func(first, forwarded int32, verified bool, data string) E2EEBackupKey {
		return E2EEBackupKey{RoomID: "!r", MegolmSessionID: "s1", FirstMessageIndex: first, ForwardedCount: forwarded, IsVerified: verified, SessionData: json.RawMessage(fmt.Sprintf(`{"d":%q}`, data))}
	}
	put := func(k E2EEBackupKey) E2EEBackupVersion {
		t.Helper()
		got, err := repo.PutBackupKeys(ctx, a.ID, v1.Version, []E2EEBackupKey{k}, 10, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := put(key(5, 0, false, "a"))
	put(key(2, 0, false, "better"))
	put(key(9, 0, false, "worse"))
	last := put(key(9, 1, true, "verified"))
	if last.Keys != 1 || last.Etag <= first.Etag {
		t.Fatalf("after upserts: %+v (first %+v)", last, first)
	}
	page, err := repo.BackupKeys(ctx, a.ID, v1.Version, "", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	stored := page.Keys
	if len(stored) != 1 || !stored[0].IsVerified || stored[0].FirstMessageIndex != 9 {
		t.Fatalf("stored = %+v, want the verified key", stored)
	}

	many := make([]E2EEBackupKey, 11)
	for i := range many {
		many[i] = E2EEBackupKey{RoomID: "!r", MegolmSessionID: fmt.Sprintf("m%d", i), SessionData: json.RawMessage(`{}`)}
	}
	if _, err = repo.PutBackupKeys(ctx, a.ID, v1.Version, many, 10, 1<<20); !errors.Is(err, ErrLimit) {
		t.Fatalf("over the backup key limit: err = %v", err)
	}

	v2, err := repo.CreateBackup(ctx, a.ID, "alg", json.RawMessage(`{}`), &v1.Version)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.PutBackupKeys(ctx, a.ID, v1.Version, []E2EEBackupKey{key(1, 0, true, "x")}, 10, 1<<20); !errors.Is(err, ErrConflict) {
		t.Fatalf("write to a replaced version: err = %v", err)
	}
	if _, err = repo.BackupKeys(ctx, a.ID, v1.Version, "", "", 100); !errors.Is(err, ErrNotFound) {
		t.Fatalf("keys of a replaced version: err = %v", err)
	}
	if err = repo.DeleteBackup(ctx, a.ID, v2.Version); err != nil {
		t.Fatal(err)
	}
	if err = repo.DeleteBackup(ctx, a.ID, v2.Version); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: err = %v", err)
	}
}

func TestE2EEAccountData(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a := mustUser(t, s, "anna")
	repo := s.E2EE()
	if _, err := repo.AccountData(ctx, a.ID, "m.secret_storage.default_key"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing account data: err = %v", err)
	}
	if _, err := repo.SetAccountData(ctx, a.ID, "m.secret_storage.default_key", json.RawMessage(`{"key":"k1"}`), accountDataLimits, E2EEAccountDataCondition{}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetAccountData(ctx, a.ID, "m.secret_storage.default_key", json.RawMessage(`{"key":"k2"}`), accountDataLimits, E2EEAccountDataCondition{}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.AccountData(ctx, a.ID, "m.secret_storage.default_key")
	if err != nil {
		t.Fatal(err)
	}
	var v struct{ Key string }
	if err = json.Unmarshal(got.Content, &v); err != nil || v.Key != "k2" || got.Version != 2 {
		t.Fatalf("account data = %s v%d, err %v", got.Content, got.Version, err)
	}
	stale, fresh := int64(1), int64(2)
	if _, err = repo.SetAccountData(ctx, a.ID, "m.secret_storage.default_key", json.RawMessage(`{"key":"k3"}`), accountDataLimits, E2EEAccountDataCondition{IfMatch: &stale}); !errors.Is(err, ErrPrecondition) {
		t.Fatalf("stale If-Match: err = %v", err)
	}
	if _, err = repo.SetAccountData(ctx, a.ID, "m.secret_storage.default_key", json.RawMessage(`{"key":"k3"}`), accountDataLimits, E2EEAccountDataCondition{IfNoneMatch: true}); !errors.Is(err, ErrPrecondition) {
		t.Fatalf("If-None-Match on an existing entry: err = %v", err)
	}
	if version, err := repo.SetAccountData(ctx, a.ID, "m.secret_storage.default_key", json.RawMessage(`{"key":"k3"}`), accountDataLimits, E2EEAccountDataCondition{IfMatch: &fresh}); err != nil || version != 3 {
		t.Fatalf("matching If-Match: v%d, err %v", version, err)
	}
	if _, err = repo.SetAccountData(ctx, a.ID, "m.secret_storage.key.new", json.RawMessage(`{"a":1}`), accountDataLimits, E2EEAccountDataCondition{IfMatch: &fresh}); !errors.Is(err, ErrPrecondition) {
		t.Fatalf("If-Match on a missing entry: err = %v", err)
	}
	if version, err := repo.SetAccountData(ctx, a.ID, "m.secret_storage.key.new", json.RawMessage(`{"a":1}`), accountDataLimits, E2EEAccountDataCondition{IfNoneMatch: true}); err != nil || version != 1 {
		t.Fatalf("create only: v%d, err %v", version, err)
	}
}

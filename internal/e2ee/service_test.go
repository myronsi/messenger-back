package e2ee

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/testenv"
)

type fakeReauth struct {
	password string
	weak     bool
	mu       sync.Mutex
	grants   map[uuid.UUID]bool
}

func (f *fakeReauth) Reauthenticate(_ context.Context, _ int64, session uuid.UUID, password, _, _ string) (time.Duration, error) {
	if password != f.password {
		return 0, errors.New("wrong password")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.grants == nil {
		f.grants = map[uuid.UUID]bool{}
	}
	f.grants[session] = true
	return 5 * time.Minute, nil
}

func (f *fakeReauth) expire() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants = nil
}

func (f *fakeReauth) StrongReauthGranted(_ context.Context, _ int64, session uuid.UUID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.grants[session] && !f.weak, nil
}

func (f *fakeReauth) ReauthGranted(_ context.Context, _ int64, session uuid.UUID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.grants[session], nil
}

type recorder struct {
	mu       sync.Mutex
	sessions []uuid.UUID
}

func (r *recorder) E2EESessions(_ context.Context, recipients map[uuid.UUID]int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for s := range recipients {
		r.sessions = append(r.sessions, s)
	}
}

func (r *recorder) E2EEUsers(context.Context, []int64) {}

type harness struct {
	t      *testing.T
	store  *postgres.Store
	svc    *Service
	note   *recorder
	reauth *fakeReauth
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	store := testenv.Postgres(t)
	note := &recorder{}
	reauth := &fakeReauth{password: "secret"}
	svc, err := New(Config{ServerName: "messenger"}, store.E2EE(), reauth, note, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, store: store, svc: svc, note: note, reauth: reauth}
}

type keyPair struct {
	pub  string
	priv ed25519.PrivateKey
}

func newKeyPair(t *testing.T) keyPair {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return keyPair{pub: encodeBase64(pub), priv: priv}
}

func sign(t *testing.T, obj map[string]any, signer, keyID string, k keyPair) {
	t.Helper()
	msg, err := signedBytes(obj)
	if err != nil {
		t.Fatal(err)
	}
	sigs, _ := obj["signatures"].(map[string]any)
	if sigs == nil {
		sigs = map[string]any{}
		obj["signatures"] = sigs
	}
	byUser, _ := sigs[signer].(map[string]any)
	if byUser == nil {
		byUser = map[string]any{}
		sigs[signer] = byUser
	}
	byUser[keyID] = encodeBase64(ed25519.Sign(k.priv, msg))
}

func raw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type account struct {
	id   int64
	mxid string
}

type device struct {
	p     Principal
	key   keyPair
	keys  map[string]any
	owner account
}

func (h *harness) user(name string) account {
	h.t.Helper()
	u, err := h.store.Users().Create(context.Background(), name, name, "hash")
	if err != nil {
		h.t.Fatal(err)
	}
	return account{id: u.ID, mxid: h.svc.mxid(u.ID)}
}

func (h *harness) direct(a, b account) {
	h.t.Helper()
	if _, _, err := h.store.Chats().CreateDirect(context.Background(), a.id, b.id); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) deviceKeys(a account, session uuid.UUID, k keyPair) map[string]any {
	dev := deviceID(session)
	obj := map[string]any{
		"user_id": a.mxid, "device_id": dev,
		"algorithms": []any{"m.olm.v1.curve25519-aes-sha2", "m.megolm.v1.aes-sha2"},
		"keys":       map[string]any{"ed25519:" + dev: k.pub, "curve25519:" + dev: newKeyPair(h.t).pub},
	}
	sign(h.t, obj, a.mxid, "ed25519:"+dev, k)
	return obj
}

func (h *harness) device(a account) device {
	h.t.Helper()
	sess, err := h.store.Sessions().Create(context.Background(), postgres.NewSession{
		UserID: a.id, RefreshTokenHash: uuid.NewString(), ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	d := device{p: Principal{UserID: a.id, SessionID: sess.ID}, key: newKeyPair(h.t), owner: a}
	d.keys = h.deviceKeys(a, sess.ID, d.key)
	_, err = h.svc.Upload(context.Background(), d.p, UploadRequest{
		DeviceKeys:  raw(h.t, d.keys),
		OneTimeKeys: map[string]json.RawMessage{"signed_curve25519:AAAAAQ": raw(h.t, map[string]any{"key": "otk"})},
	})
	if err != nil {
		h.t.Fatalf("upload device keys: %v", err)
	}
	return d
}

func TestUploadChecksDeviceKeys(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	anna := h.user("anna")
	d := h.device(anna)

	if _, err := h.svc.Upload(ctx, d.p, UploadRequest{DeviceKeys: raw(t, d.keys)}); err != nil {
		t.Fatalf("re-upload of the same keys: %v", err)
	}
	changed := h.deviceKeys(anna, d.p.SessionID, newKeyPair(t))
	if _, err := h.svc.Upload(ctx, d.p, UploadRequest{DeviceKeys: raw(t, changed)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed device keys: err = %v, want ErrConflict", err)
	}

	sess, err := h.store.Sessions().Create(ctx, postgres.NewSession{UserID: anna.id, RefreshTokenHash: "x", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	p := Principal{UserID: anna.id, SessionID: sess.ID}
	k := newKeyPair(t)

	forged := h.deviceKeys(anna, sess.ID, k)
	forged["algorithms"] = []any{"m.olm.v1.curve25519-aes-sha2"}
	if _, err := h.svc.Upload(ctx, p, UploadRequest{DeviceKeys: raw(t, forged)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("keys changed after signing: err = %v, want ErrInvalid", err)
	}
	if _, err := h.svc.Upload(ctx, p, UploadRequest{DeviceKeys: raw(t, d.keys)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("keys of another device: err = %v, want ErrInvalid", err)
	}
	if _, err := h.svc.Upload(ctx, p, UploadRequest{
		OneTimeKeys: map[string]json.RawMessage{"signed_curve25519:AAAAAQ": raw(t, map[string]any{"key": "x"})},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("one-time keys before device keys: err = %v, want ErrInvalid", err)
	}
	withUnsigned := h.deviceKeys(anna, sess.ID, k)
	withUnsigned["unsigned"] = map[string]any{"device_display_name": "Anna's laptop"}
	if _, err := h.svc.Upload(ctx, p, UploadRequest{DeviceKeys: raw(t, withUnsigned)}); err != nil {
		t.Fatalf("keys with unsigned data: %v", err)
	}
	res, err := h.svc.Query(ctx, p, QueryRequest{DeviceKeys: map[string][]string{anna.mxid: {deviceID(sess.ID)}}})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := decodeObject(res.DeviceKeys[anna.mxid][deviceID(sess.ID)])
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := stored["unsigned"]; ok {
		t.Fatalf("query returned the device name: %v", stored)
	}
}

func TestQueryAndClaimNeedADirectChat(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	anna, boris, clara := h.user("anna"), h.user("boris"), h.user("clara")
	h.direct(anna, boris)
	a, b, c := h.device(anna), h.device(boris), h.device(clara)

	res, err := h.svc.Query(ctx, a.p, QueryRequest{DeviceKeys: map[string][]string{boris.mxid: nil, clara.mxid: nil, "@1:elsewhere": nil}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.DeviceKeys[boris.mxid]) != 1 || len(res.DeviceKeys[clara.mxid]) != 0 {
		t.Fatalf("query = %v, want boris's device only", res.DeviceKeys)
	}
	if _, ok := res.DeviceKeys["@1:elsewhere"]; ok {
		t.Fatal("query answered for another server")
	}

	claim, err := h.svc.Claim(ctx, a.p, ClaimRequest{OneTimeKeys: map[string]map[string]string{
		boris.mxid: {deviceID(b.p.SessionID): "signed_curve25519"},
		clara.mxid: {deviceID(c.p.SessionID): "signed_curve25519"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(claim.OneTimeKeys[boris.mxid][deviceID(b.p.SessionID)]) != 1 || len(claim.OneTimeKeys[clara.mxid]) != 0 {
		t.Fatalf("claim = %v, want boris's key only", claim.OneTimeKeys)
	}

	if err := h.store.Social().Block(ctx, boris.id, anna.id); err != nil {
		t.Fatal(err)
	}
	res, err = h.svc.Query(ctx, a.p, QueryRequest{DeviceKeys: map[string][]string{boris.mxid: nil}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.DeviceKeys[boris.mxid]) != 0 {
		t.Fatalf("query after a block = %v", res.DeviceKeys)
	}
}

func TestToDeviceReachesOnlyPeers(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	anna, boris, clara := h.user("anna"), h.user("boris"), h.user("clara")
	h.direct(anna, boris)
	a, b, c := h.device(anna), h.device(boris), h.device(clara)
	a2 := h.device(anna)

	err := h.svc.SendToDevice(ctx, a.p, "m.room.encrypted", "txn1", ToDeviceRequest{Messages: map[string]map[string]json.RawMessage{
		boris.mxid: {"*": raw(t, map[string]any{"ciphertext": "for boris"})},
		clara.mxid: {deviceID(c.p.SessionID): raw(t, map[string]any{"ciphertext": "for clara"})},
		anna.mxid:  {"*": raw(t, map[string]any{"ciphertext": "for my other device"})},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		d    device
		want int
	}{{"boris", b, 1}, {"clara", c, 0}, {"anna's other device", a2, 1}, {"the sender", a, 0}} {
		got, err := h.svc.Sync(ctx, tc.d.p, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(got.ToDevice.Events) != tc.want {
			t.Fatalf("%s got %d events, want %d", tc.name, len(got.ToDevice.Events), tc.want)
		}
		if tc.want > 0 && got.ToDevice.Events[0].Sender != anna.mxid {
			t.Fatalf("%s: sender = %s", tc.name, got.ToDevice.Events[0].Sender)
		}
	}
	if err := h.svc.SendToDevice(ctx, a.p, "com.example.spam", "txn2", ToDeviceRequest{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("foreign event type: err = %v, want ErrInvalid", err)
	}
	if _, err := h.svc.Sync(ctx, b.p, "v2.1.1"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad since: err = %v, want ErrInvalid", err)
	}
}

type crossSigning struct {
	master, self, user keyPair
	req                SigningKeysRequest
}

func (h *harness) crossSigning(a account) crossSigning {
	cs := crossSigning{master: newKeyPair(h.t), self: newKeyPair(h.t), user: newKeyPair(h.t)}
	key := func(usage string, k keyPair) map[string]any {
		return map[string]any{"user_id": a.mxid, "usage": []any{usage}, "keys": map[string]any{"ed25519:" + k.pub: k.pub}}
	}
	master := key("master", cs.master)
	self := key("self_signing", cs.self)
	sign(h.t, self, a.mxid, "ed25519:"+cs.master.pub, cs.master)
	user := key("user_signing", cs.user)
	sign(h.t, user, a.mxid, "ed25519:"+cs.master.pub, cs.master)
	cs.req = SigningKeysRequest{MasterKey: raw(h.t, master), SelfSigningKey: raw(h.t, self), UserSigningKey: raw(h.t, user)}
	return cs
}

func TestCrossSigningAndSignatures(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	anna, boris := h.user("anna"), h.user("boris")
	h.direct(anna, boris)
	a, b := h.device(anna), h.device(boris)

	csA := h.crossSigning(anna)
	if err := h.svc.UploadSigningKeys(ctx, a.p, csA.req); err != nil {
		t.Fatalf("first cross-signing upload: %v", err)
	}
	if err := h.svc.UploadSigningKeys(ctx, a.p, csA.req); err != nil {
		t.Fatalf("same keys again: %v", err)
	}
	replacement := h.crossSigning(anna)
	if err := h.svc.UploadSigningKeys(ctx, a.p, replacement.req); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("replace without password: err = %v, want ErrReauthRequired", err)
	}
	replacement.req.Auth = &Reauth{Password: "wrong"}
	if err := h.svc.UploadSigningKeys(ctx, a.p, replacement.req); err == nil {
		t.Fatal("replace with a wrong password succeeded")
	}
	badSelf := h.crossSigning(anna)
	if err := h.svc.UploadSigningKeys(ctx, a.p, SigningKeysRequest{SelfSigningKey: badSelf.req.SelfSigningKey}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("self-signing key not signed by the master: err = %v, want ErrInvalid", err)
	}

	own := cloneObject(t, a.keys)
	sign(t, own, anna.mxid, "ed25519:"+csA.self.pub, csA.self)
	forged := cloneObject(t, a.keys)
	sign(t, forged, anna.mxid, "ed25519:"+csA.self.pub, newKeyPair(t))
	csB := h.crossSigning(boris)
	if err := h.svc.UploadSigningKeys(ctx, b.p, csB.req); err != nil {
		t.Fatal(err)
	}
	borisMaster, err := decodeObject(csB.req.MasterKey)
	if err != nil {
		t.Fatal(err)
	}
	sign(t, borisMaster, anna.mxid, "ed25519:"+csA.user.pub, csA.user)

	res, err := h.svc.UploadSignatures(ctx, a.p, map[string]map[string]json.RawMessage{
		anna.mxid:  {deviceID(a.p.SessionID): raw(t, own)},
		boris.mxid: {csB.master.pub: raw(t, borisMaster)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failures) != 0 {
		t.Fatalf("valid signatures failed: %v", res.Failures)
	}
	res, err = h.svc.UploadSignatures(ctx, a.p, map[string]map[string]json.RawMessage{anna.mxid: {deviceID(a.p.SessionID): raw(t, forged)}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Failures[anna.mxid][deviceID(a.p.SessionID)].Errcode != "M_INVALID_SIGNATURE" {
		t.Fatalf("forged signature: failures = %v", res.Failures)
	}

	seenByBoris, err := h.svc.Query(ctx, b.p, QueryRequest{DeviceKeys: map[string][]string{anna.mxid: nil, boris.mxid: nil}})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := decodeObject(seenByBoris.DeviceKeys[anna.mxid][deviceID(a.p.SessionID)])
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := signatureOf(dev, anna.mxid, "ed25519:"+csA.self.pub); !ok {
		t.Fatalf("boris does not see anna's self-signature: %v", dev)
	}
	if _, ok := seenByBoris.UserSigningKeys[anna.mxid]; ok {
		t.Fatal("boris sees anna's user-signing key")
	}
	bm, err := decodeObject(seenByBoris.MasterKeys[boris.mxid])
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := signatureOf(bm, anna.mxid, "ed25519:"+csA.user.pub); ok {
		t.Fatal("boris sees anna's signature of his master key")
	}
	seenByAnna, err := h.svc.Query(ctx, a.p, QueryRequest{DeviceKeys: map[string][]string{boris.mxid: nil}})
	if err != nil {
		t.Fatal(err)
	}
	if bm, err = decodeObject(seenByAnna.MasterKeys[boris.mxid]); err != nil {
		t.Fatal(err)
	}
	if _, ok := signatureOf(bm, anna.mxid, "ed25519:"+csA.user.pub); !ok {
		t.Fatal("anna does not see her own signature of boris's master key")
	}

	replacement.req.Auth = &Reauth{Password: "secret"}
	if err := h.svc.UploadSigningKeys(ctx, a.p, replacement.req); err != nil {
		t.Fatalf("replace with the password: %v", err)
	}
}

func cloneObject(t *testing.T, obj map[string]any) map[string]any {
	t.Helper()
	out, err := decodeObject(raw(t, obj))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAccountDataAndBackupNeedReauthToReplace(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	anna := h.user("anna")
	a := h.device(anna)

	if _, err := h.svc.SetAccountData(ctx, a.p, "m.push_rules", AccountDataRequest{Content: raw(t, map[string]any{})}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("type outside secret storage: err = %v, want ErrInvalid", err)
	}
	first := AccountDataRequest{Content: raw(t, map[string]any{"key": "k1"})}
	if _, err := h.svc.SetAccountData(ctx, a.p, "m.secret_storage.default_key", first); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.SetAccountData(ctx, a.p, "m.secret_storage.default_key", first); err != nil {
		t.Fatalf("same content again: %v", err)
	}
	second := AccountDataRequest{Content: raw(t, map[string]any{"key": "k2"})}
	if _, err := h.svc.SetAccountData(ctx, a.p, "m.secret_storage.default_key", second); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("overwrite without password: err = %v", err)
	}
	second.Auth = &Reauth{Password: "secret"}
	if _, err := h.svc.SetAccountData(ctx, a.p, "m.secret_storage.default_key", second); err != nil {
		t.Fatal(err)
	}
	h.reauth.expire()

	req := BackupVersionRequest{Algorithm: "m.megolm_backup.v1.curve25519-aes-sha2", AuthData: raw(t, map[string]any{"public_key": "pk1"})}
	v1, err := h.svc.CreateBackup(ctx, a.p, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.svc.CreateBackup(ctx, a.p, req); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("replace backup without password: err = %v", err)
	}
	if err = h.svc.UpdateBackup(ctx, a.p, v1.Version, BackupVersionRequest{Algorithm: req.Algorithm, AuthData: raw(t, map[string]any{"public_key": "pk2"})}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("update that changes the public key: err = %v", err)
	}
	if err = h.svc.UpdateBackup(ctx, a.p, v1.Version, BackupVersionRequest{Algorithm: req.Algorithm, AuthData: raw(t, map[string]any{"public_key": map[string]any{"x": 1}})}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("update with an object as public key: err = %v", err)
	}
	if err = h.svc.UpdateBackup(ctx, a.p, v1.Version, BackupVersionRequest{Algorithm: req.Algorithm, AuthData: req.AuthData}); err != nil {
		t.Fatalf("update without a change: %v", err)
	}
	resigned := BackupVersionRequest{Algorithm: req.Algorithm, AuthData: raw(t, map[string]any{"public_key": "pk1", "signatures": map[string]any{}})}
	if err = h.svc.UpdateBackup(ctx, a.p, v1.Version, resigned); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("rewriting auth_data without password: err = %v", err)
	}
	resigned.Auth = &Reauth{Password: "secret"}
	if err = h.svc.UpdateBackup(ctx, a.p, v1.Version, resigned); err != nil {
		t.Fatalf("rewriting auth_data with the password: %v", err)
	}
	if _, err = h.svc.CreateBackup(ctx, a.p, BackupVersionRequest{Algorithm: req.Algorithm, AuthData: raw(t, map[string]any{"public_key": []any{1}}), Auth: &Reauth{Password: "secret"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("backup with an array as public key: err = %v", err)
	}
	h.reauth.expire()
	put, err := h.svc.PutBackupKeys(ctx, a.p, v1.Version, BackupKeys{Rooms: map[string]RoomKeyBackup{
		"!room:messenger": {Sessions: map[string]KeyBackupData{"sess/ion+1": {SessionData: raw(t, map[string]any{"ciphertext": "c"})}}},
	}})
	if err != nil || put.Count != 1 {
		t.Fatalf("put backup keys: %+v, err %v", put, err)
	}
	if err = h.svc.DeleteBackup(ctx, a.p, v1.Version, BackupDeleteRequest{}); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("delete without password: err = %v", err)
	}
	req.Auth = &Reauth{Password: "secret"}
	v2, err := h.svc.CreateBackup(ctx, a.p, req)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Version == v1.Version {
		t.Fatal("replacing a backup kept its version")
	}
	if _, err = h.svc.BackupKeys(ctx, a.p, v1.Version, "", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("keys of the replaced backup: err = %v", err)
	}
	if err = h.svc.DeleteBackup(ctx, a.p, v2.Version, BackupDeleteRequest{Auth: &Reauth{Password: "secret"}}); err != nil {
		t.Fatal(err)
	}
}

func TestReauthGrantCoversProtectedWritesOfOneSession(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	anna := h.user("anna")
	a := h.device(anna)
	other := h.device(anna)
	first := AccountDataRequest{Content: raw(t, map[string]any{"key": "k1"})}
	if _, err := h.svc.SetAccountData(ctx, a.p, "m.secret_storage.default_key", first); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Reauthenticate(ctx, a.p, Reauth{}); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("empty re-auth: err = %v", err)
	}
	if _, err := h.svc.Reauthenticate(ctx, a.p, Reauth{Password: "secret", RecoveryVerifier: "x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("password and verifier together: err = %v", err)
	}
	if _, err := h.svc.Reauthenticate(ctx, a.p, Reauth{Password: "wrong"}); err == nil {
		t.Fatal("wrong password opened a grant")
	}
	grant, err := h.svc.Reauthenticate(ctx, a.p, Reauth{Password: "secret"})
	if err != nil || grant.ExpiresIn != 300 {
		t.Fatalf("grant %+v, err %v", grant, err)
	}
	second := AccountDataRequest{Content: raw(t, map[string]any{"key": "k2"})}
	if _, err := h.svc.SetAccountData(ctx, other.p, "m.secret_storage.default_key", second); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("another session used the grant: err = %v", err)
	}
	if _, err := h.svc.SetAccountData(ctx, a.p, "m.secret_storage.default_key", second); err != nil {
		t.Fatalf("overwrite under the grant: %v", err)
	}
	req := BackupVersionRequest{Algorithm: "m.megolm_backup.v1.curve25519-aes-sha2", AuthData: raw(t, map[string]any{"public_key": "pk1"})}
	v1, err := h.svc.CreateBackup(ctx, a.p, req)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := h.svc.CreateBackup(ctx, a.p, req)
	if err != nil || v2.Version == v1.Version {
		t.Fatalf("replace backup under the grant: %+v, err %v", v2, err)
	}
	h.reauth.expire()
	if err := h.svc.DeleteBackup(ctx, a.p, v2.Version, BackupDeleteRequest{}); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("delete after the grant ended: err = %v", err)
	}
}

func TestUploadAcceptsOnlyCurve25519Keys(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	d := h.device(h.user("anna"))
	for name, req := range map[string]UploadRequest{
		"other one-time algorithm": {OneTimeKeys: map[string]json.RawMessage{"made_up_alg:AAAAAQ": raw(t, map[string]any{"key": "x"})}},
		"other fallback algorithm": {FallbackKeys: map[string]json.RawMessage{"made_up_alg:AAAAAQ": raw(t, map[string]any{"key": "x"})}},
		"two fallback keys": {FallbackKeys: map[string]json.RawMessage{
			"signed_curve25519:AAAAAQ": raw(t, map[string]any{"key": "x"}), "signed_curve25519:AAAAAg": raw(t, map[string]any{"key": "y"}),
		}},
	} {
		if _, err := h.svc.Upload(ctx, d.p, req); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestUploadOverTheOneTimeKeyCapKeepsTheLowestKeyIDs(t *testing.T) {
	h := newHarness(t)
	h.svc.cfg.MaxOneTimeKeys = 5
	ctx := context.Background()
	d := h.device(h.user("anna"))
	var req UploadRequest
	body := `{"one_time_keys":{
		"signed_curve25519:k7":{"key":"7"},"signed_curve25519:k2":{"key":"2"},"signed_curve25519:k5":{"key":"5"},
		"signed_curve25519:k0":{"key":"0"},"signed_curve25519:k6":{"key":"6"},"signed_curve25519:k3":{"key":"3"},
		"signed_curve25519:k1":{"key":"1"},"signed_curve25519:k4":{"key":"4"}},
		"fallback_keys":{"signed_curve25519:fb":{"key":"fb","fallback":true}}}`
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.Upload(ctx, d.p, req)
	if err != nil || res.OneTimeKeyCounts[keyAlgorithm] != 5 {
		t.Fatalf("upload over the cap: %+v, %v", res, err)
	}
	rows, err := h.store.Pool().Query(ctx, `SELECT key_id FROM e2ee_one_time_keys WHERE session_id=$1 ORDER BY key_id`, d.p.SessionID)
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
	want := []string{"signed_curve25519:AAAAAQ", "signed_curve25519:k0", "signed_curve25519:k1", "signed_curve25519:k2", "signed_curve25519:k3"}
	if !slices.Equal(stored, want) {
		t.Fatalf("stored one-time keys: %v, want %v", stored, want)
	}
	var fallback int
	if err = h.store.Pool().QueryRow(ctx, `SELECT count(*) FROM e2ee_fallback_keys WHERE session_id=$1`, d.p.SessionID).Scan(&fallback); err != nil || fallback != 1 {
		t.Fatalf("fallback keys stored: %d, %v", fallback, err)
	}
}

func TestCanonicalKeepsLineSeparators(t *testing.T) {
	for in, want := range map[string]string{
		"{\"a\":\"x y z\"}": "{\"a\":\"x y z\"}",
		`{"a":"\\u2028"}`:   `{"a":"\\u2028"}`,
		`{"b":"<&>","a":1}`: `{"a":1,"b":"<&>"}`,
	} {
		obj, err := decodeObject(json.RawMessage(in))
		if err != nil {
			t.Fatal(err)
		}
		got, err := canonical(obj)
		if err != nil || string(got) != want {
			t.Errorf("canonical(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestSessionsEndedRemovesDevices(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	anna, boris := h.user("anna"), h.user("boris")
	h.direct(anna, boris)
	a, b := h.device(anna), h.device(boris)

	start, err := h.svc.Sync(ctx, a.p, "")
	if err != nil {
		t.Fatal(err)
	}
	h.svc.SessionsEnded(ctx, []uuid.UUID{b.p.SessionID})
	res, err := h.svc.Query(ctx, a.p, QueryRequest{DeviceKeys: map[string][]string{boris.mxid: nil}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.DeviceKeys[boris.mxid]) != 0 {
		t.Fatalf("ended session still has keys: %v", res.DeviceKeys)
	}
	next, err := h.svc.Sync(ctx, a.p, start.NextBatch)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.DeviceLists.Changed) != 1 || next.DeviceLists.Changed[0] != boris.mxid {
		t.Fatalf("changed = %v, want boris", next.DeviceLists.Changed)
	}
}

func TestIdentityResetNeedsAStrongGrant(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	anna := h.user("anna")
	a := h.device(anna)
	h.reauth.weak = true

	if err := h.svc.UploadSigningKeys(ctx, a.p, h.crossSigning(anna).req); err != nil {
		t.Fatalf("first cross-signing upload: %v", err)
	}
	req := BackupVersionRequest{Algorithm: "m.megolm_backup.v1.curve25519-aes-sha2", AuthData: raw(t, map[string]any{"public_key": "pk1"})}
	v1, err := h.svc.CreateBackup(ctx, a.p, req)
	if err != nil {
		t.Fatalf("first backup: %v", err)
	}
	grant, err := h.svc.Reauthenticate(ctx, a.p, Reauth{Password: "secret"})
	if err != nil || grant.Strong {
		t.Fatalf("password-only grant %+v, err %v", grant, err)
	}
	if err = h.svc.UploadSigningKeys(ctx, a.p, h.crossSigning(anna).req); !errors.Is(err, ErrStrongReauth) {
		t.Fatalf("cross-signing replace under a weak grant: err = %v", err)
	}
	if _, err = h.svc.CreateBackup(ctx, a.p, req); !errors.Is(err, ErrStrongReauth) {
		t.Fatalf("backup replace under a weak grant: err = %v", err)
	}
	if err = h.svc.DeleteBackup(ctx, a.p, v1.Version, BackupDeleteRequest{Auth: &Reauth{Password: "secret"}}); !errors.Is(err, ErrStrongReauth) {
		t.Fatalf("backup delete with weak auth: err = %v", err)
	}
	resigned := BackupVersionRequest{Algorithm: req.Algorithm, AuthData: raw(t, map[string]any{"public_key": "pk1", "signatures": map[string]any{}})}
	if err = h.svc.UpdateBackup(ctx, a.p, v1.Version, resigned); err != nil {
		t.Fatalf("re-signing a backup needs no strong grant: %v", err)
	}

	h.reauth.weak = false
	if grant, err = h.svc.Reauthenticate(ctx, a.p, Reauth{Password: "secret"}); err != nil || !grant.Strong {
		t.Fatalf("strong grant %+v, err %v", grant, err)
	}
	if err = h.svc.UploadSigningKeys(ctx, a.p, h.crossSigning(anna).req); err != nil {
		t.Fatalf("cross-signing replace under a strong grant: %v", err)
	}
	v2, err := h.svc.CreateBackup(ctx, a.p, req)
	if err != nil || v2.Version == v1.Version {
		t.Fatalf("backup replace under a strong grant: %+v, err %v", v2, err)
	}
	if err = h.svc.DeleteBackup(ctx, a.p, v2.Version, BackupDeleteRequest{}); err != nil {
		t.Fatalf("backup delete under a strong grant: %v", err)
	}
}

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/e2ee"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/testenv"
)

type refuseReauth struct{}

func (refuseReauth) Reauthenticate(context.Context, int64, uuid.UUID, string, string, string) (time.Duration, error) {
	return 0, errors.New("no re-auth in the seed")
}

func (refuseReauth) ReauthGranted(context.Context, int64, uuid.UUID) (bool, error) { return false, nil }

func (refuseReauth) StrongReauthGranted(context.Context, int64, uuid.UUID) (bool, error) {
	return false, nil
}

func verifySignature(t *testing.T, raw json.RawMessage, mxid, keyID, public string) {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	sigs, _ := obj["signatures"].(map[string]any)
	byUser, _ := sigs[mxid].(map[string]any)
	sig, _ := byUser[keyID].(string)
	if sig == "" {
		t.Fatalf("no signature %s in %s", keyID, raw)
	}
	pub, err := base64.RawStdEncoding.DecodeString(public)
	if err != nil {
		t.Fatal(err)
	}
	sigBytes, err := base64.RawStdEncoding.DecodeString(sig)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := signedContent(obj)
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(pub, msg, sigBytes) {
		t.Fatalf("signature %s does not verify on %s", keyID, raw)
	}
}

func crossKeyPublic(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var k struct {
		Keys map[string]string `json:"keys"`
	}
	if err := json.Unmarshal(raw, &k); err != nil {
		t.Fatal(err)
	}
	for _, pub := range k.Keys {
		return pub
	}
	t.Fatalf("cross-signing key without a key: %s", raw)
	return ""
}

func TestE2EEGroupSeed(t *testing.T) {
	ctx := context.Background()
	store := testenv.Postgres(t)
	keys, err := e2ee.New(e2ee.Config{ServerName: "messenger-test"}, store.E2EE(), refuseReauth{}, quiet{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	opts := e2eeOptions{members: 30, senders: 3, heavy: 10, otks: 5, unready: 5, secret: "a load test secret"}
	s := &seeder{pg: store, keys: keys, server: "messenger-test", opts: opts}
	s.register = func(ctx context.Context, _ int, username, displayName string) (int64, error) {
		return s.silentUser(ctx, username, displayName)
	}
	first, err := s.seed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for i := range opts.silent() {
		want += opts.devicesOf(i)
	}
	if first.SeededDevices != want || first.HeavyMembers != 3 || len(first.Senders) != 3 || first.SwitchGroupID == "" {
		t.Fatalf("seed = %+v, want %d devices, 3 heavy members, 3 senders and a switch group", first, want)
	}

	silent := make([]int64, opts.silent())
	for i := range silent {
		u, err := store.Users().GetByUsername(ctx, fmt.Sprintf(allMembersFormat, i))
		if err != nil {
			t.Fatal(err)
		}
		silent[i] = u.ID
	}
	ready, err := keys.ReadyUsers(ctx, silent)
	if err != nil {
		t.Fatal(err)
	}
	if len(ready) != len(silent) {
		t.Fatalf("%d of %d silent members are ready", len(ready), len(silent))
	}

	owner, _ := strconv.ParseInt(first.Senders[0].ID, 10, 64)
	sess, err := store.Sessions().Create(ctx, postgres.NewSession{UserID: owner, RefreshTokenHash: "owner", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	viewer := e2ee.Principal{UserID: owner, SessionID: sess.ID}
	checkMembers := func(indexes ...int) {
		t.Helper()
		req := e2ee.QueryRequest{DeviceKeys: map[string][]string{}}
		for _, i := range indexes {
			req.DeviceKeys[s.mxid(silent[i])] = nil
		}
		res, err := keys.Query(ctx, viewer, req)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range indexes {
			mxid := s.mxid(silent[i])
			if got := len(res.DeviceKeys[mxid]); got != s.opts.devicesOf(i) {
				t.Fatalf("member %d has %d devices, want %d", i, got, s.opts.devicesOf(i))
			}
			master := crossKeyPublic(t, res.MasterKeys[mxid])
			verifySignature(t, res.SelfSigningKeys[mxid], mxid, "ed25519:"+master, master)
			ssk := crossKeyPublic(t, res.SelfSigningKeys[mxid])
			for dev, raw := range res.DeviceKeys[mxid] {
				verifySignature(t, raw, mxid, "ed25519:"+ssk, ssk)
				var d struct {
					Keys map[string]string `json:"keys"`
				}
				if err := json.Unmarshal(raw, &d); err != nil {
					t.Fatal(err)
				}
				verifySignature(t, raw, mxid, "ed25519:"+dev, d.Keys["ed25519:"+dev])
			}
		}
	}
	checkMembers(0, 3, 4)

	mxid := s.mxid(silent[3])
	q, err := keys.Query(ctx, viewer, e2ee.QueryRequest{DeviceKeys: map[string][]string{mxid: nil}})
	if err != nil {
		t.Fatal(err)
	}
	for dev, raw := range q.DeviceKeys[mxid] {
		claimed, err := keys.Claim(ctx, viewer, e2ee.ClaimRequest{OneTimeKeys: map[string]map[string]string{mxid: {dev: "signed_curve25519"}}})
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Keys map[string]string `json:"keys"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		if len(claimed.OneTimeKeys[mxid][dev]) != 1 {
			t.Fatalf("claim for %s: %+v", dev, claimed)
		}
		for _, k := range claimed.OneTimeKeys[mxid][dev] {
			verifySignature(t, k, mxid, "ed25519:"+dev, d.Keys["ed25519:"+dev])
		}
		break
	}

	s.opts.heavy = 20
	second, err := s.seed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second.EncryptedGroupID != first.EncryptedGroupID || second.SwitchGroupID != first.SwitchGroupID {
		t.Fatalf("second run made new groups: %+v, then %+v", first, second)
	}
	if second.HeavyMembers != 6 || second.SeededDevices != 3*heavyDevices-(1+3%2)-(1+4%2)-(1+5%2) {
		t.Fatalf("second run = %+v, want 6 heavy members and only the new devices", second)
	}
	checkMembers(3, 4, 5, 6)

	sw, _ := strconv.ParseInt(first.SwitchGroupID, 10, 64)
	pv, err := store.Chats().EncryptionPreview(ctx, sw)
	if err != nil {
		t.Fatal(err)
	}
	if pv.Members != opts.members || pv.NotReady != opts.unready+opts.senders {
		t.Fatalf("switch group preview = %d members, %d not ready; want %d and %d", pv.Members, pv.NotReady, opts.members, opts.unready+opts.senders)
	}
	g, _ := strconv.ParseInt(first.EncryptedGroupID, 10, 64)
	if pv, err = store.Chats().EncryptionPreview(ctx, g); err != nil || pv.Members != opts.members || pv.Chat.EncryptedSince == nil {
		t.Fatalf("encrypted group preview = %+v, %v; want %d members and encryption on", pv, err, opts.members)
	}

	var out bytes.Buffer
	if err := (&reporter{w: &out, pool: store.Pool(), pg: store}).run(ctx, second); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"## L54", "switch group (chat", "## L59", "ListE2EEPeersOfUser, viewer owner", "## L63", "Fullest devices"} {
		if !strings.Contains(out.String(), part) {
			t.Fatalf("report lacks %q:\n%s", part, out.String())
		}
	}

	real, err := store.Users().Create(ctx, "e2eload_real", "Real person", "$argon2id$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.silentUser(ctx, "e2eload_real", "Taken over"); err == nil {
		t.Fatal("the seed reused an account it did not create")
	}
	n, err := deleteSeeded(ctx, store, func(ctx context.Context, id int64) (postgres.DeletedAccount, error) {
		return store.Users().DeleteAccount(ctx, id)
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != opts.members+opts.unready {
		t.Fatalf("deleted %d accounts, want %d", n, opts.members+opts.unready)
	}
	var left int
	if err := store.Pool().QueryRow(ctx, `SELECT count(*) FROM users WHERE username LIKE 'e2eload\_%' AND id <> $1`, real.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d seeded accounts left (%v)", left, err)
	}
	if _, err := store.Users().GetByUsername(ctx, "e2eload_real"); err != nil {
		t.Fatalf("the delete took a real account with the prefix: %v", err)
	}
}

func TestE2EEOptions(t *testing.T) {
	ok := e2eeOptions{members: 1000, senders: 10, heavy: 5, otks: 50, unready: 300}
	if err := ok.validate(); err != nil {
		t.Fatal(err)
	}
	if ok.heavyMembers() != 50 || ok.devicesOf(0) != heavyDevices || ok.devicesOf(50) != 1 || ok.devicesOf(51) != 2 {
		t.Fatalf("1,000 members with 5 %% heavy: %d heavy, devices %d/%d/%d", ok.heavyMembers(), ok.devicesOf(0), ok.devicesOf(50), ok.devicesOf(51))
	}
	for _, bad := range []e2eeOptions{
		{members: 1001, senders: 10},
		{members: 10, senders: 10},
		{members: 10, senders: 0},
		{members: 10, senders: 1, heavy: 101},
		{members: 10, senders: 1, otks: 100},
		{members: 10, senders: 2, unready: 9},
	} {
		if bad.validate() == nil {
			t.Errorf("%+v passed validation", bad)
		}
	}
}

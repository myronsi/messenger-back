package e2ee

import (
	"context"
	"sync"
	"testing"
)

func TestOnReadyFiresWhenSetupIsComplete(t *testing.T) {
	for _, keysFirst := range []bool{true, false} {
		name := "backup first"
		if keysFirst {
			name = "keys first"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			ctx := context.Background()
			var mu sync.Mutex
			var fired []int64
			h.svc.OnReady(func(_ context.Context, userID int64) {
				mu.Lock()
				defer mu.Unlock()
				fired = append(fired, userID)
			})
			anna, boris := h.user("anna"), h.user("boris")
			a := h.device(anna)
			keys := func() {
				if err := h.svc.UploadSigningKeys(ctx, a.p, h.crossSigning(anna).req); err != nil {
					t.Fatal(err)
				}
			}
			backup := func() {
				req := BackupVersionRequest{Algorithm: "m.megolm_backup.v1.curve25519-aes-sha2", AuthData: raw(t, map[string]any{"public_key": "pk1"})}
				if _, err := h.svc.CreateBackup(ctx, a.p, req); err != nil {
					t.Fatal(err)
				}
			}
			if keysFirst {
				keys()
			} else {
				backup()
			}
			if len(fired) != 0 {
				t.Fatalf("ready after half the setup: %v", fired)
			}
			if keysFirst {
				backup()
			} else {
				keys()
			}
			if len(fired) != 1 || fired[0] != anna.id {
				t.Fatalf("fired = %v, want [%d]", fired, anna.id)
			}
			ready, err := h.svc.ReadyUsers(ctx, []int64{anna.id, boris.id, anna.id})
			if err != nil {
				t.Fatal(err)
			}
			if !ready[anna.id] || ready[boris.id] {
				t.Fatalf("ready = %v", ready)
			}
		})
	}
}

func TestOnReadyNeedsTheSelfSigningKey(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	var fired []int64
	h.svc.OnReady(func(_ context.Context, userID int64) { fired = append(fired, userID) })
	anna := h.user("anna")
	a := h.device(anna)
	cs := h.crossSigning(anna)
	if err := h.svc.UploadSigningKeys(ctx, a.p, SigningKeysRequest{MasterKey: cs.req.MasterKey}); err != nil {
		t.Fatal(err)
	}
	req := BackupVersionRequest{Algorithm: "m.megolm_backup.v1.curve25519-aes-sha2", AuthData: raw(t, map[string]any{"public_key": "pk1"})}
	if _, err := h.svc.CreateBackup(ctx, a.p, req); err != nil {
		t.Fatal(err)
	}
	if ready, err := h.svc.Ready(ctx, []int64{anna.id}); err != nil || ready || len(fired) != 0 {
		t.Fatalf("master key and backup only: ready %v, fired %v, err %v", ready, fired, err)
	}
	if err := h.svc.UploadSigningKeys(ctx, a.p, SigningKeysRequest{SelfSigningKey: cs.req.SelfSigningKey, UserSigningKey: cs.req.UserSigningKey}); err != nil {
		t.Fatal(err)
	}
	if ready, err := h.svc.Ready(ctx, []int64{anna.id}); err != nil || !ready || len(fired) != 1 || fired[0] != anna.id {
		t.Fatalf("after the self-signing key: ready %v, fired %v, err %v", ready, fired, err)
	}
	if err := h.svc.UploadSigningKeys(ctx, a.p, SigningKeysRequest{SelfSigningKey: cs.req.SelfSigningKey}); err != nil {
		t.Fatal(err)
	}
	if len(fired) != 1 {
		t.Fatalf("fired again for the same keys: %v", fired)
	}
}

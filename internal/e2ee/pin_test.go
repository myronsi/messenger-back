package e2ee

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestServerNamePin(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := h.svc.CheckServerName(ctx); err != nil {
		t.Fatalf("no stored keys: %v", err)
	}
	h.device(h.user("anna"))
	if err := h.svc.CheckServerName(ctx); err != nil {
		t.Fatalf("matching name: %v", err)
	}
	other, err := New(Config{ServerName: "messenger-staging"}, h.store.E2EE(), h.reauth, h.note, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = other.CheckServerName(ctx)
	if err == nil || !strings.Contains(err.Error(), `"messenger-staging"`) || !strings.Contains(err.Error(), `server "messenger"`) {
		t.Fatalf("mismatching name: %v", err)
	}
}

func TestServerNamePinChecksEveryStoredKey(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	anna := h.user("anna")
	a := h.device(anna)
	if err := h.svc.UploadSigningKeys(ctx, a.p, h.crossSigning(anna).req); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.Pool().Exec(ctx, `DELETE FROM e2ee_devices`); err != nil {
		t.Fatal(err)
	}
	other, err := New(Config{ServerName: "messenger-staging"}, h.store.E2EE(), h.reauth, h.note, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.CheckServerName(ctx); err == nil || !strings.Contains(err.Error(), `server "messenger"`) {
		t.Fatalf("cross-signing keys only: %v", err)
	}
	if err := h.svc.CheckServerName(ctx); err != nil {
		t.Fatalf("matching name: %v", err)
	}
	h.device(h.user("boris"))
	if _, err := h.store.Pool().Exec(ctx, `UPDATE e2ee_devices SET device_keys = jsonb_set(device_keys, '{user_id}', '"@boris:old-name"')`); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.CheckServerName(ctx); err == nil || !strings.Contains(err.Error(), `server "old-name"`) {
		t.Fatalf("one device of another server: %v", err)
	}
}

func TestFirstCrossSigningUploadWhileStopped(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	anna, boris := h.user("anna"), h.user("boris")
	a, b := h.device(anna), h.device(boris)
	csB := h.crossSigning(boris)
	if err := h.svc.UploadSigningKeys(ctx, b.p, csB.req); err != nil {
		t.Fatal(err)
	}
	h.svc.SetOnboardingStopped(true)
	if err := h.svc.UploadSigningKeys(ctx, a.p, h.crossSigning(anna).req); !errors.Is(err, ErrOnboardingClosed) {
		t.Fatalf("first upload: %v", err)
	}
	if err := h.svc.UploadSigningKeys(ctx, b.p, csB.req); err != nil {
		t.Fatalf("set-up user: %v", err)
	}
	if !h.svc.OnboardingStopped() {
		t.Fatal("state")
	}
	stopped, err := New(Config{ServerName: "messenger", OnboardingStopped: true}, h.store.E2EE(), h.reauth, h.note, nil)
	if err != nil || !stopped.OnboardingStopped() {
		t.Fatalf("from config: %v", err)
	}
}

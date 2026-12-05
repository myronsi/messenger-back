package e2ee

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/myronsi/messenger-back/internal/testenv"
)

func TestInboxCapDefaultsAndLowerConfig(t *testing.T) {
	def := Config{}.withDefaults()
	if def.InboxEntries != 10_000 || def.InboxBytes != 64<<20 || def.MaxFromPeer != 200 {
		t.Fatalf("defaults: entries %d bytes %d per sender %d", def.InboxEntries, def.InboxBytes, def.MaxFromPeer)
	}

	var logs bytes.Buffer
	store := testenv.Postgres(t)
	svc, err := New(Config{ServerName: "messenger", InboxEntries: 2}, store.E2EE(), &fakeReauth{password: "secret"}, &recorder{}, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, store: store, svc: svc, note: &recorder{}}
	anna, boris := h.user("anna"), h.user("boris")
	h.direct(anna, boris)
	a, b := h.device(anna), h.device(boris)
	ctx := context.Background()
	for i := range 3 {
		err := svc.SendToDevice(ctx, a.p, "m.room.encrypted", "txn"+strconv.Itoa(i), ToDeviceRequest{Messages: map[string]map[string]json.RawMessage{
			boris.mxid: {"*": raw(t, map[string]any{"n": i})},
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.Sync(ctx, b.p, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ToDevice.Events) != 2 {
		t.Fatalf("inbox with a cap of 2 holds %d", len(got.ToDevice.Events))
	}
	if !strings.Contains(logs.String(), "e2ee to-device inbox full") {
		t.Fatalf("no warning for the dropped message: %s", logs.String())
	}
}

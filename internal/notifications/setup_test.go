package notifications

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/chats"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

type setupDevices struct {
	prefs   map[int64]postgres.NotificationPreferences
	devices map[int64][]postgres.NotificationDevice
}

func (d setupDevices) Preferences(_ context.Context, userID int64) (postgres.NotificationPreferences, error) {
	return d.prefs[userID], nil
}

func (d setupDevices) UserDevices(_ context.Context, userID int64) ([]postgres.NotificationDevice, error) {
	return d.devices[userID], nil
}

func (d setupDevices) RemoveDevice(context.Context, uuid.UUID) error { return nil }

type setupDelivery struct {
	mu   sync.Mutex
	sent map[uuid.UUID]Payload
}

func (d *setupDelivery) Send(_ context.Context, dev postgres.NotificationDevice, p Payload) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sent[dev.ID] = p
	return nil
}

func TestSetupNeededPushRespectsSettingsOnly(t *testing.T) {
	quiet, preview, plain := uuid.New(), uuid.New(), uuid.New()
	devices := setupDevices{
		prefs: map[int64]postgres.NotificationPreferences{
			1: {Enabled: false, Previews: true},
			2: {Enabled: true, Previews: true, Sound: true},
			3: {Enabled: true},
		},
		devices: map[int64][]postgres.NotificationDevice{
			1: {{ID: quiet, Platform: "web"}},
			2: {{ID: preview, Platform: "web"}},
			3: {{ID: plain, Platform: "web"}},
		},
	}
	out := &setupDelivery{sent: map[uuid.UUID]Payload{}}
	var group sync.WaitGroup
	p := &SetupPusher{Devices: devices, Sender: out, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Group: &group,
		Now: func() time.Time { return time.Unix(1000, 0) }}
	p.SetupNeeded(context.Background(), chats.SetupNotice{ChatID: 77, ChatName: "Team 🚀", ActorName: "Anna", UserIDs: []int64{1, 2, 3}})
	group.Wait()

	if _, ok := out.sent[quiet]; ok {
		t.Fatal("push sent to a user who turned notifications off")
	}
	got := out.sent[preview]
	if got.Kind != SetupNeededKind || got.ChatID != "77" || got.UserID != "2" || !got.Preview || !got.Sound || !strings.Contains(got.Title, "Team") || !strings.HasPrefix(got.Body, "Anna ") {
		t.Fatalf("preview payload: %+v", got)
	}
	if got.topic() != "e2ee-setup-77" {
		t.Fatalf("topic = %s", got.topic())
	}
	if got.ExpiresAt != time.Unix(1000, 0).Add(setupNeededLifetime).Unix() {
		t.Fatalf("expires_at = %d", got.ExpiresAt)
	}
	hidden := out.sent[plain]
	if hidden.Preview || hidden.Title != "Messenger" || strings.Contains(hidden.Body, "Anna") || strings.Contains(hidden.Body, "Team") {
		t.Fatalf("payload without previews: %+v", hidden)
	}
}

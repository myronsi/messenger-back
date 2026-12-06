package realtime

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/google/uuid"
)

type sessionsBus struct {
	mu    sync.Mutex
	calls int
	got   map[uuid.UUID]int64
}

func (b *sessionsBus) PublishEach(_ context.Context, payloads map[int64][]byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	for uid, p := range payloads {
		var fr frame
		if err := json.Unmarshal(p, &fr); err != nil || fr.Session == nil {
			return err
		}
		if _, dup := b.got[*fr.Session]; dup {
			b.got[*fr.Session] = -1
			continue
		}
		b.got[*fr.Session] = uid
	}
	return nil
}

func (b *sessionsBus) Broadcast(context.Context, []byte) error { return nil }

func TestE2EESessionsNudgeEveryDeviceInFewPublishes(t *testing.T) {
	bus := &sessionsBus{got: map[uuid.UUID]int64{}}
	f := NewFanout(FanoutDeps{Bus: bus})
	recipients := map[uuid.UUID]int64{}
	for uid := int64(1); uid <= 120; uid++ {
		for range 2 {
			recipients[uuid.New()] = uid
		}
	}
	for range 10 {
		recipients[uuid.New()] = 500
	}
	f.E2EESessions(context.Background(), recipients)
	if bus.calls != 10 {
		t.Fatalf("%d publishes for %d devices, want 10 (the most devices of one user)", bus.calls, len(recipients))
	}
	if len(bus.got) != len(recipients) {
		t.Fatalf("nudged %d of %d devices", len(bus.got), len(recipients))
	}
	for session, uid := range recipients {
		if bus.got[session] != uid {
			t.Fatalf("device %s: got user %d, want %d (-1: nudged twice)", session, bus.got[session], uid)
		}
	}
}

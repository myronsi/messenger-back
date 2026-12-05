package realtime

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/myronsi/messenger-back/internal/ids"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/testenv"
	"github.com/myronsi/messenger-back/internal/users"
)

type countingBus struct {
	mu    sync.Mutex
	last  map[int64]string
	count map[int64]int
}

func (b *countingBus) PublishEach(_ context.Context, payloads map[int64][]byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for uid, p := range payloads {
		b.last[uid] = string(p)
		b.count[uid]++
	}
	return nil
}

func (b *countingBus) Broadcast(context.Context, []byte) error { return nil }

func TestSealedPollUpdatesAreFlushedOncePerPoll(t *testing.T) {
	pg := testenv.Postgres(t)
	ctx := context.Background()
	user := func(name string) int64 {
		u, err := pg.Users().Register(ctx, name, name, "hash")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	owner, bob, carol := user("owner_sp"), user("bob_sp"), user("carol_sp")
	group, err := pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: owner, Name: "G", MemberIDs: []int64{bob, carol}})
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("r", 43)
	if err := pg.Polls().CreateSealedPoll(ctx, postgres.Poll{MessageID: 80, ChatID: group.ID, CreatorID: owner, Anonymous: true, RevealKey: &key}); err != nil {
		t.Fatal(err)
	}
	vote := strings.Repeat("A", 107)
	if _, _, err := pg.Polls().SealedVote(ctx, 80, bob, bytes.Repeat([]byte{1}, 16), &vote, time.Now()); err != nil {
		t.Fatal(err)
	}

	bus := &countingBus{last: map[int64]string{}, count: map[int64]int{}}
	gen, _ := ids.NewGenerator(1)
	members := func(context.Context, int64) ([]int64, error) { return []int64{owner, bob, carol}, nil }
	f := NewFanout(FanoutDeps{Bus: bus, Directory: users.NewDirectory(pg, nil, "/api/v2"), Store: pg, IDs: gen, BasePath: "/api/v2", Members: members})
	f.PollChangedLater(ctx, group.ID, 80)
	f.PollChangedLater(ctx, group.ID, 80)
	if len(bus.count) != 0 {
		t.Fatal("a batched update went out before the flush")
	}
	f.FlushPostStats(ctx)
	f.FlushPostStats(ctx)

	event := func(uid int64) map[string]any {
		if bus.count[uid] != 1 {
			t.Fatalf("user %d got %d updates", uid, bus.count[uid])
		}
		var fr frame
		if err := json.Unmarshal([]byte(bus.last[uid]), &fr); err != nil {
			t.Fatal(err)
		}
		var ev struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(fr.Event, &ev); err != nil || ev.Type != "poll_updated" || ev.Data["poll"] != nil {
			t.Fatalf("event %s %v", fr.Event, err)
		}
		sp, _ := ev.Data["sealed_poll"].(map[string]any)
		if sp == nil {
			t.Fatalf("no sealed_poll in %s", fr.Event)
		}
		return sp
	}
	if sp := event(bob); sp["reveal_key"] != key || sp["my_vote"] != vote || sp["total_voters"] != float64(1) {
		t.Fatalf("voter's update %v", sp)
	}
	if sp := event(carol); sp["reveal_key"] != nil || sp["total_voters"] != nil || sp["votes_visible"] != false {
		t.Fatalf("non-voter's update %v", sp)
	}
	event(owner)
}

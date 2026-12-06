package realtime

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/store/redis"
	"github.com/myronsi/messenger-back/internal/testenv"
)

func TestE2EESessionsTimingOverRedis(t *testing.T) {
	rs, prefix := testenv.Redis(t)
	bus, err := redis.NewBus(rs.Client(), redis.BusOptions{Prefix: prefix, Handler: func(int64, []byte) {}})
	if err != nil {
		t.Fatal(err)
	}
	f := NewFanout(FanoutDeps{Bus: bus})
	recipients := map[uuid.UUID]int64{}
	for uid := int64(1); uid <= 125; uid++ {
		recipients[uuid.New()] = uid
		recipients[uuid.New()] = uid
	}
	ctx := context.Background()
	raw, _ := f.encode(eventE2EESync, 0, struct{}{}, "")
	best := func(fn func()) time.Duration {
		d := time.Hour
		for range 5 {
			t0 := time.Now()
			fn()
			d = min(d, time.Since(t0))
		}
		return d
	}
	old := best(func() {
		for session, uid := range recipients {
			sid := session
			f.publish(ctx, map[int64]frame{uid: {Kind: kindEvent, Session: &sid, Event: raw}})
		}
	})
	now := best(func() { f.E2EESessions(ctx, recipients) })
	t.Logf("250 devices of 125 users: one publish per device %v, rounds %v", old, now)
}

package redis

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestThreadWatchAndSlowMode(t *testing.T) {
	s, prefix := testStore(t)
	ctx := context.Background()
	w := NewThreadWatch(s.Client(), prefix)
	now := time.Now()
	w.now = func() time.Time { return now }
	for _, uid := range []int64{7, 8} {
		if err := w.Open(ctx, 1, 100, uid); err != nil {
			t.Fatal(err)
		}
	}
	viewers, err := w.Viewers(ctx, 1, 100)
	slices.Sort(viewers)
	if err != nil || !slices.Equal(viewers, []int64{7, 8}) {
		t.Fatalf("viewers: %v %v", viewers, err)
	}
	if other, _ := w.Viewers(ctx, 1, 101); len(other) != 0 {
		t.Fatalf("another thread: %v", other)
	}
	if err := w.Close(ctx, 1, 100, 7); err != nil {
		t.Fatal(err)
	}
	if viewers, _ := w.Viewers(ctx, 1, 100); !slices.Equal(viewers, []int64{8}) {
		t.Fatalf("after close: %v", viewers)
	}
	now = now.Add(ThreadViewTTL + time.Second)
	if viewers, _ := w.Viewers(ctx, 1, 100); len(viewers) != 0 {
		t.Fatalf("an expired viewer: %v", viewers)
	}

	slow := NewSlowMode(s.Client(), prefix)
	if ok, err := slow.Allow(ctx, 1, 7, time.Minute); err != nil || !ok {
		t.Fatalf("first comment: %v %v", ok, err)
	}
	if ok, _ := slow.Allow(ctx, 1, 7, time.Minute); ok {
		t.Fatal("second comment within the interval")
	}
	if ok, _ := slow.Allow(ctx, 2, 7, time.Minute); !ok {
		t.Fatal("slow mode leaked into another channel")
	}
}

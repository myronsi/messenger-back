package redis

import (
	"context"
	"testing"
)

func TestMarker(t *testing.T) {
	s, prefix := testStore(t)
	ctx := context.Background()
	m := NewMarker(s.Client(), prefix, "search:encrypted-dropped:v1")
	if set, err := m.IsSet(ctx); err != nil || set {
		t.Fatalf("new marker: %v %v", set, err)
	}
	if err := m.Set(ctx); err != nil {
		t.Fatal(err)
	}
	if set, err := m.IsSet(ctx); err != nil || !set {
		t.Fatalf("after set: %v %v", set, err)
	}
	if ttl := s.Client().TTL(ctx, prefix+"search:encrypted-dropped:v1").Val(); ttl >= 0 {
		t.Fatalf("the marker must not expire: %v", ttl)
	}
	if set, _ := NewMarker(s.Client(), prefix, "other").IsSet(ctx); set {
		t.Fatal("another key is not set")
	}
}

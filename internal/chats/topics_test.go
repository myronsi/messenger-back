package chats

import (
	"slices"
	"testing"
)

func TestNormalizeTag(t *testing.T) {
	for raw, want := range map[string]string{"#Game Dev": "gamedev", "  Music ": "music", "Новости": "новости", "über-cool": "übercool", "k8s": "k8s"} {
		if got, ok := NormalizeTag(raw); !ok || got != want {
			t.Fatalf("%q: %q %v, want %q", raw, got, ok, want)
		}
	}
	for _, bad := range []string{"", "#", "!!!", "abcdefghijklmnopqrstuvwxyz"} {
		if _, ok := NormalizeTag(bad); ok {
			t.Fatalf("%q accepted", bad)
		}
	}
	tags, err := normalizeTags([]string{"Go", "#go", "Rust"})
	if err != nil || !slices.Equal(tags, []string{"go", "rust"}) {
		t.Fatalf("duplicates: %v %v", tags, err)
	}
	if _, err := normalizeTags([]string{"a", "b", "c", "d", "e", "f"}); err == nil {
		t.Fatal("six tags accepted")
	}
}

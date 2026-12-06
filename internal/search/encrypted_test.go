package search_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/myronsi/messenger-back/internal/events"
	"github.com/myronsi/messenger-back/internal/search"
	"github.com/myronsi/messenger-back/internal/store/redis"
	"github.com/myronsi/messenger-back/internal/testenv"
)

func encryptionEntry(chat int64, at time.Time) redis.Entry {
	return redis.Entry{ID: "1-0", Fields: map[string]string{
		"type": events.EncryptionEnabled, "chat_id": strconv.FormatInt(chat, 10), "at": strconv.FormatInt(at.UnixMilli(), 10),
	}}
}

func TestEncryptionEnabledDropsTheChatTwice(t *testing.T) {
	e := newEnv(t)
	e.in.WithGrace(time.Minute)
	alice, bob := e.user("alice"), e.user("bob")
	chat, other := e.chat(alice, bob), e.chat(alice, e.user("carol"))
	e.send(chat, alice, "plain secret")
	e.send(other, alice, "plain elsewhere")
	if hits := e.find(alice, search.Query{Text: "plain"}); len(hits) != 2 {
		t.Fatalf("before: %v", contents(hits))
	}

	switched := time.Now()
	err := e.in.Handle(context.Background(), encryptionEntry(chat, switched))
	var later redis.RetryLater
	if !errors.As(err, &later) || later.After <= 0 || later.After > time.Minute {
		t.Fatalf("first pass: %v", err)
	}
	if hits := e.find(alice, search.Query{Text: "plain"}); len(hits) != 1 || *hits[0].Message.Content != "plain elsewhere" {
		t.Fatalf("after the first pass: %v", contents(hits))
	}

	e.send(chat, bob, "plain in flight")
	if err := e.in.Handle(context.Background(), encryptionEntry(chat, switched.Add(-2*time.Minute))); err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if hits := e.find(bob, search.Query{Text: "plain"}); len(hits) != 0 {
		t.Fatalf("after the grace period: %v", contents(hits))
	}
}

type marker struct{ set bool }

func (m *marker) IsSet(context.Context) (bool, error) { return m.set, nil }

func (m *marker) Set(context.Context) error {
	m.set = true
	return nil
}

type countingChats struct {
	search.EncryptedChats
	calls int
}

func (c *countingChats) EncryptedChatIDs(ctx context.Context, afterID int64, limit int) ([]int64, error) {
	c.calls++
	return c.EncryptedChats.EncryptedChatIDs(ctx, afterID, limit)
}

func TestEncryptedChatsBackfillRunsOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice, bob := e.user("alice"), e.user("bob")
	switched, plain := e.chat(alice, bob), e.chat(alice, e.user("carol"))
	e.send(switched, alice, "old words")
	e.send(plain, alice, "old words too")
	if _, _, err := e.pg.Chats().Encrypt(ctx, switched); err != nil {
		t.Fatal(err)
	}
	if hits := e.find(alice, search.Query{Text: "old"}); len(hits) != 2 {
		t.Fatalf("before: %v", contents(hits))
	}

	chats := &countingChats{EncryptedChats: e.pg.Chats()}
	m := &marker{}
	n, err := e.in.DropEncryptedChats(ctx, chats, m)
	if err != nil || n != 1 || !m.set {
		t.Fatalf("backfill: %d %v %v", n, err, m.set)
	}
	if hits := e.find(alice, search.Query{Text: "old"}); len(hits) != 1 || *hits[0].Message.Content != "old words too" {
		t.Fatalf("after the backfill: %v", contents(hits))
	}
	calls := chats.calls
	if n, err := e.in.DropEncryptedChats(ctx, chats, m); err != nil || n != 0 || chats.calls != calls {
		t.Fatalf("second start: %d %v, %d queries", n, err, chats.calls-calls)
	}

	rd, prefix := testenv.Redis(t)
	stored := redis.NewMarker(rd.Client(), prefix, "search:encrypted-dropped:v1")
	if n, err := e.in.DropEncryptedChats(ctx, chats, stored); err != nil || n != 1 {
		t.Fatalf("with the redis marker: %d %v", n, err)
	}
	if set, err := stored.IsSet(ctx); err != nil || !set {
		t.Fatalf("redis marker: %v %v", set, err)
	}
}

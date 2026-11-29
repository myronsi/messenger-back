package realtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/myronsi/messenger-back/internal/ids"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
	"github.com/myronsi/messenger-back/internal/testenv"
	"github.com/myronsi/messenger-back/internal/users"
)

func TestChannelPostIsRenderedOnceForOnlineSubscribers(t *testing.T) {
	pg := testenv.Postgres(t)
	ctx := context.Background()
	user := func(name string) int64 {
		u, err := pg.Users().Register(ctx, name, name, "hash")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	owner, bob, carol, dave := user("owner"), user("bob"), user("carol"), user("dave")
	if err := pg.Social().SetContactName(ctx, bob, owner, "Boss"); err != nil {
		t.Fatal(err)
	}
	channel, err := pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: owner, Name: "News", Mode: postgres.ModeChannel, MemberIDs: []int64{bob, carol, dave}})
	if err != nil {
		t.Fatal(err)
	}

	bus := &capturedBus{sent: map[int64]string{}}
	gen, _ := ids.NewGenerator(1)
	online := func(_ context.Context, userIDs ...int64) (map[int64]bool, error) {
		out := map[int64]bool{}
		for _, uid := range userIDs {
			out[uid] = uid != dave
		}
		return out, nil
	}
	f := NewFanout(FanoutDeps{Bus: bus, Directory: users.NewDirectory(pg, nil, "/api/v2"), Store: pg, IDs: gen, BasePath: "/api/v2", Online: online})
	text := "hello subscribers"
	f.ChannelPostCreated(ctx, scylla.Message{ChatID: channel.ID, ID: 20, SenderID: &owner, Type: scylla.TypeText, Content: &text}, []int64{owner, bob, carol, dave}, "tmp-1")

	if _, ok := bus.sent[dave]; ok {
		t.Fatal("an offline subscriber got a publish")
	}
	if bus.sent[bob] == "" || bus.sent[bob] != bus.sent[carol] {
		t.Fatalf("subscribers got different payloads:\nbob:   %s\ncarol: %s", bus.sent[bob], bus.sent[carol])
	}
	if strings.Contains(bus.sent[bob], "Boss") {
		t.Fatalf("a subscriber's contact name leaked into the shared post: %s", bus.sent[bob])
	}
	if strings.Contains(bus.sent[bob], "tmp-1") {
		t.Fatalf("the sender's client_temp_id went to subscribers: %s", bus.sent[bob])
	}
	if !strings.Contains(bus.sent[owner], "tmp-1") {
		t.Fatalf("the sender's own copy has no client_temp_id: %s", bus.sent[owner])
	}
	var fr frame
	if err := json.Unmarshal([]byte(bus.sent[bob]), &fr); err != nil || fr.Kind != kindEvent || fr.ChatID != channel.ID {
		t.Fatalf("frame: %+v %v", fr, err)
	}
}

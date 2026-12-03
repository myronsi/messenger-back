package realtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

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
	if !strings.Contains(bus.sent[bob], `"sender":null`) {
		t.Fatalf("an unsigned channel post names its author: %s", bus.sent[bob])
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

func TestPostStatsAreMergedAndSentToOnlineSubscribers(t *testing.T) {
	pg := testenv.Postgres(t)
	ctx := context.Background()
	user := func(name string) int64 {
		u, err := pg.Users().Register(ctx, name, name, "hash")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	owner, bob, carol := user("owner"), user("bob"), user("carol")
	channel, err := pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: owner, Name: "News", Mode: postgres.ModeChannel, MemberIDs: []int64{bob, carol}})
	if err != nil {
		t.Fatal(err)
	}
	stats := pg.ChannelStats()
	if err := stats.AddViews(ctx, channel.ID, []int64{40, 41}); err != nil {
		t.Fatal(err)
	}
	if err := stats.AddViews(ctx, channel.ID, []int64{40}); err != nil {
		t.Fatal(err)
	}
	if _, err := stats.AddReaction(ctx, channel.ID, 40, bob, "👍", time.Now()); err != nil {
		t.Fatal(err)
	}

	bus := &capturedBus{sent: map[int64]string{}}
	gen, _ := ids.NewGenerator(1)
	members := func(context.Context, int64) ([]int64, error) { return []int64{owner, bob, carol}, nil }
	online := func(_ context.Context, userIDs ...int64) (map[int64]bool, error) {
		out := map[int64]bool{}
		for _, uid := range userIDs {
			out[uid] = uid != carol
		}
		return out, nil
	}
	f := NewFanout(FanoutDeps{Bus: bus, Directory: users.NewDirectory(pg, nil, "/api/v2"), Store: pg, IDs: gen, BasePath: "/api/v2", Online: online, Members: members})
	f.PostStatsChanged(ctx, channel.ID, []int64{40})
	f.PostStatsChanged(ctx, channel.ID, []int64{40, 41})
	f.FlushPostStats(ctx)

	if _, ok := bus.sent[carol]; ok {
		t.Fatal("an offline subscriber got post_stats")
	}
	var fr frame
	if err := json.Unmarshal([]byte(bus.sent[bob]), &fr); err != nil {
		t.Fatal(err)
	}
	var ev struct {
		Type string `json:"type"`
		Data struct {
			Items []struct {
				MessageID      string `json:"message_id"`
				ViewCount      int    `json:"view_count"`
				ReactionCounts []struct {
					Emoji string `json:"emoji"`
					Count int    `json:"count"`
				} `json:"reaction_counts"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(fr.Event, &ev); err != nil || ev.Type != "post_stats" || len(ev.Data.Items) != 2 {
		t.Fatalf("event: %s %v", fr.Event, err)
	}
	first := ev.Data.Items[0]
	if first.MessageID != "40" || first.ViewCount != 2 || len(first.ReactionCounts) != 1 || first.ReactionCounts[0].Count != 1 {
		t.Fatalf("first item: %+v", first)
	}
	if bus.sent[owner] != bus.sent[bob] {
		t.Fatal("subscribers got different post_stats")
	}
	if strings.Contains(string(fr.Event), "user_id") {
		t.Fatalf("post_stats names who reacted: %s", fr.Event)
	}
	bus.sent = map[int64]string{}
	f.FlushPostStats(ctx)
	if len(bus.sent) != 0 {
		t.Fatalf("a flush without changes published: %v", bus.sent)
	}
}

func TestCommentsGoOnlyToOpenThreads(t *testing.T) {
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
	channel, err := pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: owner, Name: "News", Mode: postgres.ModeChannel, MemberIDs: []int64{bob, carol, dave}})
	if err != nil {
		t.Fatal(err)
	}
	root := int64(50)
	if err := pg.ChannelComments().Added(ctx, channel.ID, []int64{root}); err != nil {
		t.Fatal(err)
	}
	bus := &capturedBus{sent: map[int64]string{}}
	gen, _ := ids.NewGenerator(1)
	threads := func(_ context.Context, chatID, rootID int64) ([]int64, error) {
		if chatID == channel.ID && rootID == root {
			return []int64{carol}, nil
		}
		return nil, nil
	}
	members := func(context.Context, int64) ([]int64, error) { return []int64{owner, bob, carol, dave}, nil }
	f := NewFanout(FanoutDeps{Bus: bus, Directory: users.NewDirectory(pg, nil, "/api/v2"), Store: pg, IDs: gen, BasePath: "/api/v2", Threads: threads, Members: members})
	text := "first!"
	c := scylla.Message{ChatID: channel.ID, ID: 51, SenderID: &bob, Type: scylla.TypeText, Content: &text, ThreadRootID: &root}
	f.CommentCreated(ctx, c, "tmp-c")
	if _, ok := bus.sent[dave]; ok {
		t.Fatal("a subscriber without the thread open got the comment")
	}
	if !strings.Contains(bus.sent[carol], `"thread_root_id":"50"`) || strings.Contains(bus.sent[carol], "tmp-c") {
		t.Fatalf("thread viewer: %s", bus.sent[carol])
	}
	if !strings.Contains(bus.sent[bob], "tmp-c") {
		t.Fatalf("the author's own copy: %s", bus.sent[bob])
	}

	bus.sent = map[int64]string{}
	f.PostStatsChanged(ctx, channel.ID, []int64{root})
	f.FlushPostStats(ctx)
	if !strings.Contains(bus.sent[dave], `"comment_count":1`) || !strings.Contains(bus.sent[dave], `"comments_enabled":true`) {
		t.Fatalf("post stats with the comment count: %s", bus.sent[dave])
	}
}

func TestPollCountsGoToOnlineVotersOnce(t *testing.T) {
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
	channel, err := pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: owner, Name: "News", Mode: postgres.ModeChannel, MemberIDs: []int64{bob, carol, dave}})
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.Polls().CreatePoll(ctx, postgres.Poll{MessageID: 60, ChatID: channel.ID, CreatorID: owner, Question: "Q", Options: []string{"A", "B"}, Anonymous: true}); err != nil {
		t.Fatal(err)
	}
	for uid, opt := range map[int64]int{bob: 0, dave: 1} {
		if _, _, err := pg.Polls().Vote(ctx, 60, uid, []int{opt}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	bus := &capturedBus{sent: map[int64]string{}}
	gen, _ := ids.NewGenerator(1)
	members := func(context.Context, int64) ([]int64, error) { return []int64{owner, bob, carol, dave}, nil }
	online := func(_ context.Context, userIDs ...int64) (map[int64]bool, error) {
		out := map[int64]bool{}
		for _, uid := range userIDs {
			out[uid] = uid != dave
		}
		return out, nil
	}
	f := NewFanout(FanoutDeps{Bus: bus, Directory: users.NewDirectory(pg, nil, "/api/v2"), Store: pg, IDs: gen, BasePath: "/api/v2", Online: online, Members: members})
	f.PollCountsChanged(ctx, channel.ID, []int64{60})
	f.PollCountsChanged(ctx, channel.ID, []int64{60})
	f.FlushPostStats(ctx)

	if _, ok := bus.sent[carol]; ok {
		t.Fatal("a subscriber who did not vote got the counts")
	}
	if _, ok := bus.sent[dave]; ok {
		t.Fatal("an offline voter got the counts")
	}
	if bus.sent[bob] == "" || bus.sent[bob] != bus.sent[owner] {
		t.Fatalf("voter and creator got different counts:\nbob:   %s\nowner: %s", bus.sent[bob], bus.sent[owner])
	}
	var fr frame
	if err := json.Unmarshal([]byte(bus.sent[bob]), &fr); err != nil {
		t.Fatal(err)
	}
	var ev struct {
		Type string `json:"type"`
		Data struct {
			MessageID    string `json:"message_id"`
			TotalVoters  int    `json:"total_voters"`
			OptionCounts []int  `json:"option_counts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(fr.Event, &ev); err != nil || ev.Type != "poll_counts" || ev.Data.MessageID != "60" || ev.Data.TotalVoters != 2 || len(ev.Data.OptionCounts) != 2 || ev.Data.OptionCounts[1] != 1 {
		t.Fatalf("event: %s %v", fr.Event, err)
	}
	if strings.Contains(string(fr.Event), "my_votes") {
		t.Fatalf("shared counts carry personal votes: %s", fr.Event)
	}

	if _, _, err := pg.Polls().ClosePoll(ctx, 60, &owner, time.Now()); err != nil {
		t.Fatal(err)
	}
	bus.sent = map[int64]string{}
	f.PollCountsChanged(ctx, channel.ID, []int64{60})
	f.FlushPostStats(ctx)
	if bus.sent[carol] == "" {
		t.Fatal("a closed poll's counts did not reach a subscriber who did not vote")
	}
}

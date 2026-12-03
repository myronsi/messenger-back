package messages_test

import (
	"context"
	"slices"
	"testing"

	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

func (r *recorder) PollChanged(_ context.Context, _, _ int64, recipients []int64) {
	r.mu.Lock()
	r.polls = append(r.polls, recipients)
	r.mu.Unlock()
}

func (r *recorder) PollCountsChanged(_ context.Context, _ int64, messageIDs []int64) {
	r.mu.Lock()
	r.pollCounts = append(r.pollCounts, messageIDs...)
	r.mu.Unlock()
}

func TestChannelVotesAreBatchedAsCounts(t *testing.T) {
	f := newFixture(t)
	rec := f.rec
	ctx := context.Background()
	owner, bob, carol := f.user("owner"), f.user("bob"), f.user("carol")
	poll := func(chatID int64, temp string) int64 {
		t.Helper()
		s, err := f.svc.Send(ctx, messages.SendRequest{ChatID: chatID, SenderID: owner, ClientTempID: temp, Type: scylla.TypePoll,
			Poll: &messages.PollInput{Question: "Q", Options: []string{"A", "B"}, Anonymous: true}})
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		return s.Message.ID
	}

	channel, err := f.pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: owner, Name: "News", Mode: postgres.ModeChannel, MemberIDs: []int64{bob, carol}})
	if err != nil {
		t.Fatal(err)
	}
	inChannel := poll(channel.ID, "p-1")
	if _, err := f.svc.Vote(ctx, bob, channel.ID, inChannel, []int{0}); err != nil {
		t.Fatalf("vote: %v", err)
	}
	if len(rec.polls) != 1 || !slices.Equal(rec.polls[0], []int64{bob}) {
		t.Fatalf("poll_updated in a channel went to %v, want only the voter", rec.polls)
	}
	if !slices.Equal(rec.pollCounts, []int64{inChannel}) {
		t.Fatalf("counts queued: %v", rec.pollCounts)
	}

	group, err := f.pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: owner, Name: "Team", MemberIDs: []int64{bob, carol}})
	if err != nil {
		t.Fatal(err)
	}
	inGroup := poll(group.ID, "p-2")
	rec.polls, rec.pollCounts = nil, nil
	if _, err := f.svc.Vote(ctx, bob, group.ID, inGroup, []int{1}); err != nil {
		t.Fatalf("group vote: %v", err)
	}
	if len(rec.polls) != 1 || len(rec.polls[0]) != 3 || len(rec.pollCounts) != 0 {
		t.Fatalf("a group vote: changed %v counts %v", rec.polls, rec.pollCounts)
	}
}

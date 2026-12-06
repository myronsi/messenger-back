package messages_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

func (r *recorder) PollChangedLater(_ context.Context, _, messageID int64) {
	r.mu.Lock()
	r.later = append(r.later, messageID)
	r.mu.Unlock()
}

func sealedCiphertext(fill byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{fill}, messages.SealedVoteBytes))
}

type sealedEnv struct {
	f      *fixture
	device uuid.UUID
}

func (e sealedEnv) poll(chatID, sender int64, temp string, p messages.SealedPollInput) (scylla.Message, error) {
	env := envelope(e.device, temp)
	sent, err := e.f.svc.Send(context.Background(), messages.SendRequest{ChatID: chatID, SenderID: sender, ClientTempID: temp, Type: scylla.TypePoll, Encrypted: &env, SessionID: e.device, FrankingCommitment: testCommitment, SealedPoll: &p})
	return sent.Message, err
}

func (e sealedEnv) mustPoll(chatID, sender int64, temp string, p messages.SealedPollInput) int64 {
	e.f.t.Helper()
	m, err := e.poll(chatID, sender, temp, p)
	if err != nil {
		e.f.t.Fatalf("sealed poll: %v", err)
	}
	return m.ID
}

func (e sealedEnv) vote(user, chatID, messageID int64, c *string) (messages.PollView, error) {
	return e.f.svc.VoteSealed(context.Background(), user, chatID, messageID, c)
}

func (e sealedEnv) votes(user, chatID, messageID int64, after int) messages.SealedVotesPage {
	e.f.t.Helper()
	page, err := e.f.svc.SealedVotes(context.Background(), user, chatID, messageID, after)
	if err != nil {
		e.f.t.Fatal(err)
	}
	return page
}

func ptr(s string) *string { return &s }

func TestSealedPollSendChecks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := sealedEnv{f: f, device: uuid.New()}
	alice, bob := f.user("alice_sp"), f.user("bob_sp")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	plain, _, _ := f.pg.Chats().CreateDirect(ctx, alice, f.user("carol_sp"))
	if _, _, err := f.pg.Chats().Encrypt(ctx, chat.ID); err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("a", 43)
	soon, late, fine := time.Now().Add(time.Minute), time.Now().Add(31*24*time.Hour), time.Now().Add(time.Hour)
	invalid := map[string]messages.SealedPollInput{
		"close_at too soon":     {CloseAt: &soon},
		"close_at too late":     {CloseAt: &late},
		"reveal key, no quiz":   {RevealKey: &key},
		"quiz without key":      {Quiz: true},
		"reveal key not base64": {Quiz: true, RevealKey: ptr(strings.Repeat("!", 43))},
		"reveal key too short":  {Quiz: true, RevealKey: ptr("abc")},
	}
	for name, p := range invalid {
		if _, err := e.poll(chat.ID, alice, "x"+name, p); !errors.Is(err, messages.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.poll(plain.ID, alice, "plain", messages.SealedPollInput{}); !errors.Is(err, messages.ErrChatNotEncrypted) {
		t.Fatalf("sealed poll in a plain chat: %v", err)
	}
	if _, err := f.svc.Send(ctx, messages.SendRequest{ChatID: plain.ID, SenderID: alice, ClientTempID: "np", Type: scylla.TypePoll,
		Poll: &messages.PollInput{Question: "Q", Options: []string{"A", "B"}}, SealedPoll: &messages.SealedPollInput{}}); !errors.Is(err, messages.ErrInvalid) {
		t.Fatalf("sealed_poll without an envelope: %v", err)
	}
	env := envelope(e.device, "no sealed")
	if _, err := f.svc.Send(ctx, messages.SendRequest{ChatID: chat.ID, SenderID: alice, ClientTempID: "ns", Type: scylla.TypePoll, Encrypted: &env, SessionID: e.device, FrankingCommitment: testCommitment}); !errors.Is(err, messages.ErrInvalid) {
		t.Fatalf("encrypted poll without sealed_poll: %v", err)
	}
	if _, err := f.svc.Send(ctx, messages.SendRequest{ChatID: chat.ID, SenderID: alice, ClientTempID: "nt", Type: scylla.TypeText, Encrypted: &env, SessionID: e.device, FrankingCommitment: testCommitment, SealedPoll: &messages.SealedPollInput{}}); !errors.Is(err, messages.ErrInvalid) {
		t.Fatalf("sealed_poll on a text message: %v", err)
	}

	m, err := e.poll(chat.ID, alice, "ok", messages.SealedPollInput{Quiz: true, RevealKey: &key, CloseAt: &fine})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := f.pg.Polls().Polls(ctx, []int64{m.ID})
	if err != nil {
		t.Fatal(err)
	}
	p := stored[m.ID]
	if !p.Encrypted || p.Question != "" || p.Options != nil || p.RevealKey == nil || *p.RevealKey != key || p.CloseAt == nil || m.Content != nil || m.Envelope == nil {
		t.Fatalf("stored poll %+v message %+v", p, m)
	}
	if _, err := f.svc.EditEncrypted(ctx, alice, chat.ID, m.ID, messages.EncryptedEdit{Envelope: envelope(e.device, "edit"), SessionID: e.device, FrankingCommitment: testCommitment}); !errors.Is(err, messages.ErrForbidden) {
		t.Fatalf("envelope edit of a poll: %v", err)
	}
}

func TestSealedPollVotes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := sealedEnv{f: f, device: uuid.New()}
	alice, bob, carol := f.user("alice_sv"), f.user("bob_sv"), f.user("carol_sv")
	group, err := f.pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: alice, Name: "G", MemberIDs: []int64{bob, carol}})
	if err != nil {
		t.Fatal(err)
	}
	f.encryptGroup(group.ID)
	id := e.mustPoll(group.ID, alice, "public", messages.SealedPollInput{})

	if _, err := e.vote(bob, group.ID, id, ptr("c2hvcnQ")); !errors.Is(err, messages.ErrInvalid) {
		t.Fatalf("short ciphertext: %v", err)
	}
	first := sealedCiphertext(1)
	view, err := e.vote(bob, group.ID, id, &first)
	if err != nil {
		t.Fatal(err)
	}
	if view.MyVote == nil || *view.MyVote != strings.TrimRight(first, "=") || !view.ResultsVisible || view.Poll.Voters != 1 {
		t.Fatalf("view after vote %+v", view)
	}
	if page := e.votes(carol, group.ID, id, 0); page.Visible || len(page.Votes) != 0 || page.View.ResultsVisible {
		t.Fatalf("a member who did not vote sees votes: %+v", page)
	}
	if page := e.votes(alice, group.ID, id, 0); !page.Visible || len(page.Votes) != 1 || page.Votes[0].VoterID != bob {
		t.Fatalf("creator page %+v", page)
	}
	second := strings.TrimRight(sealedCiphertext(2), "=")
	view, err = e.vote(bob, group.ID, id, &second)
	if err != nil {
		t.Fatal(err)
	}
	page := e.votes(bob, group.ID, id, 0)
	if len(page.Votes) != 1 || *page.Votes[0].Ciphertext != second || view.Poll.Voters != 1 {
		t.Fatalf("a new vote did not replace the old one: %+v", page)
	}
	if _, err := f.svc.Vote(ctx, bob, group.ID, id, []int{0}); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("plain vote on a sealed poll: %v", err)
	}
	if _, err := f.svc.PollVoters(ctx, bob, group.ID, id, 0, nil, 10); !errors.Is(err, messages.ErrChatEncrypted) {
		t.Fatalf("voters of a sealed poll: %v", err)
	}
	before := view.Poll.Version
	view, err = e.vote(bob, group.ID, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if view.MyVote != nil || view.Poll.Voters != 0 {
		t.Fatalf("taken back %+v", view)
	}
	changed := e.votes(alice, group.ID, id, before)
	if len(changed.Votes) != 1 || changed.Votes[0].Ciphertext != nil {
		t.Fatalf("take-back not in the changes: %+v", changed)
	}
	if after := e.votes(alice, group.ID, id, view.Poll.Version); len(after.Votes) != 0 {
		t.Fatalf("no changes after the last version: %+v", after)
	}
	if page := e.votes(bob, group.ID, id, 0); page.Visible {
		t.Fatal("votes stay visible after taking the vote back")
	}

	anon1 := e.mustPoll(group.ID, alice, "anon1", messages.SealedPollInput{Anonymous: true})
	anon2 := e.mustPoll(group.ID, alice, "anon2", messages.SealedPollInput{Anonymous: true})
	for i, u := range []int64{bob, carol} {
		for _, p := range []int64{anon1, anon2} {
			if _, err := e.vote(u, group.ID, p, ptr(sealedCiphertext(byte(10+i)))); err != nil {
				t.Fatal(err)
			}
		}
	}
	slots := func(p int64) map[int64][]byte {
		page := e.votes(alice, group.ID, p, 0)
		out := map[int64][]byte{}
		for i, v := range page.Votes {
			if len(v.Slot) != messages.PollSlotBytes {
				t.Fatalf("slot %x", v.Slot)
			}
			if i > 0 && bytes.Compare(page.Votes[i-1].Slot, v.Slot) >= 0 {
				t.Fatal("votes are not ordered by slot")
			}
			out[v.VoterID] = v.Slot
		}
		return out
	}
	s1 := slots(anon1)
	if _, err := e.vote(bob, group.ID, anon1, ptr(sealedCiphertext(9))); err != nil {
		t.Fatal(err)
	}
	again, s2 := slots(anon1), slots(anon2)
	if !bytes.Equal(s1[bob], again[bob]) || bytes.Equal(s1[bob], s2[bob]) || bytes.Equal(s1[bob], s1[carol]) {
		t.Fatalf("slots: first %x again %x other poll %x carol %x", s1[bob], again[bob], s2[bob], s1[carol])
	}

	key := strings.Repeat("k", 43)
	quiz := e.mustPoll(group.ID, alice, "quiz", messages.SealedPollInput{Anonymous: true, Quiz: true, RevealKey: &key})
	views, err := f.svc.PollViews(ctx, carol, group.ID, []scylla.Message{{ID: quiz, Type: scylla.TypePoll}})
	if err != nil || views[quiz].ResultsVisible {
		t.Fatalf("quiz results visible before voting: %+v %v", views[quiz], err)
	}
	answer := sealedCiphertext(3)
	if _, err := e.vote(carol, group.ID, quiz, &answer); err != nil {
		t.Fatal(err)
	}
	if _, err := e.vote(carol, group.ID, quiz, &answer); err != nil {
		t.Fatalf("the same quiz vote again: %v", err)
	}
	if _, err := e.vote(carol, group.ID, quiz, ptr(sealedCiphertext(4))); !errors.Is(err, messages.ErrQuizAnswered) {
		t.Fatalf("second quiz vote: %v", err)
	}
	if _, err := e.vote(carol, group.ID, quiz, nil); !errors.Is(err, messages.ErrQuizAnswered) {
		t.Fatalf("taking back a quiz vote: %v", err)
	}
	if views, _ = f.svc.PollViews(ctx, carol, group.ID, []scylla.Message{{ID: quiz, Type: scylla.TypePoll}}); !views[quiz].ResultsVisible {
		t.Fatal("quiz results hidden after voting")
	}

	if _, err := f.svc.ClosePoll(ctx, alice, group.ID, quiz); err != nil {
		t.Fatal(err)
	}
	if _, err := e.vote(bob, group.ID, quiz, &answer); !errors.Is(err, messages.ErrPollClosed) {
		t.Fatalf("vote after closing: %v", err)
	}
	if page := e.votes(bob, group.ID, quiz, 0); !page.Visible || len(page.Votes) != 1 {
		t.Fatalf("closed poll hides votes: %+v", page)
	}

	due := e.mustPoll(group.ID, alice, "due", messages.SealedPollInput{CloseAt: ptrTime(time.Now().Add(10 * time.Minute))})
	if _, err := f.pg.Pool().Exec(ctx, `UPDATE polls SET close_at = now() - interval '1 second' WHERE message_id = $1`, due); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.CloseDuePolls(ctx); err != nil || n < 1 {
		t.Fatalf("closer job: %d %v", n, err)
	}
	if stored, _ := f.pg.Polls().Polls(ctx, []int64{due}); stored[due].ClosedAt == nil {
		t.Fatal("the closer job left a sealed poll open")
	}

	countVotes := func(p int64) int {
		var n int
		if err := f.pg.Pool().QueryRow(ctx, `SELECT count(*) FROM poll_sealed_votes WHERE message_id = $1`, p).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := f.svc.Delete(ctx, alice, group.ID, anon1, messages.ScopeEveryone); err != nil {
		t.Fatal(err)
	}
	if n := countVotes(anon1); n != 0 {
		t.Fatalf("delete for everyone left %d sealed votes", n)
	}
	if _, _, err := f.svc.RemoveByModeration(ctx, group.ID, anon2, scylla.ModerationRemoval{Code: "spam"}); err != nil {
		t.Fatal(err)
	}
	if n := countVotes(anon2); n != 0 {
		t.Fatalf("moderation removal left %d sealed votes", n)
	}
	var keys int
	if err := f.pg.Pool().QueryRow(ctx, `SELECT count(*) FROM polls WHERE message_id = ANY($1) AND reveal_key IS NOT NULL`, []int64{anon1, anon2}).Scan(&keys); err != nil || keys != 0 {
		t.Fatalf("reveal keys left: %d %v", keys, err)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestSealedPollUpdatesAreBatchedForAnonymousGroupPolls(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	e := sealedEnv{f: f, device: uuid.New()}
	alice, bob := f.user("alice_k3"), f.user("bob_k3")
	group, err := f.pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: alice, Name: "G", MemberIDs: []int64{bob}})
	if err != nil {
		t.Fatal(err)
	}
	f.encryptGroup(group.ID)
	direct, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	if _, _, err := f.pg.Chats().Encrypt(ctx, direct.ID); err != nil {
		t.Fatal(err)
	}
	anonGroup := e.mustPoll(group.ID, alice, "ag", messages.SealedPollInput{Anonymous: true})
	publicGroup := e.mustPoll(group.ID, alice, "pg", messages.SealedPollInput{})
	anonDirect := e.mustPoll(direct.ID, alice, "ad", messages.SealedPollInput{Anonymous: true})

	instant := func() int {
		f.rec.mu.Lock()
		defer f.rec.mu.Unlock()
		return len(f.rec.polls)
	}
	start := instant()
	if _, err := e.vote(bob, group.ID, anonGroup, ptr(sealedCiphertext(1))); err != nil {
		t.Fatal(err)
	}
	if instant() != start || len(f.rec.later) != 1 || f.rec.later[0] != anonGroup {
		t.Fatalf("anonymous group poll: instant %d later %v", instant()-start, f.rec.later)
	}
	if _, err := e.vote(bob, group.ID, publicGroup, ptr(sealedCiphertext(1))); err != nil {
		t.Fatal(err)
	}
	if _, err := e.vote(bob, direct.ID, anonDirect, ptr(sealedCiphertext(1))); err != nil {
		t.Fatal(err)
	}
	if instant() != start+2 || len(f.rec.later) != 1 {
		t.Fatalf("public and direct polls must stay instant: instant %d later %v", instant()-start, f.rec.later)
	}
}

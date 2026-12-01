package scylla

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/myronsi/messenger-back/internal/ids"
)

func comment(t *testing.T, r *Messages, chat, root int64, parent *int64, sender int64, at time.Time, n int) int64 {
	t.Helper()
	id := ids.MinAt(at) + int64(n%4096)
	if err := r.Insert(context.Background(), Message{
		ChatID: chat, ID: id, SenderID: &sender, Type: TypeText, Content: text(fmt.Sprintf("c%d", n)), CreatedAt: at,
		ThreadRootID: &root, ParentID: parent,
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCommentLanesStayOutOfTheTimeline(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	chat := newChat()
	owner, sub := int64(1), int64(2)
	start := time.Now().Add(-40 * 24 * time.Hour)
	posts := seed(t, r, chat, owner, 3, start, 24*time.Hour)
	root := posts[0]
	var top []int64
	for i := range 25 {
		top = append(top, comment(t, r, chat, root, nil, sub, start.Add(time.Duration(i)*36*time.Hour+time.Hour), i))
	}
	parent := top[2]
	var replies []int64
	for i := range 3 {
		replies = append(replies, comment(t, r, chat, root, &parent, owner, start.Add(time.Duration(i)*time.Hour+5*time.Hour), 100+i))
	}

	page, err := r.Page(ctx, PageQuery{ChatID: chat, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != len(posts) {
		t.Fatalf("timeline shows %d messages, want the %d posts", len(page.Messages), len(posts))
	}
	unread, err := r.UnreadIDs(ctx, chat, sub, 0, 100)
	if err != nil || len(unread) != len(posts) {
		t.Fatalf("unread: %v %v", unread, err)
	}

	got, err := r.Get(ctx, chat, top[7])
	if err != nil || got.ThreadRootID == nil || *got.ThreadRootID != root || got.ParentID != nil || *got.Content != "c7" {
		t.Fatalf("get top-level comment: %+v %v", got, err)
	}
	got, err = r.Get(ctx, chat, replies[1])
	if err != nil || got.ParentID == nil || *got.ParentID != parent || got.Lane() != parent {
		t.Fatalf("get reply: %+v %v", got, err)
	}
	if _, err := r.Get(ctx, newChat(), top[0]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a comment found through another chat: %v", err)
	}
	many, err := r.GetMany(ctx, chat, []int64{posts[1], top[0], replies[2]})
	if err != nil || len(many) != 3 || many[replies[2]].ParentID == nil {
		t.Fatalf("get many: %v %v", many, err)
	}

	first, err := r.Page(ctx, PageQuery{ChatID: chat, Lane: root, After: 1, Limit: 10})
	if err != nil || len(first.Messages) != 10 || first.Messages[0].ID != top[0] || !first.HasNewer {
		t.Fatalf("first comments: %d %v %v", len(first.Messages), first.HasNewer, err)
	}
	next, err := r.Page(ctx, PageQuery{ChatID: chat, Lane: root, After: first.Messages[9].ID, Limit: 50})
	if err != nil || len(next.Messages) != 15 || next.Messages[14].ID != top[24] || next.HasNewer {
		t.Fatalf("rest of the comments: %d %v %v", len(next.Messages), next.HasNewer, err)
	}
	lane, err := r.Page(ctx, PageQuery{ChatID: chat, Lane: parent, Limit: 50})
	if err != nil || len(lane.Messages) != 3 || lane.Messages[0].ID != replies[0] {
		t.Fatalf("replies: %v %v", lane.Messages, err)
	}
	if _, err := r.Page(ctx, PageQuery{ChatID: chat, Lane: root, Around: replies[0]}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a reply placed in the top-level lane: %v", err)
	}
	around, err := r.Page(ctx, PageQuery{ChatID: chat, Lane: root, Around: top[12], Limit: 5})
	if err != nil || len(around.Messages) != 5 || around.Messages[2].ID != top[12] {
		t.Fatalf("around a comment: %v %v", around.Messages, err)
	}

	if err := r.Edit(ctx, chat, top[3], "edited", time.Now(), nil, false); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, chat, top[4]); err != nil {
		t.Fatal(err)
	}
	if m, _ := r.Get(ctx, chat, top[3]); *m.Content != "edited" || m.EditedAt == nil {
		t.Fatalf("edited comment: %+v", m)
	}
	if m, _ := r.Get(ctx, chat, top[4]); !m.Deleted || m.Content != nil {
		t.Fatalf("deleted comment: %+v", m)
	}

	if err := r.DeleteHistory(ctx, chat, posts[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get(ctx, chat, top[0]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a comment of a cleared post survived: %v", err)
	}
	if _, err := r.Get(ctx, chat, replies[0]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a reply of a cleared post survived: %v", err)
	}

	other := posts[2]
	kept := comment(t, r, chat, other, nil, sub, time.Now(), 7)
	if err := r.DeleteChat(ctx, chat); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get(ctx, chat, kept); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a comment survived the chat: %v", err)
	}
}

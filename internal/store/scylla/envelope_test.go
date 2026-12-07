package scylla

import (
	"context"
	"testing"
	"time"

	"github.com/myronsi/messenger-back/internal/ids"
)

func TestEnvelopeColumnLifecycle(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	chat := newChat()
	sender := int64(1)
	now := time.Now()
	first := `{"ciphertext":"first"}`
	sealed := Message{ChatID: chat, ID: ids.MinAt(now), SenderID: &sender, Type: TypeText, Envelope: &first, CreatedAt: now}
	plain := Message{ChatID: chat, ID: ids.MinAt(now) + 1, SenderID: &sender, Type: TypeText, Content: text("plain"), CreatedAt: now}
	for _, m := range []Message{sealed, plain} {
		if err := r.Insert(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	got, err := r.Get(ctx, chat, sealed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Envelope == nil || *got.Envelope != first || got.Content != nil {
		t.Fatalf("inserted envelope read back as %+v", got)
	}
	page, err := r.Page(ctx, PageQuery{ChatID: chat})
	if err != nil || len(page.Messages) != 2 {
		t.Fatalf("page: %v %v", page.Messages, err)
	}
	for _, m := range page.Messages {
		switch m.ID {
		case sealed.ID:
			if m.Envelope == nil || *m.Envelope != first {
				t.Fatalf("history lost the envelope: %+v", m)
			}
		case plain.ID:
			if m.Envelope != nil || m.Content == nil {
				t.Fatalf("a plain row got an envelope: %+v", m)
			}
		}
	}

	second := `{"ciphertext":"second"}`
	at := now.Add(time.Minute)
	if err := r.EditEnvelope(ctx, chat, sealed.ID, second, at, []int64{2}, false); err != nil {
		t.Fatal(err)
	}
	got, err = r.Get(ctx, chat, sealed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Envelope == nil || *got.Envelope != second || got.EditedAt == nil || !got.EditedAt.Equal(at.Truncate(time.Millisecond)) {
		t.Fatalf("edited envelope read back as %+v", got)
	}

	if err := r.Delete(ctx, chat, sealed.ID); err != nil {
		t.Fatal(err)
	}
	got, err = r.Get(ctx, chat, sealed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Deleted || got.Envelope != nil || got.Content != nil {
		t.Fatalf("deleted row kept its envelope: %+v", got)
	}
	if err := r.EditEnvelope(ctx, chat, sealed.ID, first, at, nil, false); err == nil {
		t.Fatal("an edit wrote an envelope back into a deleted message")
	}
}

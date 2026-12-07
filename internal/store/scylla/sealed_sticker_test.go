package scylla

import (
	"context"
	"testing"
	"time"

	"github.com/gocql/gocql"

	"github.com/myronsi/messenger-back/internal/ids"
)

func TestEncryptedStickerRowsNeverShowTheSticker(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	chat := newChat()
	sender, sticker := int64(1), int64(77)
	image := gocql.TimeUUID()
	envelope := `{"ciphertext":"x"}`
	now := time.Now()
	sealed := Message{ChatID: chat, ID: ids.MinAt(now), SenderID: &sender, Type: TypeSticker, StickerID: &sticker, AttachmentID: &image, Envelope: &envelope, CreatedAt: now}
	plain := Message{ChatID: chat, ID: ids.MinAt(now) + 1, SenderID: &sender, Type: TypeSticker, StickerID: &sticker, AttachmentID: &image, Content: text("🙂"), CreatedAt: now}
	for _, m := range []Message{sealed, plain} {
		if err := r.Insert(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.Get(ctx, chat, sealed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.StickerID != nil || got.AttachmentID != nil || got.Envelope == nil || got.Type != TypeSticker {
		t.Fatalf("encrypted sticker row read as %+v", got)
	}
	page, err := r.Page(ctx, PageQuery{ChatID: chat})
	if err != nil || len(page.Messages) != 2 {
		t.Fatalf("page: %v %v", page.Messages, err)
	}
	for _, m := range page.Messages {
		switch m.ID {
		case sealed.ID:
			if m.StickerID != nil || m.AttachmentID != nil {
				t.Fatalf("history shows the sticker of an encrypted row: %+v", m)
			}
		case plain.ID:
			if m.StickerID == nil || *m.StickerID != sticker || m.AttachmentID == nil {
				t.Fatalf("a plain sticker lost its sticker: %+v", m)
			}
		}
	}
}

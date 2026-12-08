package contentreports_test

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/contentreports"
	"github.com/myronsi/messenger-back/internal/media"
)

type rangedObjects struct {
	*memObjects
	ranged int
}

func (r *rangedObjects) GetFrom(ctx context.Context, key string, offset int64) (media.Object, error) {
	obj, err := r.Get(ctx, key)
	if err != nil {
		return obj, err
	}
	r.ranged++
	b, _ := io.ReadAll(obj.Body)
	return media.Object{Body: io.NopCloser(bytes.NewReader(b[offset:])), Size: obj.Size}, nil
}

func TestReportedFileOpensAtAnyOffset(t *testing.T) {
	plain := make([]byte, 1000)
	for i := range plain {
		plain[i] = byte(i*7 + i/256)
	}
	for name, ranged := range map[string]bool{"ranged storage": true, "plain storage": false} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			mem := &memObjects{data: map[string][]byte{}}
			var storage contentreports.Storage = mem
			rangedStore := &rangedObjects{memObjects: mem}
			if ranged {
				storage = rangedStore
			}
			svc := contentreports.New(contentreports.Deps{Store: f.pg, Messages: f.msgs, Franking: testFranking(t), Storage: storage})
			alice, bob := f.user("alice"), f.user("bob")
			chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
			if _, _, err := f.pg.Chats().Encrypt(ctx, chat.ID); err != nil {
				t.Fatal(err)
			}
			video := f.sealFile(mem, alice, plain, "video")
			reported, franked := f.sendMedia(chat.ID, alice, uuid.New(), "watch", video)
			if err := svc.ReportMessage(ctx, bob, chat.ID, reported.ID, "scam", nil, []contentreports.Franked{franked}); err != nil {
				t.Fatal(err)
			}
			rep, _ := f.copyOf(bob, chat.ID, reported.ID)
			if _, err := svc.CheckFiles(ctx, 10); err != nil {
				t.Fatal(err)
			}
			opened, err := svc.OpenFile(ctx, rep.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = opened.Body.Close() }()
			seeker, ok := opened.Body.(io.ReadSeeker)
			if !ok {
				t.Fatal("the opened file cannot seek")
			}
			if end, err := seeker.Seek(0, io.SeekEnd); err != nil || end != int64(len(plain)) {
				t.Fatalf("size %d %v", end, err)
			}
			for _, off := range []int64{0, 1, 15, 16, 17, 31, 255, 256, 257, 512, 999, 1000} {
				if _, err := seeker.Seek(off, io.SeekStart); err != nil {
					t.Fatal(err)
				}
				got, err := io.ReadAll(seeker)
				if err != nil || !bytes.Equal(got, plain[off:]) {
					t.Fatalf("from %d: %d bytes, %v", off, len(got), err)
				}
			}
			if _, err := seeker.Seek(100, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			part := make([]byte, 50)
			if _, err := io.ReadFull(seeker, part); err != nil || !bytes.Equal(part, plain[100:150]) {
				t.Fatalf("a slice from 100: %v", err)
			}
			if ranged && rangedStore.ranged == 0 {
				t.Fatal("the ranged storage was never asked for a range")
			}
		})
	}
}

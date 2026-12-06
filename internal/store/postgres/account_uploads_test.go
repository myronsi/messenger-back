package postgres

import (
	"context"
	"slices"
	"testing"
)

func TestDeletingTheAccountReturnsTheChunksOfItsOpenUploads(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	leaving, staying := mustUser(t, s, "uploads_leaving"), mustUser(t, s, "uploads_staying")
	repo := s.UploadSessions()
	open := func(uploader int64) UploadSession {
		t.Helper()
		sess, err := repo.Create(ctx, NewUploadSession{UploaderID: uploader, Purpose: PurposeMessage, Filename: "big.bin", Size: 24, ChunkSize: 8})
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	halfway, fresh, other := open(leaving.ID), open(leaving.ID), open(staying.ID)
	for _, offset := range []int64{0, 8} {
		if _, err := repo.Advance(ctx, halfway.ID, leaving.ID, offset, 8); err != nil {
			t.Fatal(err)
		}
	}

	d, err := s.Users().DeleteAccount(ctx, leaving.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{UploadChunkKey(halfway.ID, 0), UploadChunkKey(halfway.ID, 1), UploadChunkKey(halfway.ID, 2), UploadChunkKey(fresh.ID, 0)}
	for _, k := range want {
		if !slices.Contains(d.AttachmentKeys, k) {
			t.Fatalf("chunk %s missing from %v", k, d.AttachmentKeys)
		}
	}
	if slices.Contains(d.AttachmentKeys, UploadChunkKey(other.ID, 0)) {
		t.Fatalf("another user's upload in %v", d.AttachmentKeys)
	}
	if n, err := repo.Count(ctx, leaving.ID); err != nil || n != 0 {
		t.Fatalf("sessions left: %d %v", n, err)
	}
	if n, err := repo.Count(ctx, staying.ID); err != nil || n != 1 {
		t.Fatalf("the other user's sessions: %d %v", n, err)
	}
}

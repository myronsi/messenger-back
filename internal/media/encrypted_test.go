package media_test

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/myronsi/messenger-back/internal/media"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func TestEncryptedUploadIsStoredAsCiphertextOnly(t *testing.T) {
	ctx := t.Context()
	store := newMemStorage(0)
	rows := newMemAttachments()
	svc := memService(store, rows, nil)
	body := photoJPEG(t, 2400, 1600)
	a, err := svc.Upload(ctx, media.Upload{
		UploaderID: 7, Purpose: media.PurposeMessage, Kind: media.KindImage, Filename: "holiday.jpg",
		Body: bytes.NewReader(body), Encrypted: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !a.Encrypted || a.Part != nil || a.MimeType != media.EncryptedContentType || a.Filename != "" || a.Kind != media.KindImage ||
		a.Size != int64(len(body)) || a.ThumbnailKey != nil || a.Width != nil || len(a.Variants) != 0 || a.ProcessingState != nil {
		t.Fatalf("stored %+v", a)
	}
	if keys := store.keys(); len(keys) != 1 || keys[a.StorageKey] == 0 {
		t.Fatalf("objects %v", keys)
	}
	for _, v := range []media.Variant{media.VariantOriginal, media.VariantDisplay, media.VariantThumbnail} {
		d, err := svc.Open(ctx, 7, a.ID, v)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(d.Object.Body)
		_ = d.Object.Body.Close()
		if d.ContentType != media.EncryptedContentType || !strings.HasPrefix(d.Disposition, "attachment") || !bytes.Equal(got, body) {
			t.Fatalf("variant %v: %s %s %d bytes", v, d.ContentType, d.Disposition, len(got))
		}
	}
	if _, ok := store.keys()[postgres.DisplayKey(a.StorageKey)]; ok {
		t.Fatal("a display copy was made from ciphertext")
	}
	if queued, err := svc.EnqueueJob(ctx, a, media.JobVideo); queued || err != nil {
		t.Fatalf("a job was queued for ciphertext: %v %v", queued, err)
	}
}

func TestEncryptedUploadRules(t *testing.T) {
	svc := media.NewService(media.Options{
		Storage: newMemStorage(0), Attachments: newMemAttachments(), Prober: media.NewProber("/nonexistent", "/nonexistent"),
		Limits: media.Limits{Image: 3 << 20, Audio: 1000, Video: 4 << 20, File: 4 << 20},
	})
	up := func(purpose, kind, part string, encrypted bool, size int) error {
		_, err := svc.Upload(t.Context(), media.Upload{
			UploaderID: 1, Purpose: purpose, Kind: kind, Part: part, Encrypted: encrypted,
			Body: bytes.NewReader(bytes.Repeat([]byte{1}, size)),
		})
		return err
	}
	cases := []struct {
		name                string
		purpose, kind, part string
		encrypted           bool
		size                int
		want                error
	}{
		{"voice", media.PurposeMessage, media.KindVoice, "", true, 1000, nil},
		{"voice over the audio limit", media.PurposeMessage, media.KindVoice, "", true, 1001, media.ErrTooLarge},
		{"thumbnail", media.PurposeMessage, media.KindImage, media.PartThumbnail, true, 1 << 20, nil},
		{"thumbnail over 1 MiB", media.PurposeMessage, media.KindVideo, media.PartThumbnail, true, 1<<20 + 1, media.ErrTooLarge},
		{"display copy of a video", media.PurposeMessage, media.KindVideo, media.PartDisplay, true, 4 << 20, nil},
		{"image over its limit", media.PurposeMessage, media.KindImage, "", true, 3<<20 + 1, media.ErrTooLarge},
		{"no kind", media.PurposeMessage, "", "", true, 10, media.ErrInvalid},
		{"avatar", media.PurposeAvatar, media.KindImage, "", true, 10, media.ErrInvalid},
		{"unknown part", media.PurposeMessage, media.KindImage, "poster", true, 10, media.ErrInvalid},
		{"part of a plain upload", media.PurposeMessage, media.KindImage, media.PartThumbnail, false, 10, media.ErrInvalid},
		{"empty", media.PurposeMessage, media.KindFile, "", true, 0, media.ErrInvalid},
	}
	for _, c := range cases {
		if err := up(c.purpose, c.kind, c.part, c.encrypted, c.size); !errors.Is(err, c.want) && (c.want != nil || err != nil) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

func TestEncryptedUploadSession(t *testing.T) {
	ctx := t.Context()
	svc := media.NewService(media.Options{
		Storage: newMemStorage(0), Attachments: newMemAttachments(), Sessions: newMemSessions(),
		Prober: media.NewProber("/nonexistent", "/nonexistent"),
	})
	if _, err := svc.CreateSession(ctx, media.NewSession{
		UploaderID: 1, Purpose: media.PurposeMessage, Kind: media.KindImage, Filename: "x", Size: 1<<20 + 1,
		Encrypted: true, Part: media.PartThumbnail,
	}); !errors.Is(err, media.ErrTooLarge) {
		t.Fatalf("thumbnail session over 1 MiB: %v", err)
	}
	if _, err := svc.CreateSession(ctx, media.NewSession{
		UploaderID: 1, Purpose: media.PurposeMessage, Kind: media.KindVoice, Filename: "x", Size: 10,
	}); !errors.Is(err, media.ErrInvalid) {
		t.Fatalf("plain voice session: %v", err)
	}
	body := photoJPEG(t, 64, 64)
	sess, err := svc.CreateSession(ctx, media.NewSession{
		UploaderID: 1, Purpose: media.PurposeMessage, Kind: media.KindVideo, Filename: "x", Size: int64(len(body)),
		Encrypted: true, Part: media.PartDisplay,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PutChunk(ctx, sess.ID, 1, 0, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	a, _, err := svc.CompleteSession(ctx, sess.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Encrypted || a.Part == nil || *a.Part != media.PartDisplay || a.MimeType != media.EncryptedContentType || a.Kind != media.KindVideo {
		t.Fatalf("completed %+v", a)
	}
}

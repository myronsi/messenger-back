package media_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/myronsi/messenger-back/internal/media"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/testenv"
)

func readyForE2EE(t *testing.T, pg *postgres.Store, userID int64) {
	t.Helper()
	ctx := context.Background()
	keys := []postgres.E2EECrossSigningKey{
		{UserID: userID, Usage: "master", PublicKey: "master-" + strconv.FormatInt(userID, 10), JSON: json.RawMessage(`{}`)},
		{UserID: userID, Usage: "self_signing", PublicKey: "master-" + strconv.FormatInt(userID, 10) + "-ss", JSON: json.RawMessage(`{}`)},
	}
	if err := pg.E2EE().ReplaceCrossSigningKeys(ctx, userID, keys, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.E2EE().CreateBackup(ctx, userID, "m.megolm_backup.v1.curve25519-aes-sha2", json.RawMessage(`{"public_key":"pk"}`), nil); err != nil {
		t.Fatal(err)
	}
}

func TestKeyBundleAccessAndExpiry(t *testing.T) {
	pg := testenv.Postgres(t)
	ctx := t.Context()
	reg := func(name string) int64 {
		u, err := pg.Users().Register(ctx, name, name, "hash")
		if err != nil {
			t.Fatal(err)
		}
		readyForE2EE(t, pg, u.ID)
		return u.ID
	}
	anna, boris, clara, outsider := reg("anna"), reg("boris"), reg("clara"), reg("outsider")
	group, err := pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: anna, Name: "Secret", MemberIDs: []int64{boris, clara}, Encrypted: true})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: anna, Name: "Plain", MemberIDs: []int64{boris}})
	if err != nil {
		t.Fatal(err)
	}
	r := rules{visible: map[[3]int64]bool{}, members: map[[2]int64]bool{}}
	for _, m := range []int64{anna, boris, clara} {
		r.members[[2]int64{group.ID, m}] = true
	}
	r.members[[2]int64{plain.ID, anna}], r.members[[2]int64{plain.ID, boris}] = true, true
	disk, err := media.NewDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := media.NewService(media.Options{Storage: disk, Attachments: pg.Attachments(), Visibility: r, Membership: r, Chats: pg.Chats(),
		Prober: media.NewProber("/nonexistent", "/nonexistent")})
	upload := func(uploader int64, target *media.BundleTarget, kind string) (postgres.Attachment, error) {
		return svc.Upload(ctx, media.Upload{UploaderID: uploader, Purpose: media.PurposeKeyBundle, Kind: kind, Encrypted: true,
			Bundle: target, Body: bytes.NewReader([]byte("ciphertext"))})
	}

	for _, c := range []struct {
		name   string
		target *media.BundleTarget
		kind   string
		want   error
	}{
		{"no target", nil, media.KindFile, media.ErrInvalid},
		{"not a file", &media.BundleTarget{ChatID: group.ID, RecipientID: boris}, media.KindImage, media.ErrInvalid},
		{"to oneself", &media.BundleTarget{ChatID: group.ID, RecipientID: anna}, media.KindFile, media.ErrBundleTarget},
		{"to an outsider", &media.BundleTarget{ChatID: group.ID, RecipientID: outsider}, media.KindFile, media.ErrBundleTarget},
		{"in a plain group", &media.BundleTarget{ChatID: plain.ID, RecipientID: boris}, media.KindFile, media.ErrBundleTarget},
	} {
		if _, err := upload(anna, c.target, c.kind); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	if _, err := svc.Upload(ctx, media.Upload{UploaderID: anna, Purpose: media.PurposeKeyBundle, Kind: media.KindFile,
		Bundle: &media.BundleTarget{ChatID: group.ID, RecipientID: boris}, Body: bytes.NewReader([]byte("plain"))}); err == nil {
		t.Fatal("a plain key bundle was accepted")
	}
	if _, err := svc.Upload(ctx, media.Upload{UploaderID: anna, Purpose: media.PurposeMessage, Kind: media.KindFile, Encrypted: true,
		Bundle: &media.BundleTarget{ChatID: group.ID, RecipientID: boris}, Body: bytes.NewReader([]byte("x"))}); !errors.Is(err, media.ErrInvalid) {
		t.Fatalf("message upload with a bundle target: %v", err)
	}

	b, err := upload(anna, &media.BundleTarget{ChatID: group.ID, RecipientID: boris}, media.KindFile)
	if err != nil {
		t.Fatal(err)
	}
	if b.Purpose != media.PurposeKeyBundle || !b.Encrypted || b.ChatID == nil || *b.ChatID != group.ID || b.RecipientID == nil || *b.RecipientID != boris {
		t.Fatalf("bundle row: %+v", b)
	}
	access := func(viewer int64) error {
		_, err := svc.Authorize(ctx, viewer, b.ID)
		return err
	}
	for viewer, want := range map[int64]error{anna: nil, boris: nil, clara: media.ErrNoAccess, outsider: media.ErrNoAccess} {
		if err := access(viewer); !errors.Is(err, want) && (want != nil || err != nil) {
			t.Errorf("viewer %d: %v, want %v", viewer, err, want)
		}
	}

	if _, err := pg.Pool().Exec(ctx, `UPDATE attachments SET created_at = $1 WHERE id = $2`, time.Now().Add(-media.UnusedAfter-time.Hour), b.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.Collect(ctx, 100); err != nil || n != 0 {
		t.Fatalf("collect after a day: %d %v", n, err)
	}
	if err := access(boris); err != nil {
		t.Fatalf("recipient after a day: %v", err)
	}

	r.members[[2]int64{group.ID, boris}] = false
	if err := access(boris); !errors.Is(err, media.ErrNoAccess) {
		t.Fatalf("recipient after leaving: %v", err)
	}
	if err := access(anna); !errors.Is(err, media.ErrNoAccess) {
		t.Fatalf("uploader after the recipient left: %v", err)
	}
	r.members[[2]int64{group.ID, boris}] = true

	if _, err := pg.Pool().Exec(ctx, `UPDATE attachments SET created_at = $1 WHERE id = $2`, time.Now().Add(-media.KeyBundleRetention+time.Hour), b.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.Collect(ctx, 100); err != nil || n != 0 {
		t.Fatalf("collect before 30 days: %d %v", n, err)
	}
	if _, err := pg.Pool().Exec(ctx, `UPDATE attachments SET created_at = $1 WHERE id = $2`, time.Now().Add(-media.KeyBundleRetention-time.Hour), b.ID); err != nil {
		t.Fatal(err)
	}
	if err := access(boris); !errors.Is(err, media.ErrNoAccess) {
		t.Fatalf("recipient after 30 days: %v", err)
	}
	if n, err := svc.Collect(ctx, 100); err != nil || n != 1 {
		t.Fatalf("collect after 30 days: %d %v", n, err)
	}
	if _, err := pg.Attachments().Get(ctx, b.ID); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("expired bundle row kept: %v", err)
	}
	if _, err := disk.Get(ctx, b.StorageKey); !errors.Is(err, media.ErrNotFound) {
		t.Fatalf("expired bundle object kept: %v", err)
	}

	gone, err := upload(boris, &media.BundleTarget{ChatID: group.ID, RecipientID: clara}, media.KindFile)
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := pg.Users().DeleteAccount(ctx, clara)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Attachments().Get(ctx, gone.ID); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("bundle of a deleted recipient kept: %v", err)
	}
	found := false
	for _, k := range deleted.AttachmentKeys {
		found = found || k == gone.StorageKey
	}
	if !found {
		t.Fatalf("deleted account keys %v miss the bundle object", deleted.AttachmentKeys)
	}
}

func TestKeyBundleSessionChecksTheTarget(t *testing.T) {
	pg := testenv.Postgres(t)
	ctx := t.Context()
	reg := func(name string) int64 {
		u, err := pg.Users().Register(ctx, name, name, "hash")
		if err != nil {
			t.Fatal(err)
		}
		readyForE2EE(t, pg, u.ID)
		return u.ID
	}
	anna, boris := reg("anna"), reg("boris")
	group, err := pg.Chats().CreateGroup(ctx, postgres.NewGroup{OwnerID: anna, Name: "Secret", MemberIDs: []int64{boris}, Encrypted: true})
	if err != nil {
		t.Fatal(err)
	}
	r := rules{visible: map[[3]int64]bool{}, members: map[[2]int64]bool{{group.ID, anna}: true, {group.ID, boris}: true}}
	disk, err := media.NewDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := media.NewService(media.Options{Storage: disk, Attachments: pg.Attachments(), Visibility: r, Membership: r, Chats: pg.Chats(),
		Sessions: pg.UploadSessions(), Prober: media.NewProber("/nonexistent", "/nonexistent")})
	body := []byte("ciphertext")
	target := &media.BundleTarget{ChatID: group.ID, RecipientID: boris}
	if _, err := svc.CreateSession(ctx, media.NewSession{UploaderID: anna, Purpose: media.PurposeKeyBundle, Kind: media.KindFile,
		Filename: "x", Size: int64(len(body)), Bundle: target}); !errors.Is(err, media.ErrInvalid) {
		t.Fatalf("plain bundle session: %v", err)
	}
	sess, err := svc.CreateSession(ctx, media.NewSession{UploaderID: anna, Purpose: media.PurposeKeyBundle, Kind: media.KindFile,
		Filename: "x", Size: int64(len(body)), Encrypted: true, Bundle: target})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PutChunk(ctx, sess.ID, anna, 0, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	r.members[[2]int64{group.ID, boris}] = false
	if _, _, err := svc.CompleteSession(ctx, sess.ID, anna); !errors.Is(err, media.ErrBundleTarget) {
		t.Fatalf("complete after the recipient left: %v", err)
	}
}

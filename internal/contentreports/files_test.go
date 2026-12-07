package contentreports_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/contentreports"
	"github.com/myronsi/messenger-back/internal/e2ee"
	"github.com/myronsi/messenger-back/internal/media"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

type memObjects struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (m *memObjects) Get(_ context.Context, key string) (media.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.data[key]
	if !ok {
		return media.Object{}, media.ErrNotFound
	}
	return media.Object{Body: io.NopCloser(bytes.NewReader(b)), Size: int64(len(b))}, nil
}

type sealedFile struct {
	id      uuid.UUID
	content map[string]any
	plain   []byte
}

func (f *fixture) sealFile(objects *memObjects, uploader int64, plain []byte, name string) sealedFile {
	f.t.Helper()
	key, iv := bytes.Repeat([]byte{byte(len(name))}, 32), make([]byte, 16)
	iv[0] = 7
	block, _ := aes.NewCipher(key)
	sealed := make([]byte, len(plain))
	cipher.NewCTR(block, iv).XORKeyStream(sealed, plain)
	storageKey := "attachments/" + uuid.NewString()
	objects.mu.Lock()
	objects.data[storageKey] = sealed
	objects.mu.Unlock()
	a, err := f.pg.Attachments().Create(context.Background(), postgres.NewAttachment{
		UploaderID: &uploader, Purpose: postgres.PurposeMessage, Kind: "image", StorageKey: storageKey,
		MimeType: "application/octet-stream", Size: int64(len(sealed)), Encrypted: true,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	sum := sha256.Sum256(sealed)
	return sealedFile{id: a.ID, plain: plain, content: map[string]any{
		"url": a.ID.String(), "v": "v2", "iv": base64.RawStdEncoding.EncodeToString(iv),
		"key":    map[string]any{"kty": "oct", "alg": "A256CTR", "k": base64.RawURLEncoding.EncodeToString(key)},
		"hashes": map[string]any{"sha256": base64.RawStdEncoding.EncodeToString(sum[:])},
	}}
}

func (f *fixture) sendMedia(chatID, sender int64, device uuid.UUID, caption string, files ...sealedFile) (scylla.Message, contentreports.Franked) {
	f.t.Helper()
	items := make([]any, len(files))
	for i, s := range files {
		items[i] = map[string]any{"msgtype": "m.image", "file": s.content, "info": map[string]any{"mimetype": "image/png", "io.messenger.filename": "evidence" + string(rune('a'+i)) + ".png"}}
	}
	content := map[string]any{"msgtype": "io.messenger.album", "body": caption, "items": items}
	if len(files) == 1 {
		content = items[0].(map[string]any)
		content["body"] = caption
	}
	raw, _ := json.Marshal(content)
	canonical, err := e2ee.Canonical(raw)
	if err != nil {
		f.t.Fatal(err)
	}
	fk := bytes.Repeat([]byte("f"), 32)
	mac := hmac.New(sha256.New, fk)
	mac.Write(canonical)
	r := messages.SendRequest{
		ChatID: chatID, SenderID: sender, ClientTempID: uuid.NewString(), Type: scylla.TypeFile, SessionID: device,
		FrankingCommitment: base64.RawStdEncoding.EncodeToString(mac.Sum(nil)),
		Encrypted: &messages.Envelope{
			Algorithm: messages.MegolmAlgorithm, Ciphertext: "c2VhbGVk", SessionID: "s", SenderKey: "k", DeviceID: device,
		},
	}
	if len(files) == 1 {
		r.AttachmentID = &files[0].id
	}
	for _, s := range files {
		if len(files) > 1 {
			r.AlbumIDs = append(r.AlbumIDs, s.id)
		}
	}
	sent, err := f.msgs.Send(context.Background(), r)
	if err != nil {
		f.t.Fatal(err)
	}
	return sent.Message, contentreports.Franked{MessageID: sent.Message.ID, Content: raw, Key: fk}
}

func TestReportedFilesAreCheckedOpenedAndReleased(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	objects := &memObjects{data: map[string][]byte{}}
	svc := contentreports.New(contentreports.Deps{Store: f.pg, Messages: f.msgs, Franking: testFranking(t), Storage: objects})
	alice, bob := f.user("alice"), f.user("bob")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	if _, _, err := f.pg.Chats().Encrypt(ctx, chat.ID); err != nil {
		t.Fatal(err)
	}
	device := uuid.New()
	context1 := f.sealFile(objects, alice, []byte("a harmless photo"), "c")
	before, beforeFranked := f.sendMedia(chat.ID, alice, device, "look", context1)
	first, second := f.sealFile(objects, alice, []byte("first piece of evidence"), "first"), f.sealFile(objects, alice, []byte("second piece"), "second")
	reported, reportedFranked := f.sendMedia(chat.ID, alice, device, "buy now", first, second)

	if err := svc.ReportMessage(ctx, bob, chat.ID, reported.ID, "illegal", strPtr("selling drugs"), []contentreports.Franked{reportedFranked, beforeFranked}); err != nil {
		t.Fatal(err)
	}
	rep, c := f.copyOf(bob, chat.ID, reported.ID)
	for _, m := range c.Messages {
		if m.ID == idString(before.ID) && (!m.Verified || len(m.Files) != 1 || m.Files[0] != "evidencea.png" || *m.Text != "look") {
			t.Fatalf("context copy %+v", m)
		}
	}
	files, err := svc.Files(ctx, rep.ID)
	if err != nil || len(files) != 2 || files[0].AttachmentID != first.id || files[1].AttachmentID != second.id || files[1].Filename != "evidenceb.png" {
		t.Fatalf("files %+v %v", files, err)
	}
	if _, err := svc.OpenFile(ctx, rep.ID, 0); !errors.Is(err, contentreports.ErrFileNotVerified) {
		t.Fatalf("an unchecked file opened: %v", err)
	}

	objects.mu.Lock()
	objects.data[files[1].StorageKey] = []byte("swapped ciphertext")
	objects.mu.Unlock()
	if n, err := svc.CheckFiles(ctx, 10); err != nil || n != 2 {
		t.Fatalf("check: %d %v", n, err)
	}
	files, _ = svc.Files(ctx, rep.ID)
	if files[0].State != postgres.ReportFileVerified || files[1].State != postgres.ReportFileFailed || files[0].CheckedAt == nil {
		t.Fatalf("states %s %s", files[0].State, files[1].State)
	}
	opened, err := svc.OpenFile(ctx, rep.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(opened.Body)
	_ = opened.Body.Close()
	if !bytes.Equal(got, first.plain) || opened.File.ContentType != "image/png" {
		t.Fatalf("opened %q as %s", got, opened.File.ContentType)
	}
	if _, err := svc.OpenFile(ctx, rep.ID, 1); !errors.Is(err, contentreports.ErrFileNotVerified) {
		t.Fatalf("a failed file opened: %v", err)
	}
	if n, err := svc.ReleaseFiles(ctx, rep.ID); err != nil || n != 2 {
		t.Fatalf("release: %d %v", n, err)
	}
	if files, _ := svc.Files(ctx, rep.ID); len(files) != 0 {
		t.Fatalf("files after release: %v", files)
	}
}

func strPtr(s string) *string { return &s }

func idString(id int64) string {
	b, _ := json.Marshal(id)
	return string(b)
}

func TestReportedFilesOutliveTheChatAndTheSenderUntilReleased(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	objects := &memObjects{data: map[string][]byte{}}
	svc := contentreports.New(contentreports.Deps{Store: f.pg, Messages: f.msgs, Franking: testFranking(t), Storage: objects})
	alice, bob := f.user("alice_kept"), f.user("bob_kept")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	if _, _, err := f.pg.Chats().Encrypt(ctx, chat.ID); err != nil {
		t.Fatal(err)
	}
	evidence := f.sealFile(objects, alice, []byte("evidence the sender wants gone"), "kept")
	reported, franked := f.sendMedia(chat.ID, alice, uuid.New(), "gone soon", evidence)
	if err := svc.ReportMessage(ctx, bob, chat.ID, reported.ID, "illegal", strPtr("threats"), []contentreports.Franked{franked}); err != nil {
		t.Fatal(err)
	}
	rep, _ := f.copyOf(bob, chat.ID, reported.ID)

	if _, err := f.pg.Chats().Delete(ctx, chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pg.Users().DeleteAccount(ctx, alice); err != nil {
		t.Fatal(err)
	}
	if _, deleted, err := f.pg.Attachments().DeleteIfUnreferenced(ctx, evidence.id); err != nil || deleted {
		t.Fatalf("clean-up took a reported file: %v %v", deleted, err)
	}
	if _, err := f.pg.Attachments().Delete(ctx, evidence.id); err == nil {
		t.Fatal("a direct delete removed a reported file")
	}
	if n, err := svc.CheckFiles(ctx, 10); err != nil || n < 1 {
		t.Fatalf("check: %d %v", n, err)
	}
	opened, err := svc.OpenFile(ctx, rep.ID, 0)
	if err != nil {
		t.Fatalf("open after the chat and the sender are gone: %v", err)
	}
	got, _ := io.ReadAll(opened.Body)
	_ = opened.Body.Close()
	if !bytes.Equal(got, evidence.plain) {
		t.Fatalf("opened %q", got)
	}

	if n, err := svc.ReleaseFiles(ctx, rep.ID); err != nil || n != 1 {
		t.Fatalf("release: %d %v", n, err)
	}
	keys, deleted, err := f.pg.Attachments().DeleteIfUnreferenced(ctx, evidence.id)
	if err != nil || !deleted || len(keys) == 0 {
		t.Fatalf("clean-up after release: %v %v %v", keys, deleted, err)
	}
}

func TestReportedFilesSurviveDeleteForEveryoneAndThePurge(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	objects := &memObjects{data: map[string][]byte{}}
	svc := contentreports.New(contentreports.Deps{Store: f.pg, Messages: f.msgs, Franking: testFranking(t), Storage: objects})
	alice, bob := f.user("alice_purge"), f.user("bob_purge")
	chat, _, _ := f.pg.Chats().CreateDirect(ctx, alice, bob)
	if _, _, err := f.pg.Chats().Encrypt(ctx, chat.ID); err != nil {
		t.Fatal(err)
	}
	evidence := f.sealFile(objects, alice, []byte("deleted for everyone"), "purged")
	reported, franked := f.sendMedia(chat.ID, alice, uuid.New(), "gone soon", evidence)
	if err := svc.ReportMessage(ctx, bob, chat.ID, reported.ID, "illegal", strPtr("threats"), []contentreports.Franked{franked}); err != nil {
		t.Fatal(err)
	}
	if err := f.msgs.Delete(ctx, alice, chat.ID, reported.ID, messages.ScopeEveryone); err != nil {
		t.Fatalf("delete for everyone of a reported file: %v", err)
	}
	if _, deleted, err := f.pg.Attachments().DeleteIfUnreferenced(ctx, evidence.id); err != nil || deleted {
		t.Fatalf("clean-up took a reported file: %v %v", deleted, err)
	}
	if n, err := f.pg.ContentReports().Purge(ctx, time.Now().Add(time.Hour)); err != nil || n < 1 {
		t.Fatalf("purge with a reported file: %d %v", n, err)
	}
	if _, deleted, err := f.pg.Attachments().DeleteIfUnreferenced(ctx, evidence.id); err != nil || !deleted {
		t.Fatalf("clean-up after the purge: %v %v", deleted, err)
	}
}

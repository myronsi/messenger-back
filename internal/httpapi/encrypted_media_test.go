package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/e2ee"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func (e *chatEnv) encryptedChat(t *testing.T, alice, bob session) string {
	t.Helper()
	chatID := e.create(t, alice, e.uid(t, bob), "hello").json()["id"].(string)
	e.finishE2EESetup(t, alice, true)
	e.finishE2EESetup(t, bob, true)
	if r := e.do(t, request{method: http.MethodPost, path: "/chats/" + chatID + "/encryption", token: alice.access}); r.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", r.Code, r.Body)
	}
	return chatID
}

func (e *chatEnv) encryptedUpload(t *testing.T, s session, kind, part string) string {
	t.Helper()
	uid := idOf(t, e.uid(t, s))
	n := postgres.NewAttachment{
		UploaderID: &uid, Purpose: postgres.PurposeMessage, Kind: kind, StorageKey: "test/" + uuid.NewString(),
		MimeType: "application/octet-stream", Size: 100, Encrypted: true,
	}
	if part != "" {
		n.Part = &part
	}
	a, err := e.store.Attachments().Create(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	return a.ID.String()
}

func encryptedFileJSON(id string, key []byte) map[string]any {
	return map[string]any{
		"url": id, "v": "v2", "iv": base64.RawStdEncoding.EncodeToString(make([]byte, 16)),
		"key":    map[string]any{"kty": "oct", "alg": "A256CTR", "ext": true, "key_ops": []any{"encrypt", "decrypt"}, "k": base64.RawURLEncoding.EncodeToString(key)},
		"hashes": map[string]any{"sha256": base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))},
	}
}

func commitment(t *testing.T, fk []byte, content map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(content)
	canonical, err := e2ee.Canonical(raw)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, fk)
	mac.Write(canonical)
	return base64.RawStdEncoding.EncodeToString(mac.Sum(nil))
}

func TestEncryptedMediaOverHTTP(t *testing.T) {
	e := newChatEnv(t)
	alice, bob := e.register(t, "alice_media"), e.register(t, "bob_media")
	chatID := e.encryptedChat(t, alice, bob)
	send := func(s session, chat string, body map[string]any) reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + chat + "/messages", token: s.access, body: body})
	}
	env := map[string]any{"algorithm": "m.megolm.v1.aes-sha2", "ciphertext": "aGVsbG8", "session_id": "s1", "sender_key": "k1", "device_id": e.sessionID(t, alice)}
	img, vid := e.encryptedUpload(t, alice, "image", ""), e.encryptedUpload(t, alice, "video", "")
	thumbA, thumbB := e.encryptedUpload(t, alice, "image", "thumbnail"), e.encryptedUpload(t, alice, "image", "thumbnail")

	album := send(alice, chatID, map[string]any{"client_temp_id": "album", "type": "file", "encrypted": env, "franking_commitment": testCommitment,
		"attachment_ids": []any{img, vid}, "attachment_parts": []any{thumbA, thumbB}})
	if album.Code != http.StatusCreated {
		t.Fatalf("album: %d %s", album.Code, album.Body)
	}
	listed, _ := album.json()["attachments"].([]any)
	if len(listed) != 4 {
		t.Fatalf("album attachments: %s", album.Body)
	}
	first, last := listed[0].(map[string]any), listed[3].(map[string]any)
	if first["id"] != img || first["encrypted"] != true || first["part"] != nil || first["thumbnail_url"] != nil || first["content_type"] != "application/octet-stream" {
		t.Fatalf("first file: %v", first)
	}
	if last["id"] != thumbB || last["part"] != "thumbnail" {
		t.Fatalf("last part: %v", last)
	}

	refusals := []struct {
		name string
		body map[string]any
		code int
		err  string
	}{
		{"plain upload", map[string]any{"type": "file", "attachment_id": e.uploadAs(t, alice, "message", "image")}, http.StatusConflict, "chat_encrypted"},
		{"part as a file", map[string]any{"type": "file", "attachment_id": e.encryptedUpload(t, alice, "image", "display")}, http.StatusUnprocessableEntity, ""},
		{"file as a part", map[string]any{"type": "file", "attachment_id": e.encryptedUpload(t, alice, "image", ""), "attachment_parts": []any{e.encryptedUpload(t, alice, "image", "")}}, http.StatusUnprocessableEntity, ""},
		{"file in an album", map[string]any{"type": "file", "attachment_ids": []any{e.encryptedUpload(t, alice, "image", ""), e.encryptedUpload(t, alice, "file", "")}}, http.StatusUnprocessableEntity, ""},
		{"image as voice", map[string]any{"type": "voice", "attachment_id": e.encryptedUpload(t, alice, "image", "")}, http.StatusUnprocessableEntity, ""},
		{"someone else's upload", map[string]any{"type": "file", "attachment_id": e.encryptedUpload(t, bob, "image", "")}, http.StatusUnprocessableEntity, ""},
		{"already used", map[string]any{"type": "file", "attachment_id": img}, 0, ""},
	}
	for i, c := range refusals {
		c.body["client_temp_id"], c.body["encrypted"], c.body["franking_commitment"] = "r"+strconv.Itoa(i), env, testCommitment
		r := send(alice, chatID, c.body)
		if c.code == 0 {
			if r.Code != http.StatusCreated {
				t.Fatalf("%s: %d %s", c.name, r.Code, r.Body)
			}
			continue
		}
		if r.Code != c.code || (c.err != "" && r.code() != c.err) {
			t.Fatalf("%s: %d %s", c.name, r.Code, r.Body)
		}
	}
	group := e.group(t, alice, "G", bob)
	if r := send(alice, group, map[string]any{"client_temp_id": "g", "type": "file", "attachment_id": e.encryptedUpload(t, alice, "image", "")}); r.Code != http.StatusConflict || r.code() != "chat_not_encrypted" {
		t.Fatalf("encrypted upload in a plain chat: %d %s", r.Code, r.Body)
	}
	if r := send(alice, group, map[string]any{"client_temp_id": "g2", "type": "file", "attachment_id": img}); r.Code != http.StatusConflict || r.code() != "chat_not_encrypted" {
		t.Fatalf("ciphertext moved to another chat: %d %s", r.Code, r.Body)
	}
	if r := send(alice, chatID, map[string]any{"client_temp_id": "voice", "type": "voice", "encrypted": env, "franking_commitment": testCommitment, "attachment_id": e.encryptedUpload(t, alice, "voice", "")}); r.Code != http.StatusCreated {
		t.Fatalf("voice: %d %s", r.Code, r.Body)
	}

	videoOnly := send(alice, chatID, map[string]any{"client_temp_id": "video", "type": "file", "encrypted": env, "franking_commitment": testCommitment,
		"attachment_id": e.encryptedUpload(t, alice, "video", ""), "attachment_parts": []any{e.encryptedUpload(t, alice, "image", "thumbnail")}})
	if videoOnly.Code != http.StatusCreated {
		t.Fatalf("video with poster: %d %s", videoOnly.Code, videoOnly.Body)
	}
	media := func(kind string) []string {
		var ids []string
		for _, it := range items(t, e.do(t, request{method: http.MethodGet, path: "/chats/" + chatID + "/media?kind=" + kind, token: bob.access})) {
			ids = append(ids, it["message"].(map[string]any)["id"].(string))
		}
		return ids
	}
	images := media("image")
	if len(images) != 2 || strings.Contains(strings.Join(images, ","), videoOnly.json()["id"].(string)) {
		t.Fatalf("image list %v counts a poster", images)
	}

	fk := bytes.Repeat([]byte("k"), 32)
	reportedImg := e.encryptedUpload(t, alice, "image", "")
	fileKey := bytes.Repeat([]byte{0x5a}, 32)
	content := map[string]any{"msgtype": "m.image", "body": "cheap pills", "file": encryptedFileJSON(reportedImg, fileKey),
		"info": map[string]any{"mimetype": "image/jpeg", "io.messenger.filename": "pills.jpg", "size": 100}}
	stamped := send(alice, chatID, map[string]any{"client_temp_id": "franked", "type": "file", "encrypted": env,
		"attachment_id": reportedImg, "franking_commitment": commitment(t, fk, content)})
	if stamped.Code != http.StatusCreated {
		t.Fatalf("franked media: %d %s", stamped.Code, stamped.Body)
	}
	msgID := stamped.json()["id"].(string)
	report := func(c map[string]any) reply {
		return e.do(t, request{method: http.MethodPost, path: "/chats/" + chatID + "/messages/" + msgID + "/report", token: bob.access, body: map[string]any{
			"reason": "spam", "franked": []any{map[string]any{"message_id": msgID, "content": c, "franking_key": base64.RawStdEncoding.EncodeToString(fk)}},
		}})
	}
	changed := map[string]any{}
	for k, v := range content {
		changed[k] = v
	}
	changed["body"] = "nothing to see"
	if r := report(changed); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("changed caption: %d %s", r.Code, r.Body)
	}
	textOnly := e.do(t, request{method: http.MethodPost, path: "/chats/" + chatID + "/messages/" + msgID + "/report", token: bob.access, body: map[string]any{
		"reason": "spam", "franked": []any{map[string]any{"message_id": msgID, "text": "cheap pills", "franking_key": base64.RawStdEncoding.EncodeToString(fk)}},
	}})
	if textOnly.Code != http.StatusUnprocessableEntity {
		t.Fatalf("text for a media message: %d %s", textOnly.Code, textOnly.Body)
	}
	if r := report(content); r.Code != http.StatusNoContent {
		t.Fatalf("franked media report: %d %s", r.Code, r.Body)
	}

	ctx := context.Background()
	rep, err := e.store.ContentReports().Get(ctx, idOf(t, e.uid(t, bob)), idOf(t, chatID), idOf(t, msgID))
	if err != nil {
		t.Fatal(err)
	}
	var copied struct {
		Messages []struct {
			Text     *string  `json:"text"`
			Files    []string `json:"files"`
			Verified bool     `json:"verified"`
			Reported bool     `json:"reported"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(rep.Content, &copied); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, m := range copied.Messages {
		if m.Reported {
			found = m.Verified && m.Text != nil && *m.Text == "cheap pills" && len(m.Files) == 1 && m.Files[0] == "pills.jpg"
		}
	}
	if !found {
		t.Fatalf("report copy: %s", rep.Content)
	}
	files, err := e.store.ContentReports().Files(ctx, rep.ID)
	if err != nil || len(files) != 1 {
		t.Fatalf("report files %v %v", files, err)
	}
	f := files[0]
	if f.AttachmentID.String() != reportedImg || f.Filename != "pills.jpg" || f.ContentType != "image/jpeg" || f.State != postgres.ReportFileChecking ||
		bytes.Contains(f.WrappedKey, fileKey) || len(f.WrappedKey) < 48 {
		t.Fatalf("report file %+v", f)
	}

	if r := e.do(t, request{method: http.MethodDelete, path: "/messages/" + msgID + "?scope=everyone", token: alice.access}); r.Code/100 != 2 {
		t.Fatalf("delete for everyone: %d %s", r.Code, r.Body)
	}
	unused, err := e.store.Attachments().Unreferenced(ctx, time.Now().Add(time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range unused {
		if u.ID.String() == reportedImg {
			t.Fatal("the clean-up would collect a reported file")
		}
	}
	if r := e.do(t, request{method: http.MethodDelete, path: "/chats/" + chatID + "/messages/" + msgID + "/report", token: bob.access}); r.Code/100 != 2 {
		t.Fatalf("withdraw: %d %s", r.Code, r.Body)
	}
	if files, _ := e.store.ContentReports().Files(ctx, rep.ID); len(files) != 0 {
		t.Fatalf("files kept after withdrawal: %v", files)
	}
}

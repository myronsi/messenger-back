package notifications

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gocql/gocql"
	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

const storedEnvelope = `{"algorithm":"m.megolm.v1.aes-sha2","ciphertext":"c2VhbGVk","session_id":"s","sender_key":"k","device_id":"8b4d0b5e-35a1-4f34-9b2a-0d3c1c9a1d11","franking":{"commitment":"c","tag":"t","key_id":"k1","at":"2026-12-05T12:00:00Z"}}`

func TestEncryptedPushCarriesNoText(t *testing.T) {
	for _, preview := range []bool{true, false} {
		w, q, s, j := workerFixture()
		if preview {
			previews(q)
		}
		m := w.Messages.(messageFake)
		env := storedEnvelope
		m.m.Content, m.m.Envelope, m.m.Mentions = nil, &env, []int64{2}
		w.Messages = m
		if err := w.Handle(context.Background(), j); err != nil {
			t.Fatal(err)
		}
		p := s.sent[0]
		if !p.Encrypted || p.Body != "" || p.Kind != MentionKind {
			t.Fatalf("preview=%v: %+v", preview, p)
		}
		if !preview {
			if p.Envelope != nil {
				t.Fatal("an envelope went to a device without previews")
			}
			continue
		}
		var got map[string]any
		if err := json.Unmarshal(p.Envelope, &got); err != nil {
			t.Fatal(err)
		}
		if got["ciphertext"] != "c2VhbGVk" || got["franking"] != nil {
			t.Fatalf("envelope %s", p.Envelope)
		}
	}
}

func TestWebPayloadDropsAnEnvelopeThatDoesNotFit(t *testing.T) {
	small := Payload{ChatID: "1", Encrypted: true, Envelope: json.RawMessage(`{"ciphertext":"abc"}`)}
	if raw := webPayload(small); !strings.Contains(string(raw), `"envelope"`) {
		t.Fatalf("small envelope dropped: %s", raw)
	}
	big := small
	big.Envelope = json.RawMessage(`{"ciphertext":"` + strings.Repeat("a", MaxWebPayload) + `"}`)
	raw := webPayload(big)
	if strings.Contains(string(raw), `"envelope"`) || !strings.Contains(string(raw), `"encrypted":true`) || len(raw) > MaxWebPayload {
		t.Fatalf("big envelope kept: %d bytes", len(raw))
	}
}

type declaredAttachments struct {
	postgres.AttachmentRepository
	rows map[uuid.UUID]postgres.Attachment
}

func (d declaredAttachments) Get(_ context.Context, id uuid.UUID) (postgres.Attachment, error) {
	return d.rows[id], nil
}

func TestEncryptedPushNamesTheDeclaredKind(t *testing.T) {
	part := "thumbnail"
	img, vid, thumb := uuid.New(), uuid.New(), uuid.New()
	rows := declaredAttachments{rows: map[uuid.UUID]postgres.Attachment{
		img:   {ID: img, Kind: "image", Encrypted: true, MimeType: "application/octet-stream"},
		vid:   {ID: vid, Kind: "video", Encrypted: true, MimeType: "application/octet-stream"},
		thumb: {ID: thumb, Kind: "image", Encrypted: true, Part: &part, MimeType: "application/octet-stream"},
	}}
	for _, c := range []struct {
		ids  []uuid.UUID
		want string
	}{
		{[]uuid.UUID{img, thumb}, ContentPhoto},
		{[]uuid.UUID{vid}, ContentVideo},
		{[]uuid.UUID{img, vid, thumb}, ContentAlbum},
	} {
		w, q, s, j := workerFixture()
		previews(q)
		w.Attachments = rows
		m := w.Messages.(messageFake)
		env := storedEnvelope
		first := gocql.UUID(c.ids[0])
		m.m.Type, m.m.Content, m.m.Envelope, m.m.AttachmentID, m.m.AlbumIDs = "file", nil, &env, &first, nil
		if len(c.ids) > 1 {
			for _, id := range c.ids {
				m.m.AlbumIDs = append(m.m.AlbumIDs, gocql.UUID(id))
			}
		}
		w.Messages = m
		if err := w.Handle(context.Background(), j); err != nil {
			t.Fatal(err)
		}
		if p := s.sent[0]; p.ContentType != c.want || p.ImageToken != "" || p.Body != "" {
			t.Fatalf("%v: %+v", c.ids, p)
		}
	}
}

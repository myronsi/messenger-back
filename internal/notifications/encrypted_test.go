package notifications

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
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

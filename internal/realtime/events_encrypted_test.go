package realtime

import "testing"

const testEnvelope = `{"algorithm":"m.megolm.v1.aes-sha2","ciphertext":"aGVsbG8","session_id":"s","sender_key":"k","device_id":"8b4d0b5e-35a1-4f34-9b2a-0d3c1c9a1d11"}`

func TestDecodeEncryptedMessageAndEdit(t *testing.T) {
	ev, err := decodeClientEvent([]byte(`{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"text","encrypted":` + testEnvelope + `,"mentions":["7"],"mentions_all":true,"reply_to":"3","franking_commitment":"Y29tbWl0"}}`))
	if err != nil {
		t.Fatal(err)
	}
	m := ev.Message
	if m.Commitment != "Y29tbWl0" || m.Encrypted == nil || m.Encrypted.Ciphertext != "aGVsbG8" || m.Content != nil || len(m.Mentions) != 1 || m.Mentions[0] != 7 || !m.MentionsAll || *m.ReplyTo != 3 {
		t.Fatalf("decoded %+v", m)
	}
	ev, err = decodeClientEvent([]byte(`{"type":"edit","client_temp_id":"a","chat_id":"1","data":{"message_id":"2","encrypted":` + testEnvelope + `}}`))
	if err != nil {
		t.Fatal(err)
	}
	if ev.Edit.Encrypted == nil || ev.Edit.MessageID != 2 {
		t.Fatalf("decoded %+v", ev.Edit)
	}
}

func TestDecodeRejectsMixedEncryptedEvents(t *testing.T) {
	cases := map[string]string{
		"envelope and content":             `{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"text","content":"x","encrypted":` + testEnvelope + `}}`,
		"encrypted file with content":      `{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"file","content":"x","attachment_id":"8b4d0b5e-35a1-4f34-9b2a-0d3c1c9a1d11","encrypted":` + testEnvelope + `}}`,
		"parts without envelope":           `{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"file","attachment_id":"8b4d0b5e-35a1-4f34-9b2a-0d3c1c9a1d11","attachment_parts":["8b4d0b5e-35a1-4f34-9b2a-0d3c1c9a1d12"]}}`,
		"encrypted comment":                `{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"text","thread_root_id":"4","encrypted":` + testEnvelope + `}}`,
		"mentions without envelope":        `{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"text","content":"x","mentions":["7"]}}`,
		"unknown envelope field":           `{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"text","encrypted":{"algorithm":"m.megolm.v1.aes-sha2","plaintext":"x"}}}`,
		"mention not an id":                `{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"text","encrypted":` + testEnvelope + `,"mentions":["x"]}}`,
		"edit with both":                   `{"type":"edit","client_temp_id":"a","chat_id":"1","data":{"message_id":"2","content":"x","encrypted":` + testEnvelope + `}}`,
		"commitment without envelope":      `{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"text","content":"x","franking_commitment":"Y29tbWl0"}}`,
		"edit commitment without envelope": `{"type":"edit","client_temp_id":"a","chat_id":"1","data":{"message_id":"2","content":"x","franking_commitment":"Y29tbWl0"}}`,
		"edit mentions without envelope":   `{"type":"edit","client_temp_id":"a","chat_id":"1","data":{"message_id":"2","content":"x","mentions_all":true}}`,
	}
	for name, raw := range cases {
		if _, err := decodeClientEvent([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDecodeEncryptedAlbumWithParts(t *testing.T) {
	ev, err := decodeClientEvent([]byte(`{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"file","encrypted":` + testEnvelope + `,"attachment_ids":["8b4d0b5e-35a1-4f34-9b2a-0d3c1c9a1d11","8b4d0b5e-35a1-4f34-9b2a-0d3c1c9a1d12"],"attachment_parts":["8b4d0b5e-35a1-4f34-9b2a-0d3c1c9a1d13"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	m := ev.Message
	if m.Encrypted == nil || m.AttachmentID != nil || len(m.AlbumIDs) != 2 || len(m.Parts) != 1 {
		t.Fatalf("decoded %+v", m)
	}
}

func TestDecodeEncryptedReactionsAndForwards(t *testing.T) {
	ev, err := decodeClientEvent([]byte(`{"type":"reaction_add","client_temp_id":"a","chat_id":"1","data":{"message_id":"2","encrypted":` + testEnvelope + `,"franking_commitment":"Y29tbWl0"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if r := ev.Reaction; r.Encrypted == nil || r.Commitment != "Y29tbWl0" || r.Emoji != "" || r.MessageID != 2 {
		t.Fatalf("decoded %+v", r)
	}
	ev, err = decodeClientEvent([]byte(`{"type":"reaction_remove","client_temp_id":"a","chat_id":"1","data":{"message_id":"2","reaction_id":"9"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if r := ev.Reaction; r.ReactionID != 9 || r.Encrypted != nil || r.Emoji != "" {
		t.Fatalf("decoded %+v", r)
	}
	ev, err = decodeClientEvent([]byte(`{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"text","encrypted":` + testEnvelope + `,"forwarded_from":{"chat_id":"5","message_id":"6"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if f := ev.Message.Forwarded; f == nil || f.ChatID != 5 || f.MessageID != 6 {
		t.Fatalf("decoded %+v", ev.Message)
	}
	cases := map[string]string{
		"emoji and envelope":          `{"type":"reaction_add","client_temp_id":"a","chat_id":"1","data":{"message_id":"2","emoji":"👍","encrypted":` + testEnvelope + `}}`,
		"envelope on remove":          `{"type":"reaction_remove","client_temp_id":"a","chat_id":"1","data":{"message_id":"2","encrypted":` + testEnvelope + `}}`,
		"reaction_id on add":          `{"type":"reaction_add","client_temp_id":"a","chat_id":"1","data":{"message_id":"2","reaction_id":"9"}}`,
		"emoji and reaction_id":       `{"type":"reaction_remove","client_temp_id":"a","chat_id":"1","data":{"message_id":"2","emoji":"👍","reaction_id":"9"}}`,
		"commitment without envelope": `{"type":"reaction_add","client_temp_id":"a","chat_id":"1","data":{"message_id":"2","emoji":"👍","franking_commitment":"Y29tbWl0"}}`,
		"forward without envelope":    `{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"text","content":"x","forwarded_from":{"chat_id":"5","message_id":"6"}}}`,
		"forward not an id":           `{"type":"message","client_temp_id":"a","chat_id":"1","data":{"type":"text","encrypted":` + testEnvelope + `,"forwarded_from":{"chat_id":"x","message_id":"6"}}}`,
	}
	for name, raw := range cases {
		if _, err := decodeClientEvent([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

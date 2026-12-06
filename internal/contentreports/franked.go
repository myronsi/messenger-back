package contentreports

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/e2ee"
	"github.com/myronsi/messenger-back/internal/franking"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

const (
	MaxFranked        = 2*messages.ReportContextSide + 1
	MaxFrankedText    = 4096
	MaxFrankedContent = 24576
)

type Franked struct {
	MessageID int64
	Text      string
	Content   []byte
	Key       []byte
}

func frankedError(format string, args ...any) error {
	return &moderation.FieldError{Field: "franked", Message: fmt.Sprintf(format, args...)}
}

func (s *Service) verifyFranked(ctx context.Context, msgs []scylla.Message, chatID int64, franked []Franked) (map[int64]verifiedContent, error) {
	if len(franked) == 0 {
		return nil, nil
	}
	if len(franked) > MaxFranked {
		return nil, frankedError("at most %d messages", MaxFranked)
	}
	byID := make(map[int64]scylla.Message, len(msgs))
	for _, m := range msgs {
		byID[m.ID] = m
	}
	attachments, err := s.frankedAttachments(ctx, byID, franked)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]verifiedContent, len(franked))
	for _, f := range franked {
		if _, dup := out[f.MessageID]; dup {
			return nil, frankedError("message %d is listed twice", f.MessageID)
		}
		m, ok := byID[f.MessageID]
		if !ok {
			return nil, frankedError("message %d is not in the report", f.MessageID)
		}
		v, err := s.verifyOne(m, chatID, f, attachments)
		if err != nil {
			return nil, err
		}
		out[f.MessageID] = v
	}
	return out, nil
}

func (s *Service) frankedAttachments(ctx context.Context, byID map[int64]scylla.Message, franked []Franked) (map[uuid.UUID]postgres.Attachment, error) {
	var ids []uuid.UUID
	for _, f := range franked {
		if f.Content == nil {
			continue
		}
		for _, a := range byID[f.MessageID].AttachmentIDs() {
			ids = append(ids, uuid.UUID(a))
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	found, err := s.d.Store.Attachments().GetMany(ctx, ids)
	if err != nil {
		return nil, unavailable(err)
	}
	return found, nil
}

func (s *Service) verifyOne(m scylla.Message, chatID int64, f Franked, attachments map[uuid.UUID]postgres.Attachment) (verifiedContent, error) {
	media := m.Type == scylla.TypeFile || m.Type == scylla.TypeVoice
	var plaintext string
	switch {
	case f.Content != nil:
		canonical, err := e2ee.Canonical(f.Content)
		if err != nil || len(canonical) > MaxFrankedContent {
			return verifiedContent{}, frankedError("the content of message %d must be a JSON object of at most %d bytes", f.MessageID, MaxFrankedContent)
		}
		plaintext = string(canonical)
	case m.Type == scylla.TypeText:
		if !validFrankedText(f.Text) {
			return verifiedContent{}, frankedError("the text of message %d must be at most %d characters", f.MessageID, MaxFrankedText)
		}
		plaintext = f.Text
	default:
		return verifiedContent{}, frankedError("message %d needs content: only a text message may be sent as text", f.MessageID)
	}
	e, ok := messages.ParseEnvelope(m.Envelope)
	if !ok || e.Franking == nil || m.SenderID == nil {
		return verifiedContent{}, frankedError("message %d has no franking stamp", f.MessageID)
	}
	if !s.d.Franking.VerifyStamp(*e.Franking, chatID, *m.SenderID, m.ID) || !franking.Opens(*e.Franking, f.Key, plaintext) {
		return verifiedContent{}, frankedError("message %d could not be verified", f.MessageID)
	}
	switch {
	case media:
		return parseMedia(m, []byte(plaintext), attachments)
	case f.Content != nil:
		return sealedBody(m, []byte(plaintext))
	default:
		return verifiedContent{text: plaintext}, nil
	}
}

func sealedBody(m scylla.Message, canonical []byte) (verifiedContent, error) {
	var c struct {
		Body *string `json:"body"`
	}
	if err := json.Unmarshal(canonical, &c); err != nil || c.Body == nil || !validFrankedText(*c.Body) {
		return verifiedContent{}, frankedError("the content of message %d needs a body of at most %d characters", m.ID, MaxFrankedText)
	}
	return verifiedContent{text: *c.Body}, nil
}

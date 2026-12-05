package contentreports

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/myronsi/messenger-back/internal/franking"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/moderation"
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

func (s *Service) verifyFranked(msgs []scylla.Message, chatID int64, franked []Franked) (map[int64]string, error) {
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
	out := make(map[int64]string, len(franked))
	for _, f := range franked {
		if _, dup := out[f.MessageID]; dup {
			return nil, frankedError("message %d is listed twice", f.MessageID)
		}
		if !utf8.ValidString(f.Text) || strings.ContainsRune(f.Text, 0) || utf8.RuneCountInString(f.Text) > MaxFrankedText {
			return nil, frankedError("the text of message %d must be at most %d characters", f.MessageID, MaxFrankedText)
		}
		m, ok := byID[f.MessageID]
		if !ok {
			return nil, frankedError("message %d is not in the report", f.MessageID)
		}
		e, ok := messages.ParseEnvelope(m.Envelope)
		if !ok || e.Franking == nil || m.SenderID == nil {
			return nil, frankedError("message %d has no franking stamp", f.MessageID)
		}
		if !s.d.Franking.VerifyStamp(*e.Franking, chatID, *m.SenderID, m.ID) || !franking.Opens(*e.Franking, f.Key, f.Text) {
			return nil, frankedError("message %d could not be verified", f.MessageID)
		}
		out[f.MessageID] = f.Text
	}
	return out, nil
}

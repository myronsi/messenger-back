package contentreports

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/myronsi/messenger-back/internal/chats"
	"github.com/myronsi/messenger-back/internal/franking"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
	"github.com/myronsi/messenger-back/internal/users"
)

var ErrAnswered = errors.New("the request was answered already")

type RequestFranked struct {
	Text string
	Key  []byte
}

type CopyRequest struct {
	ID             string  `json:"id"`
	ReservedChatID *string `json:"reserved_chat_id,omitempty"`
}

func validFrankedText(text string) bool {
	return utf8.ValidString(text) && !strings.ContainsRune(text, 0) && utf8.RuneCountInString(text) <= MaxFrankedText
}

func (s *Service) ReportRequest(ctx context.Context, reporter, requestID int64, reason string, note *string, franked *RequestFranked, reject bool) error {
	note, err := cleanNote(reason, note)
	if err != nil {
		return err
	}
	r, err := s.d.Store.Approvals().Get(ctx, requestID)
	if errors.Is(err, postgres.ErrNotFound) {
		return moderation.ErrNotFound
	}
	if err != nil {
		return unavailable(err)
	}
	if r.Type != postgres.RequestDirectMessage || r.Status != postgres.RequestPending || r.RecipientID != reporter {
		return moderation.ErrNotFound
	}
	msg := CopyMessage{
		ID: id(r.ID), SenderID: idPtr(&r.RequesterID), SenderName: users.DeletedName, Type: scylla.TypeText,
		Files: []string{}, SentAt: r.CreatedAt.UTC(), Reported: true,
	}
	if r.Envelope != nil {
		msg.Encrypted = true
		if franked != nil {
			if err := verifyRequest(r, *franked); err != nil {
				return err
			}
			text := franked.Text
			msg.Text, msg.Verified = &text, true
		}
	} else {
		if franked != nil {
			return frankedError("the request is not encrypted; its message reaches moderation without franked")
		}
		if r.MessageText != nil && strings.TrimSpace(*r.MessageText) != "" {
			text := *r.MessageText
			msg.Text = &text
		}
	}
	people, err := s.d.Store.Users().GetMany(ctx, []int64{r.RequesterID})
	if err != nil {
		return unavailable(err)
	}
	if u, ok := people[r.RequesterID]; ok {
		msg.SenderName, msg.SenderUsername = u.DisplayName, u.Username
	}
	c := Copy{
		Chat:     CopyChat{ID: id(0), Type: string(postgres.ChatDirect)},
		Messages: []CopyMessage{msg},
		Request:  &CopyRequest{ID: id(r.ID), ReservedChatID: idPtr(r.ReservedChatID)},
	}
	requester := r.RequesterID
	if err := s.save(ctx, postgres.ContentReport{
		ReporterID: reporter, Kind: postgres.ContentReportRequest, MessageID: r.ID, TargetID: &requester,
		Reason: reason, Note: note,
	}, c); err != nil {
		return err
	}
	if !reject {
		return nil
	}
	_, err = s.d.Store.Approvals().Reject(ctx, requestID, reporter)
	switch {
	case errors.Is(err, postgres.ErrConflict), errors.Is(err, postgres.ErrNotFound):
		return ErrAnswered
	case err != nil:
		return unavailable(err)
	}
	return nil
}

func verifyRequest(r postgres.ApprovalRequest, f RequestFranked) error {
	if !validFrankedText(f.Text) {
		return frankedError("the text must be at most %d characters", MaxFrankedText)
	}
	_, commitment, ok := chats.RequestEnvelope(r)
	if !ok || commitment == "" {
		return frankedError("the request has no franking commitment")
	}
	if !franking.Opens(franking.Stamp{Commitment: commitment}, f.Key, f.Text) {
		return frankedError("the request's message could not be verified")
	}
	return nil
}

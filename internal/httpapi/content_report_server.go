package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"

	"github.com/myronsi/messenger-back/internal/contentreports"
	"github.com/myronsi/messenger-back/internal/franking"
)

type ContentReporter interface {
	ReportMessage(ctx context.Context, reporter, chatID, messageID int64, reason string, note *string, franked []contentreports.Franked) error
	ReportGroup(ctx context.Context, reporter, chatID int64, reason string, note *string) error
	ReportRequest(ctx context.Context, reporter, requestID int64, reason string, note *string, franked *contentreports.RequestFranked, reject bool) error
	Withdraw(ctx context.Context, reporter, chatID, messageID int64) error
}

func (s *ModerationServer) contentReporter(w http.ResponseWriter, r *http.Request) (ContentReporter, int64, bool) {
	if s.o.Content == nil {
		notImplemented(w, r)
		return nil, 0, false
	}
	p, ok := principalOr401(w, r)
	if !ok {
		return nil, 0, false
	}
	return s.o.Content, p.UserID, true
}

func (s *ModerationServer) ReportMessage(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, _ ReportMessageParams) {
	c, reporter, ok := s.contentReporter(w, r)
	if !ok {
		return
	}
	chat, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	msg, ok := parseID(w, "message_id", messageID)
	if !ok {
		return
	}
	var body ContentReportRequest
	if !decode(w, r, &body) {
		return
	}
	franked, ok := frankedFrom(w, body.Franked)
	if !ok {
		return
	}
	if err := c.ReportMessage(r.Context(), reporter, chat, msg, string(body.Reason), body.Note, franked); err != nil {
		s.fail(w, r, "report message", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func frankedFrom(w http.ResponseWriter, list *[]FrankedMessage) ([]contentreports.Franked, bool) {
	if list == nil {
		return nil, true
	}
	if len(*list) > contentreports.MaxFranked {
		WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "franked", Message: "too many messages"})
		return nil, false
	}
	out := make([]contentreports.Franked, len(*list))
	for i, f := range *list {
		id, ok := parseID(w, "franked", f.MessageId)
		if !ok {
			return nil, false
		}
		key, err := base64.RawStdEncoding.DecodeString(f.FrankingKey)
		if err != nil || len(key) != franking.FrankingKeyLen {
			WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "franked", Message: "franking_key must be 32 bytes of unpadded base64"})
			return nil, false
		}
		item := contentreports.Franked{MessageID: id, Key: key}
		switch {
		case f.Text != nil && f.Content == nil:
			item.Text = *f.Text
		case f.Content != nil && f.Text == nil:
			raw, err := json.Marshal(*f.Content)
			item.Content = raw
			if err != nil || len(raw) > contentreports.MaxFrankedContent {
				WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "franked", Message: "content must be a JSON object of at most 24576 bytes"})
				return nil, false
			}
		default:
			WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "franked", Message: "send either text or content"})
			return nil, false
		}
		out[i] = item
	}
	return out, true
}

func (s *ModerationServer) UnreportMessage(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, _ UnreportMessageParams) {
	c, reporter, ok := s.contentReporter(w, r)
	if !ok {
		return
	}
	chat, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	msg, ok := parseID(w, "message_id", messageID)
	if !ok {
		return
	}
	if err := c.Withdraw(r.Context(), reporter, chat, msg); err != nil {
		s.fail(w, r, "withdraw message report", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *ModerationServer) ReportGroup(w http.ResponseWriter, r *http.Request, chatID ChatId, _ ReportGroupParams) {
	c, reporter, ok := s.contentReporter(w, r)
	if !ok {
		return
	}
	chat, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	var body ContentReportRequest
	if !decode(w, r, &body) {
		return
	}
	if body.Franked != nil {
		WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "franked", Message: "only message reports carry franked messages"})
		return
	}
	if err := c.ReportGroup(r.Context(), reporter, chat, string(body.Reason), body.Note); err != nil {
		s.fail(w, r, "report group", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *ModerationServer) UnreportGroup(w http.ResponseWriter, r *http.Request, chatID ChatId, _ UnreportGroupParams) {
	c, reporter, ok := s.contentReporter(w, r)
	if !ok {
		return
	}
	chat, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	if err := c.Withdraw(r.Context(), reporter, chat, 0); err != nil {
		s.fail(w, r, "withdraw group report", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *ModerationServer) ReportRequest(w http.ResponseWriter, r *http.Request, requestID RequestId, _ ReportRequestParams) {
	c, reporter, ok := s.contentReporter(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "request_id", requestID)
	if !ok {
		return
	}
	var body RequestReportRequest
	if !decode(w, r, &body) {
		return
	}
	var franked *contentreports.RequestFranked
	if body.Franked != nil {
		key, err := base64.RawStdEncoding.DecodeString(body.Franked.FrankingKey)
		if err != nil || len(key) != franking.FrankingKeyLen {
			WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "franked", Message: "franking_key must be 32 bytes of unpadded base64"})
			return
		}
		franked = &contentreports.RequestFranked{Text: body.Franked.Text, Key: key}
	}
	reject := body.Reject != nil && *body.Reject
	if err := c.ReportRequest(r.Context(), reporter, id, string(body.Reason), body.Note, franked, reject); err != nil {
		s.fail(w, r, "report request", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

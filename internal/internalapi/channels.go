package internalapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/myronsi/messenger-back/internal/chats"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

type ChannelStaff interface {
	StaffChannel(ctx context.Context, chatID int64, r chats.StaffRequest) (chats.StaffResult, error)
	StaffActions(ctx context.Context, chatID int64) (postgres.Chat, []postgres.ChannelStaffAction, error)
}

type channelView struct {
	ChatID           string     `json:"chat_id"`
	Name             *string    `json:"name"`
	PublicName       *string    `json:"public_name"`
	Category         *string    `json:"category"`
	Tags             []string   `json:"tags"`
	Sensitive        bool       `json:"sensitive"`
	SensitiveByStaff bool       `json:"sensitive_by_staff"`
	SuspendedAt      *time.Time `json:"suspended_at"`
	PublicNameLocked bool       `json:"public_name_locked"`
}

type staffActionView struct {
	ID         string    `json:"id"`
	Action     string    `json:"action"`
	ReasonCode string    `json:"reason_code"`
	ReasonText string    `json:"reason_text"`
	Detail     string    `json:"detail"`
	StaffRef   *string   `json:"staff_ref"`
	CreatedAt  time.Time `json:"created_at"`
}

type channelActionRequest struct {
	Action     string   `json:"action"`
	ReasonCode string   `json:"reason_code"`
	ReasonText string   `json:"reason_text"`
	StaffRef   *string  `json:"staff_ref"`
	Category   bool     `json:"category"`
	Tags       []string `json:"tags"`
}

func channelOf(c postgres.Chat) channelView {
	v := channelView{
		ChatID: strconv.FormatInt(c.ID, 10), Name: c.Name, PublicName: c.PublicName, Category: c.Category, Tags: c.Tags,
		Sensitive: c.Sensitive, SensitiveByStaff: c.StaffSensitive, PublicNameLocked: c.PublicNameLocked,
	}
	if v.Tags == nil {
		v.Tags = []string{}
	}
	if c.SuspendedAt != nil {
		at := c.SuspendedAt.UTC()
		v.SuspendedAt = &at
	}
	return v
}

func registerChannels(mux *http.ServeMux, staff ChannelStaff, log *slog.Logger) {
	fail := func(w http.ResponseWriter, r *http.Request, what string, err error) {
		var field *moderation.FieldError
		switch {
		case errors.As(err, &field):
			invalid(w, field.Field, field.Message)
		case errors.Is(err, chats.ErrNotFound):
			writeJSON(w, http.StatusNotFound, problem{Error: "not_found"})
		default:
			log.ErrorContext(r.Context(), "internal api: "+what, "error", err)
			w.Header().Set("Retry-After", "2")
			writeJSON(w, http.StatusServiceUnavailable, problem{Error: "unavailable"})
		}
	}
	mux.HandleFunc("GET "+BasePath+"/channels/{chat_id}", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathID(w, r, "chat_id")
		if !ok {
			return
		}
		chat, list, err := staff.StaffActions(r.Context(), chatID)
		if err != nil {
			fail(w, r, "channel staff view", err)
			return
		}
		actions := make([]staffActionView, len(list))
		for i, a := range list {
			actions[i] = staffActionView{
				ID: strconv.FormatInt(a.ID, 10), Action: a.Action, ReasonCode: a.ReasonCode, ReasonText: a.ReasonText,
				Detail: a.Detail, StaffRef: a.StaffRef, CreatedAt: a.CreatedAt.UTC(),
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"channel": channelOf(chat), "actions": actions})
	})
	mux.HandleFunc("POST "+BasePath+"/channels/{chat_id}/actions", func(w http.ResponseWriter, r *http.Request) {
		chatID, ok := pathID(w, r, "chat_id")
		if !ok {
			return
		}
		var body channelActionRequest
		if !decodeBody(w, r, &body) {
			return
		}
		res, err := staff.StaffChannel(r.Context(), chatID, chats.StaffRequest{
			Action: body.Action, ReasonCode: body.ReasonCode, ReasonText: body.ReasonText, StaffRef: body.StaffRef,
			Category: body.Category, Tags: body.Tags,
		})
		if err != nil {
			fail(w, r, "channel staff action", err)
			return
		}
		if res.Changed {
			log.InfoContext(r.Context(), "internal api: channel staff action", "chat_id", chatID, "action", body.Action, "reason", body.ReasonCode)
		}
		writeJSON(w, http.StatusOK, map[string]any{"channel": channelOf(res.Chat), "changed": res.Changed})
	})
}

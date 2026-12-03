package internalapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/myronsi/messenger-back/internal/chats"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

type TagBlocklist interface {
	Blocklist(ctx context.Context) ([]postgres.BlockedTag, error)
	Block(ctx context.Context, tag string, staffRef *string) (int64, error)
	Unblock(ctx context.Context, tag string) (bool, error)
}

type blockedTag struct {
	Tag       string    `json:"tag"`
	StaffRef  *string   `json:"staff_ref"`
	CreatedAt time.Time `json:"created_at"`
}

func registerTags(mux *http.ServeMux, list TagBlocklist, log *slog.Logger) {
	unavailable := func(w http.ResponseWriter, r *http.Request, what string, err error) {
		log.ErrorContext(r.Context(), "internal api: "+what, "error", err)
		w.Header().Set("Retry-After", "2")
		writeJSON(w, http.StatusServiceUnavailable, problem{Error: "unavailable"})
	}
	tagOf := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		tag, ok := chats.NormalizeTag(r.PathValue("tag"))
		if !ok {
			invalid(w, "tag", "1 to 24 letters or digits")
		}
		return tag, ok
	}
	mux.HandleFunc("GET "+BasePath+"/channel-tag-blocklist", func(w http.ResponseWriter, r *http.Request) {
		rows, err := list.Blocklist(r.Context())
		if err != nil {
			unavailable(w, r, "tag blocklist", err)
			return
		}
		out := make([]blockedTag, len(rows))
		for i, b := range rows {
			out[i] = blockedTag{Tag: b.Tag, StaffRef: b.StaffRef, CreatedAt: b.CreatedAt.UTC()}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": out})
	})
	mux.HandleFunc("PUT "+BasePath+"/channel-tag-blocklist/{tag}", func(w http.ResponseWriter, r *http.Request) {
		tag, ok := tagOf(w, r)
		if !ok {
			return
		}
		var body struct {
			StaffRef *string `json:"staff_ref"`
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
		if err != nil {
			invalid(w, "body", "unreadable")
			return
		}
		if len(raw) > 0 {
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&body); err != nil {
				invalid(w, "body", "JSON with an optional staff_ref")
				return
			}
		}
		if body.StaffRef != nil && len([]rune(*body.StaffRef)) > 64 {
			invalid(w, "staff_ref", "at most 64 characters")
			return
		}
		stripped, err := list.Block(r.Context(), tag, body.StaffRef)
		if err != nil {
			unavailable(w, r, "block tag", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tag": tag, "removed_from_channels": stripped})
	})
	mux.HandleFunc("DELETE "+BasePath+"/channel-tag-blocklist/{tag}", func(w http.ResponseWriter, r *http.Request) {
		tag, ok := tagOf(w, r)
		if !ok {
			return
		}
		removed, err := list.Unblock(r.Context(), tag)
		if err != nil {
			unavailable(w, r, "unblock tag", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tag": tag, "removed": removed})
	})
}

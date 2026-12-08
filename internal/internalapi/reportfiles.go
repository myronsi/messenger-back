package internalapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/myronsi/messenger-back/internal/contentreports"
	"github.com/myronsi/messenger-back/internal/franking"
	"github.com/myronsi/messenger-back/internal/media"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

type ReportFiles interface {
	Files(ctx context.Context, reportID int64) ([]postgres.ContentReportFile, error)
	OpenFile(ctx context.Context, reportID int64, n int) (contentreports.OpenedFile, error)
	ReleaseFiles(ctx context.Context, reportID int64) (int64, error)
}

type reportFileView struct {
	N            int        `json:"n"`
	AttachmentID string     `json:"attachment_id"`
	Kind         string     `json:"kind"`
	Filename     string     `json:"filename"`
	ContentType  string     `json:"content_type"`
	Size         int64      `json:"size"`
	State        string     `json:"state"`
	CheckedAt    *time.Time `json:"checked_at"`
}

const reportFileCSP = "sandbox; default-src 'none'; img-src 'self'; media-src 'self'"

func registerReportFiles(mux *http.ServeMux, files ReportFiles, log *slog.Logger) {
	a := actions{log: log}
	mux.HandleFunc("GET "+BasePath+"/content-reports/{report_id}/files", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r, "report_id")
		if !ok {
			return
		}
		list, err := files.Files(r.Context(), id)
		if err != nil {
			a.fail(w, r, "report files", err)
			return
		}
		out := make([]reportFileView, len(list))
		for i, f := range list {
			out[i] = reportFileView{
				N: f.N, AttachmentID: f.AttachmentID.String(), Kind: f.Kind, Filename: f.Filename, ContentType: f.ContentType,
				Size: f.Size, State: f.State, CheckedAt: f.CheckedAt,
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"files": out})
	})
	mux.HandleFunc("GET "+BasePath+"/content-reports/{report_id}/files/{n}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r, "report_id")
		if !ok {
			return
		}
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil || n < 0 || n > 9 {
			invalid(w, "n", "a file number from 0 to 9")
			return
		}
		opened, err := files.OpenFile(r.Context(), id, n)
		switch {
		case errors.Is(err, contentreports.ErrFileNotVerified), errors.Is(err, franking.ErrUnwrap):
			writeJSON(w, http.StatusConflict, problem{Error: "not_verified", Message: "the file is not verified or its key is no longer available"})
			return
		case err != nil:
			a.fail(w, r, "report file", err)
			return
		}
		defer func() { _ = opened.Body.Close() }()
		ctype, disposition := opened.File.ContentType, "inline"
		if !media.Inline(ctype) {
			ctype, disposition = "application/octet-stream", "attachment"
		}
		h := w.Header()
		h.Set("Content-Type", ctype)
		if d := mime.FormatMediaType(disposition, map[string]string{"filename": opened.File.Filename}); d != "" {
			disposition = d
		}
		h.Set("Content-Disposition", disposition)
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", reportFileCSP)
		if seeker, ok := opened.Body.(io.ReadSeeker); ok {
			http.ServeContent(w, r, "", time.Time{}, seeker)
			return
		}
		h.Set("Content-Length", strconv.FormatInt(opened.File.Size, 10))
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, opened.Body)
	})
	mux.HandleFunc("DELETE "+BasePath+"/content-reports/{report_id}/files", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r, "report_id")
		if !ok {
			return
		}
		n, err := files.ReleaseFiles(r.Context(), id)
		if err != nil {
			a.fail(w, r, "release report files", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]int64{"released": n})
	})
}

package internalapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/contentreports"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

type fakeReportFiles struct {
	files    []postgres.ContentReportFile
	released []int64
}

func (f *fakeReportFiles) Files(_ context.Context, _ int64) ([]postgres.ContentReportFile, error) {
	return f.files, nil
}

func (f *fakeReportFiles) OpenFile(_ context.Context, _ int64, n int) (contentreports.OpenedFile, error) {
	file := f.files[n]
	if file.State != postgres.ReportFileVerified {
		return contentreports.OpenedFile{}, contentreports.ErrFileNotVerified
	}
	return contentreports.OpenedFile{File: file, Body: seekableBody{strings.NewReader("<svg onload=alert(1)>")}}, nil
}

type seekableBody struct{ *strings.Reader }

func (seekableBody) Close() error { return nil }

func (f *fakeReportFiles) ReleaseFiles(_ context.Context, reportID int64) (int64, error) {
	f.released = append(f.released, reportID)
	return int64(len(f.files)), nil
}

func TestReportFileRoutes(t *testing.T) {
	f := &fakeReportFiles{files: []postgres.ContentReportFile{
		{N: 0, AttachmentID: uuid.New(), Kind: "image", Filename: "a.png", ContentType: "image/png", Size: 21, State: postgres.ReportFileVerified},
		{N: 1, AttachmentID: uuid.New(), Kind: "file", Filename: "b.svg", ContentType: "image/svg+xml", Size: 21, State: postgres.ReportFileVerified},
		{N: 2, AttachmentID: uuid.New(), Kind: "image", Filename: "c.png", ContentType: "image/png", Size: 21, State: postgres.ReportFileFailed},
	}}
	h := Handler(Options{Token: token, ReportFiles: f})
	call := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, BasePath+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	list := call(http.MethodGet, "/content-reports/9/files")
	var got struct {
		Files []reportFileView `json:"files"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &got); list.Code != http.StatusOK || err != nil || len(got.Files) != 3 || got.Files[2].State != "failed" {
		t.Fatalf("list: %d %s", list.Code, list.Body)
	}
	image := call(http.MethodGet, "/content-reports/9/files/0")
	hd := image.Header()
	if image.Code != http.StatusOK || hd.Get("Content-Type") != "image/png" || hd.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.HasPrefix(hd.Get("Content-Security-Policy"), "sandbox") || hd.Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(hd.Get("Content-Disposition"), "inline") {
		t.Fatalf("image: %d %v", image.Code, hd)
	}
	svg := call(http.MethodGet, "/content-reports/9/files/1")
	if svg.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(svg.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("svg: %v", svg.Header())
	}
	if r := call(http.MethodGet, "/content-reports/9/files/2"); r.Code != http.StatusConflict {
		t.Fatalf("failed file: %d %s", r.Code, r.Body)
	}
	if r := call(http.MethodGet, "/content-reports/9/files/10"); r.Code != http.StatusBadRequest {
		t.Fatalf("bad n: %d", r.Code)
	}
	if r := call(http.MethodDelete, "/content-reports/9/files"); r.Code != http.StatusOK || len(f.released) != 1 || f.released[0] != 9 {
		t.Fatalf("release: %d %s", r.Code, r.Body)
	}
}

func TestReportFileAnswersRanges(t *testing.T) {
	f := &fakeReportFiles{files: []postgres.ContentReportFile{
		{N: 0, AttachmentID: uuid.New(), Kind: "video", Filename: "v.mp4", ContentType: "video/mp4", Size: 21, State: postgres.ReportFileVerified},
	}}
	h := Handler(Options{Token: token, ReportFiles: f})
	get := func(rangeHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, BasePath+"/content-reports/9/files/0", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		if rangeHeader != "" {
			req.Header.Set("Range", rangeHeader)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	whole := get("")
	if whole.Code != http.StatusOK || whole.Body.String() != "<svg onload=alert(1)>" || whole.Header().Get("Accept-Ranges") != "bytes" || whole.Header().Get("Content-Length") != "21" {
		t.Fatalf("whole: %d %v %q", whole.Code, whole.Header(), whole.Body)
	}
	part := get("bytes=5-10")
	hd := part.Header()
	if part.Code != http.StatusPartialContent || part.Body.String() != "onload" || hd.Get("Content-Range") != "bytes 5-10/21" ||
		hd.Get("Content-Type") != "video/mp4" || hd.Get("Cache-Control") != "no-store" || hd.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("range: %d %v %q", part.Code, hd, part.Body)
	}
	if tail := get("bytes=15-"); tail.Code != http.StatusPartialContent || tail.Body.String() != "rt(1)>" {
		t.Fatalf("open range: %d %q", tail.Code, tail.Body)
	}
	if past := get("bytes=50-60"); past.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("range past the end: %d", past.Code)
	}
}

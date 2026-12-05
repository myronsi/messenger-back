package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/events"
	"github.com/myronsi/messenger-back/internal/media"
	"github.com/myronsi/messenger-back/internal/notifications"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/redis"
	"github.com/myronsi/messenger-back/internal/users"
)

// MediaStore is the PostgreSQL side of the media endpoints.
type MediaStore interface {
	Users() postgres.UserRepository
	Attachments() postgres.AttachmentRepository
}

// RateAllower limits an action per subject.
type RateAllower interface {
	Allow(ctx context.Context, r redis.Rate, subject string) (redis.Result, error)
}

// RateUpload limits uploads per user.
var RateUpload = redis.Rate{Name: "upload", Rate: 60, Period: time.Minute, Burst: 20}

var RateImportUpload = redis.Rate{Name: "import_upload", Rate: 1200, Period: time.Minute, Burst: 100}

var RateUploadPart = redis.Rate{Name: "upload_part", Rate: 120, Period: time.Minute, Burst: 40}

var RateKeyBundle = redis.Rate{Name: "key_bundle", Rate: 30, Period: time.Hour, Burst: 10}

type RunningImports interface {
	RunningOfUser(ctx context.Context, userID int64) ([]postgres.ChatImport, error)
}

// RateSearch limits user searches per user.
var RateSearch = redis.Rate{Name: "user_search", Rate: 60, Period: time.Minute, Burst: 20}

var RateUserLookup = redis.Rate{Name: "user_lookup", Rate: 120, Period: time.Minute, Burst: 60}

// allowN is allow for n events at once, for limiters that can count several (allow once otherwise).
func allowN(w http.ResponseWriter, r *http.Request, l RateAllower, rate redis.Rate, subject string, n int, log *slog.Logger) bool {
	nl, ok := l.(interface {
		AllowN(ctx context.Context, r redis.Rate, subject string, n int) (redis.Result, error)
	})
	if !ok || n <= 1 {
		return allow(w, r, l, rate, subject, log)
	}
	return allowWith(w, r, func() (redis.Result, error) { return nl.AllowN(r.Context(), rate, subject, n) }, rate, log)
}

// allow applies a rate limit and answers the request when it is over: 429 with Retry-After, or 503 when the
// limiter itself failed (Redis), which is no reason to blame the client. A nil limiter allows everything.
func allow(w http.ResponseWriter, r *http.Request, l RateAllower, rate redis.Rate, subject string, log *slog.Logger) bool {
	if l == nil {
		return true
	}
	return allowWith(w, r, func() (redis.Result, error) { return l.Allow(r.Context(), rate, subject) }, rate, log)
}

func allowWith(w http.ResponseWriter, r *http.Request, check func() (redis.Result, error), rate redis.Rate, log *slog.Logger) bool {
	res, err := check()
	if err != nil {
		log.WarnContext(r.Context(), "rate limit", "rate", rate.Name, "error", err)
		w.Header().Set("Retry-After", "5")
		WriteProblem(w, http.StatusServiceUnavailable, ErrorCodeInternalError)
		return false
	}
	if !res.Allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(res.RetryAfter/time.Second)+1))
		WriteProblem(w, http.StatusTooManyRequests, ErrorCodeRateLimited)
		return false
	}
	return true
}

// MediaOptions configures the media endpoints.
type MediaOptions struct {
	Service        *media.Service
	Store          MediaStore
	Directory      *users.Directory
	Limiter        RateAllower
	Events         EventEmitter
	Playback       *media.PlaybackSigner
	BasePath       string
	Log            *slog.Logger
	ProfileChanged func(ctx context.Context, userID, version int64)
	Imports        RunningImports
}

// MediaServer implements uploads, downloads and avatars.
type MediaServer struct {
	o MediaOptions
}

// NewMediaServer returns the media endpoints.
func NewMediaServer(o MediaOptions) *MediaServer {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return &MediaServer{o: o}
}

// UploadPath is the route of uploads, which gets the upload size limit instead of HTTP_MAX_BODY_BYTES.
func UploadPath(basePath string) string { return basePath + "/attachments" }

func sessionsPath(uploadPath string) string {
	return strings.TrimSuffix(uploadPath, "/attachments") + "/upload-sessions/"
}

func isChunkPath(p, uploadPath string) bool {
	return strings.HasPrefix(p, sessionsPath(uploadPath)) && strings.HasSuffix(p, "/chunks")
}

func isCompletePath(p, uploadPath string) bool {
	return strings.HasPrefix(p, sessionsPath(uploadPath)) && strings.HasSuffix(p, "/complete")
}

// uploadForm is the multipart request: the file part is spooled to a temporary file.
type uploadForm struct {
	file       *os.File
	filename   string
	purpose    string
	kind       string
	encrypted  bool
	part       string
	bundle     bundleIDs
	durationMS *int
	waveform   []int
	startMS    *int
	endMS      *int
	crop       [3]*float64
}

func (f *uploadForm) stickerCrop() (*media.StickerCrop, bool) {
	x, y, size := f.crop[0], f.crop[1], f.crop[2]
	if x == nil && y == nil && size == nil {
		return nil, true
	}
	if x == nil || y == nil || size == nil {
		return nil, false
	}
	return &media.StickerCrop{X: *x, Y: *y, Size: *size}, true
}

type bundleIDs struct {
	chatID      *int64
	recipientID *int64
}

func (b bundleIDs) target() (*media.BundleTarget, bool) {
	if b.chatID == nil && b.recipientID == nil {
		return nil, true
	}
	if b.chatID == nil || b.recipientID == nil {
		return nil, false
	}
	return &media.BundleTarget{ChatID: *b.chatID, RecipientID: *b.recipientID}, true
}

func (f *uploadForm) close() {
	if f.file != nil {
		_ = f.file.Close()
		_ = os.Remove(f.file.Name())
	}
}

var (
	errFormInvalid   = errors.New("invalid upload form")
	errUploadLimited = errors.New("upload rate limited")
)

// formError keeps a body over the size limit recognisable (413); any other failure to read the form is the
// client's (malformed multipart, a truncated body, an abort or a read timeout).
func formError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return err
	}
	return fmt.Errorf("%w: %w", errFormInvalid, err)
}

func readUploadForm(r *http.Request, limit int64, beforeFile func(*uploadForm) error) (*uploadForm, error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, errFormInvalid
	}
	f := &uploadForm{}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			f.close()
			return nil, formError(err)
		}
		name := part.FormName()
		if name == "file" {
			if f.file != nil {
				f.close()
				return nil, errFormInvalid
			}
			if err := beforeFile(f); err != nil {
				return nil, err
			}
			tmp, err := os.CreateTemp("", "messenger-upload-*")
			if err != nil {
				return nil, err
			}
			f.file, f.filename = tmp, part.FileName()
			n, err := io.Copy(tmp, io.LimitReader(part, limit+1))
			if err != nil {
				f.close()
				return nil, formError(err)
			}
			if n > limit {
				f.close()
				return nil, media.ErrTooLarge
			}
			if _, err := tmp.Seek(0, io.SeekStart); err != nil {
				f.close()
				return nil, err
			}
			continue
		}
		value, err := io.ReadAll(io.LimitReader(part, 4096))
		if err != nil {
			f.close()
			return nil, errFormInvalid
		}
		v := strings.TrimSpace(string(value))
		switch name {
		case "purpose":
			f.purpose = v
		case "kind":
			f.kind = v
		case "encrypted":
			b, err := strconv.ParseBool(v)
			if err != nil {
				f.close()
				return nil, errFormInvalid
			}
			f.encrypted = b
		case "part":
			f.part = v
		case "chat_id", "recipient_id":
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil || id <= 0 {
				f.close()
				return nil, errFormInvalid
			}
			if name == "chat_id" {
				f.bundle.chatID = &id
			} else {
				f.bundle.recipientID = &id
			}
		case "duration_ms":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				f.close()
				return nil, errFormInvalid
			}
			f.durationMS = &n
		case "start_ms", "end_ms":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				f.close()
				return nil, errFormInvalid
			}
			if name == "start_ms" {
				f.startMS = &n
			} else {
				f.endMS = &n
			}
		case "crop_x", "crop_y", "crop_size":
			n, err := strconv.ParseFloat(v, 64)
			if err != nil || n < 0 || n > 1 {
				f.close()
				return nil, errFormInvalid
			}
			f.crop[map[string]int{"crop_x": 0, "crop_y": 1, "crop_size": 2}[name]] = &n
		case "waveform":
			// A JSON array, or one value per field.
			if strings.HasPrefix(v, "[") {
				var arr []int
				if json.Unmarshal(value, &arr) != nil || len(arr) > 128 {
					f.close()
					return nil, errFormInvalid
				}
				f.waveform = arr
			} else if n, err := strconv.Atoi(v); err == nil && len(f.waveform) < 128 {
				f.waveform = append(f.waveform, n)
			}
		}
	}
	if f.file == nil || !UploadPurpose(f.purpose).Valid() {
		f.close()
		return nil, errFormInvalid
	}
	return f, nil
}

func (m *MediaServer) ownRunningImport(r *http.Request, userID int64, importID *int64) bool {
	if importID == nil || m.o.Imports == nil {
		return false
	}
	running, err := m.o.Imports.RunningOfUser(r.Context(), userID)
	if err != nil {
		m.o.Log.WarnContext(r.Context(), "running imports", "error", err)
		return false
	}
	for _, imp := range running {
		if imp.ID == *importID {
			return true
		}
	}
	return false
}

// UploadAttachment implements POST /attachments.
func (m *MediaServer) UploadAttachment(w http.ResponseWriter, r *http.Request, params UploadAttachmentParams) {
	p, ok := PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, ErrorCodeUnauthenticated)
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "multipart/form-data" {
		WriteProblem(w, http.StatusUnsupportedMediaType, ErrorCodeUnsupportedMediaType)
		return
	}
	var importID *int64
	if params.ImportId != nil {
		id, ok := parseID(w, "import_id", *params.ImportId)
		if !ok {
			return
		}
		importID = &id
	}
	forImport := m.ownRunningImport(r, p.UserID, importID)
	limited := false
	form, err := readUploadForm(r, m.o.Service.Limits().Max(), func(f *uploadForm) error {
		rate := RateUpload
		switch {
		case forImport:
			rate = RateImportUpload
		case f.purpose == string(UploadPurposeKeyBundle):
			rate = RateKeyBundle
		case f.encrypted && f.part != "":
			rate = RateUploadPart
		}
		if !allow(w, r, m.o.Limiter, rate, strconv.FormatInt(p.UserID, 10), m.o.Log) {
			limited = true
			return errUploadLimited
		}
		return nil
	})
	if limited {
		return
	}
	if err != nil {
		m.uploadFailed(w, r, err)
		return
	}
	defer form.close()
	crop, ok := form.stickerCrop()
	if !ok {
		WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "crop_size", Message: "send crop_x, crop_y and crop_size together"})
		return
	}
	bundle, ok := form.bundle.target()
	if !ok {
		WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "recipient_id", Message: "send chat_id and recipient_id together"})
		return
	}
	a, tags, err := m.o.Service.UploadWithTags(r.Context(), media.Upload{
		UploaderID: p.UserID, Purpose: form.purpose, Kind: form.kind, Filename: form.filename,
		Body: form.file, DurationMS: form.durationMS, Waveform: form.waveform, StartMS: form.startMS, EndMS: form.endMS, Crop: crop,
		ForImport: forImport, Encrypted: form.encrypted, Part: form.part, Bundle: bundle,
	})
	if err != nil {
		m.uploadFailed(w, r, err)
		return
	}
	out := PresentAttachment(a, "", m.o.BasePath)
	if form.purpose == string(UploadPurposeProfileMusic) {
		out.Tags = &AudioTags{Title: tags.Title, Artist: tags.Artist, Album: tags.Album}
	}
	writeJSONStatus(w, http.StatusCreated, out)
}

func (m *MediaServer) uploadFailed(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, media.ErrBundleTarget):
		WriteProblem(w, http.StatusForbidden, ErrorCodeForbidden)
	case errors.Is(err, media.ErrTooLarge), errors.Is(err, media.ErrImageTooLarge), errors.As(err, &tooLarge):
		WriteProblem(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge)
	case errors.Is(err, media.ErrUnsupported):
		WriteProblem(w, http.StatusUnsupportedMediaType, ErrorCodeUnsupportedMediaType)
	case errors.Is(err, media.ErrInvalid), errors.Is(err, errFormInvalid):
		WriteProblem(w, http.StatusBadRequest, ErrorCodeInvalidRequest)
	case errors.Is(err, media.ErrBusy):
		w.Header().Set("Retry-After", "10")
		WriteProblem(w, http.StatusServiceUnavailable, ErrorCodeInternalError)
	default:
		m.o.Log.ErrorContext(r.Context(), "upload failed", "error", err)
		WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
	}
}

const cacheForever = "private, max-age=31536000, immutable"

// serve writes a download: a redirect to object storage, or the bytes with headers no browser can turn
// into a page. Byte ranges are served (players need them to seek, and Safari to play at all); etag names
// the stored bytes, which never change.
func (m *MediaServer) serve(w http.ResponseWriter, r *http.Request, d media.Download, cache, etag string) {
	serveDownload(w, r, d, cache, etag)
}

func serveDownload(w http.ResponseWriter, r *http.Request, d media.Download, cache, etag string) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Add("Vary", "Authorization")
	if d.RedirectURL != "" {
		// The signed URL expires within minutes, so the redirect must not outlive it in a cache.
		h.Set("Cache-Control", "no-store")
		http.Redirect(w, r, d.RedirectURL, http.StatusFound)
		return
	}
	defer func() { _ = d.Object.Body.Close() }()
	h.Set("Cache-Control", cache)
	h.Set("Content-Type", d.ContentType)
	h.Set("Content-Disposition", d.Disposition)
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if etag != "" {
		h.Set("ETag", `"`+etag+`"`)
	}
	if rs, ok := d.Object.Body.(io.ReadSeeker); ok {
		http.ServeContent(w, r, "", time.Time{}, rs)
		return
	}
	if d.Object.Size >= 0 {
		h.Set("Content-Length", strconv.FormatInt(d.Object.Size, 10))
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, d.Object.Body)
	}
}

// GetAttachmentContent implements GET /attachments/{id}/content.
func (m *MediaServer) GetAttachmentContent(w http.ResponseWriter, r *http.Request, id AttachmentId, params GetAttachmentContentParams) {
	variant, suffix := contentVariant(params.Variant)
	var d media.Download
	var err error
	cache := cacheForever
	if p, ok := PrincipalFrom(r.Context()); ok {
		d, err = m.o.Service.Open(r.Context(), p.UserID, id, variant)
	} else if params.Pt != nil && m.o.Playback != nil {
		if _, valid := m.o.Playback.Verify(*params.Pt, id); !valid {
			writeUnauthorized(w, ErrorCodeUnauthenticated)
			return
		}
		cache = "private, max-age=300"
		d, err = m.o.Service.OpenUnchecked(r.Context(), id, variant)
	} else {
		writeUnauthorized(w, ErrorCodeUnauthenticated)
		return
	}
	if errors.Is(err, media.ErrNoAccess) {
		WriteProblem(w, http.StatusNotFound, ErrorCodeNotFound)
		return
	}
	if err != nil {
		m.o.Log.ErrorContext(r.Context(), "open attachment", "error", err)
		WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
		return
	}
	if variant == media.VariantThumbnail && d.Legacy {
		cache = "private, max-age=3600"
	}
	if d.Pending {
		cache = "private, no-cache"
	}
	m.serve(w, r, d, cache, id.String()+suffix+d.ETagSuffix)
}

// SetMyAvatar implements PUT /me/avatar.
func (m *MediaServer) SetMyAvatar(w http.ResponseWriter, r *http.Request, _ SetMyAvatarParams) {
	p, ok := PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, ErrorCodeUnauthenticated)
		return
	}
	var body SetAvatarRequest
	if !decode(w, r, &body) {
		return
	}
	before := profileVersionOf(r.Context(), m.o.Store.Users(), p.UserID)
	a, err := m.o.Store.Attachments().Get(r.Context(), body.AttachmentId)
	if errors.Is(err, postgres.ErrNotFound) || (err == nil && (a.Purpose != postgres.PurposeAvatar || a.UploaderID == nil || *a.UploaderID != p.UserID)) {
		WriteProblem(w, http.StatusBadRequest, ErrorCodeValidationFailed, ProblemError{Field: "attachment_id", Message: "not one of your avatar uploads"})
		return
	}
	if err == nil {
		id := body.AttachmentId
		err = m.o.Store.Attachments().SetUserAvatar(r.Context(), p.UserID, &id)
	}
	m.answerMe(w, r, p.UserID, "set avatar", err, before)
}

func (m *MediaServer) DeleteMyAvatar(w http.ResponseWriter, r *http.Request, avatarID Id, _ DeleteMyAvatarParams) {
	p, ok := PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, ErrorCodeUnauthenticated)
		return
	}
	version, ok := parseID(w, "avatar_id", avatarID)
	if !ok {
		return
	}
	before := profileVersionOf(r.Context(), m.o.Store.Users(), p.UserID)
	err := m.o.Store.Attachments().DeleteUserAvatar(r.Context(), p.UserID, version)
	if errors.Is(err, postgres.ErrNotFound) {
		WriteProblem(w, http.StatusNotFound, ErrorCodeNotFound)
		return
	}
	m.answerMe(w, r, p.UserID, "delete avatar", err, before)
}

func (m *MediaServer) answerMe(w http.ResponseWriter, r *http.Request, userID int64, action string, err error, before int64) {
	if err != nil {
		m.o.Log.ErrorContext(r.Context(), action, "error", err)
		WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
		return
	}
	if m.o.Events != nil {
		if err := m.o.Events.Emit(context.WithoutCancel(r.Context()), events.Event{Type: events.UserUpdated, UserID: userID, ActorID: userID}); err != nil {
			m.o.Log.WarnContext(r.Context(), "emit event", "type", events.UserUpdated, "error", err)
		}
	}
	u, err := m.o.Store.Users().Get(r.Context(), userID)
	if err != nil {
		WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
		return
	}
	if m.o.ProfileChanged != nil && u.ProfileVersion != before {
		m.o.ProfileChanged(context.WithoutCancel(r.Context()), userID, u.ProfileVersion)
	}
	media, err := m.o.Directory.MediaOf(r.Context(), u)
	if err != nil {
		WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
		return
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, PresentMe(u, m.o.BasePath, media))
}

// avatarVisible tells whether the viewer may see the user's avatar, and returns the user.
func (m *MediaServer) avatarVisible(ctx context.Context, viewer, userID int64) (postgres.User, bool, error) {
	views, err := m.o.Directory.ForViewer(ctx, viewer, []int64{userID})
	if err != nil {
		return postgres.User{}, false, err
	}
	v := views[userID]
	if v.IsDeleted || v.AvatarURL == nil {
		return postgres.User{}, false, nil
	}
	u, err := m.o.Store.Users().Get(ctx, userID)
	if err != nil {
		return postgres.User{}, false, err
	}
	return u, true, nil
}

// GetUserAvatar implements GET /users/{id}/avatar.
func (m *MediaServer) GetUserAvatar(w http.ResponseWriter, r *http.Request, userID UserId, params GetUserAvatarParams) {
	p, ok := PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, ErrorCodeUnauthenticated)
		return
	}
	uid, err := strconv.ParseInt(userID, 10, 64)
	if err != nil {
		WriteProblem(w, http.StatusNotFound, ErrorCodeNotFound)
		return
	}
	u, visible, err := m.avatarVisible(r.Context(), p.UserID, uid)
	if err != nil {
		m.o.Log.ErrorContext(r.Context(), "avatar visibility", "error", err)
		WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
		return
	}
	var attachment *uuid.UUID
	if visible {
		attachment = u.AvatarAttachmentID
		if params.Version != nil {
			attachment = nil
			if vid, err := strconv.ParseInt(*params.Version, 10, 64); err == nil {
				if hist, err := m.o.Store.Attachments().AvatarHistory(r.Context(), uid, vid+1, 1); err == nil && len(hist) == 1 && hist[0].ID == vid {
					attachment = &hist[0].AttachmentID
				}
			}
		}
	}
	cache := "private, max-age=60"
	if attachment != nil && params.Version == nil && params.Rev != nil && *params.Rev == attachment.String() {
		cache = cacheForever
	}
	m.serveAvatar(w, r, attachment, params.Size, cache)
}

func (m *MediaServer) ServeNotificationImage(w http.ResponseWriter, r *http.Request, src notifications.ImageSource) {
	variant, suffix := media.VariantOriginal, ""
	switch src.Size {
	case notifications.ImageDisplay:
		variant, suffix = media.VariantDisplay, "-display"
	case notifications.ImageThumbnail:
		variant, suffix = media.VariantThumbnail, "-thumbnail"
	case notifications.ImageStill:
		variant, suffix = media.VariantPanel, "-panel"
	}
	d, err := m.o.Service.OpenUnchecked(r.Context(), src.Attachment, variant)
	if errors.Is(err, media.ErrNoAccess) {
		WriteProblem(w, http.StatusNotFound, ErrorCodeNotFound)
		return
	}
	if err != nil {
		m.o.Log.ErrorContext(r.Context(), "open notification image", "error", err)
		WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
		return
	}
	m.serve(w, r, d, "private, max-age=3600", src.Attachment.String()+suffix)
}

func (m *MediaServer) ServeChatAvatar(w http.ResponseWriter, r *http.Request, attachment *uuid.UUID, size int) {
	m.serveAvatar(w, r, attachment, &size, "private, max-age=60")
}

func (m *MediaServer) serveAvatar(w http.ResponseWriter, r *http.Request, attachment *uuid.UUID, size *int, cache string) {
	if attachment == nil {
		serveDefaultAvatar(w)
		return
	}
	variant, suffix := media.VariantOriginal, ""
	if size != nil {
		variant = media.AvatarSizeVariant(*size)
		if variant != media.VariantOriginal {
			suffix = "-" + media.AvatarVariantFor(*size)
		}
	}
	d, err := m.o.Service.OpenUnchecked(r.Context(), *attachment, variant)
	if errors.Is(err, media.ErrNoAccess) {
		serveDefaultAvatar(w)
		return
	}
	if err != nil {
		m.o.Log.ErrorContext(r.Context(), "open avatar", "error", err)
		WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
		return
	}
	m.serve(w, r, d, cache, attachment.String()+suffix)
}

// ListUserAvatars implements GET /users/{id}/avatars.
func (m *MediaServer) ListUserAvatars(w http.ResponseWriter, r *http.Request, userID UserId, params ListUserAvatarsParams) {
	p, ok := PrincipalFrom(r.Context())
	if !ok {
		writeUnauthorized(w, ErrorCodeUnauthenticated)
		return
	}
	uid, err := strconv.ParseInt(userID, 10, 64)
	if err != nil {
		WriteProblem(w, http.StatusNotFound, ErrorCodeNotFound)
		return
	}
	limit := 50
	if params.Limit != nil {
		limit = min(max(*params.Limit, 1), 100)
	}
	var before int64
	if params.After != nil && *params.After != "" {
		if before, err = strconv.ParseInt(*params.After, 10, 64); err != nil || before <= 0 {
			WriteProblem(w, http.StatusBadRequest, ErrorCodeInvalidRequest)
			return
		}
	}
	type page struct {
		Items      []AvatarVersion `json:"items"`
		NextCursor *string         `json:"next_cursor"`
	}
	out := page{Items: []AvatarVersion{}}
	_, visible, err := m.avatarVisible(r.Context(), p.UserID, uid)
	if err != nil {
		WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
		return
	}
	if visible {
		hist, err := m.o.Store.Attachments().AvatarHistory(r.Context(), uid, before, limit+1)
		if err != nil {
			WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
			return
		}
		for i, h := range hist {
			if i == limit {
				next := strconv.FormatInt(hist[i-1].ID, 10)
				out.NextCursor = &next
				break
			}
			url := m.o.BasePath + "/users/" + userID + "/avatar?version=" + strconv.FormatInt(h.ID, 10)
			out.Items = append(out.Items, AvatarVersion{Id: FormatID(h.ID), Url: url, CreatedAt: h.CreatedAt.UTC()})
		}
	}
	writeJSONStatus(w, http.StatusOK, out)
}

var defaultAvatar = sync.OnceValue(func() []byte {
	const size = 128
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	bg, fg := color.RGBA{0xC8, 0xCE, 0xD6, 0xFF}, color.RGBA{0x8A, 0x94, 0xA3, 0xFF}
	for y := range size {
		for x := range size {
			c := bg
			dx, dy := x-size/2, y-size*2/5
			if dx*dx+dy*dy < (size/5)*(size/5) || (y > size*2/3 && dx*dx < (size*7/20)*(size*7/20)-(y-size)*(y-size)/2) {
				c = fg
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
})

func serveDefaultAvatar(w http.ResponseWriter) {
	data := defaultAvatar()
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=60")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

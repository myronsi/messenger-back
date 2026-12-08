package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/gzip"

	"github.com/myronsi/messenger-back/internal/e2ee"
	"github.com/myronsi/messenger-back/internal/store/redis"
)

var (
	RateE2EEUpload      = redis.Rate{Name: "e2ee_upload", Rate: 30, Period: time.Minute, Burst: 30}
	RateE2EEQuery       = redis.Rate{Name: "e2ee_query", Rate: 60, Period: time.Minute, Burst: 60}
	RateE2EEClaim       = redis.Rate{Name: "e2ee_claim", Rate: 60, Period: time.Minute, Burst: 60}
	RateE2EESigning     = redis.Rate{Name: "e2ee_signing", Rate: 10, Period: time.Minute, Burst: 10}
	RateE2EESignatures  = redis.Rate{Name: "e2ee_signatures", Rate: 30, Period: time.Minute, Burst: 30}
	RateE2EEToDevice    = redis.Rate{Name: "e2ee_to_device", Rate: 120, Period: time.Minute, Burst: 120}
	RateE2EESync        = redis.Rate{Name: "e2ee_sync", Rate: 240, Period: time.Minute, Burst: 240}
	RateE2EEAccountData = redis.Rate{Name: "e2ee_account_data", Rate: 30, Period: time.Minute, Burst: 30}
	RateE2EEBackup      = redis.Rate{Name: "e2ee_backup", Rate: 60, Period: time.Minute, Burst: 60}
	RateE2EEBackupRead  = redis.Rate{Name: "e2ee_backup_read", Rate: 120, Period: time.Hour, Burst: 120}
	RateE2EEReauth      = redis.Rate{Name: "e2ee_reauth", Rate: 10, Period: 15 * time.Minute, Burst: 10}
)

type E2EEOptions struct {
	Service      *e2ee.Service
	Limiter      RateAllower
	Log          *slog.Logger
	MaxBodyBytes int64
}

type E2EEServer struct {
	o        E2EEOptions
	authFail func(w http.ResponseWriter, r *http.Request, err error, withSession bool)
}

func NewE2EEServer(o E2EEOptions) *E2EEServer {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.MaxBodyBytes <= 0 {
		o.MaxBodyBytes = 1 << 20
	}
	return &E2EEServer{o: o}
}

func (s *Server) WithE2EE(e *E2EEServer) *Server {
	if e == nil || e.o.Service == nil {
		s.e2ee = nil
		return s
	}
	if s.AuthServer != nil {
		e.authFail = s.fail
	}
	s.e2ee = e
	return s
}

func (e *E2EEServer) begin(w http.ResponseWriter, r *http.Request, rate redis.Rate) (e2ee.Principal, bool) {
	return e.beginFor(w, r, rate, false)
}

func (e *E2EEServer) beginFor(w http.ResponseWriter, r *http.Request, rate redis.Rate, perSession bool) (e2ee.Principal, bool) {
	p, ok := principalOr401(w, r)
	if !ok {
		return e2ee.Principal{}, false
	}
	subject := strconv.FormatInt(p.UserID, 10)
	if perSession {
		subject = p.SessionID.String()
	}
	if !allow(w, r, e.o.Limiter, rate, subject, e.o.Log) {
		return e2ee.Principal{}, false
	}
	return e2ee.Principal{UserID: p.UserID, SessionID: p.SessionID}, true
}

const strongReauthMessage = "Confirm with your two-factor code or your recovery key. The password alone is not enough to reset history protection. A two-factor or recovery key set up in the last 24 hours counts only after 24 hours, so someone who learned your password cannot add one and reset right away."

func (e *E2EEServer) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, e2ee.ErrInvalid):
		_, msg, _ := strings.Cut(err.Error(), ": ")
		WriteProblem(w, http.StatusBadRequest, ErrorCodeInvalidRequest, ProblemError{Message: msg})
	case errors.Is(err, e2ee.ErrNotFound):
		WriteProblem(w, http.StatusNotFound, ErrorCodeNotFound)
	case errors.Is(err, e2ee.ErrConflict):
		WriteProblem(w, http.StatusConflict, ErrorCodeConflict)
	case errors.Is(err, e2ee.ErrLimit):
		WriteProblem(w, http.StatusConflict, ErrorCodeLimitReached)
	case errors.Is(err, e2ee.ErrForbidden):
		WriteProblem(w, http.StatusForbidden, ErrorCodeForbidden)
	case errors.Is(err, e2ee.ErrReauthRequired):
		WriteProblem(w, http.StatusForbidden, ErrorCodeReauthRequired)
	case errors.Is(err, e2ee.ErrStrongReauth):
		WriteProblem(w, http.StatusForbidden, ErrorCodeStrongReauthRequired, ProblemError{Message: strongReauthMessage})
	case errors.Is(err, e2ee.ErrPrecondition):
		WriteProblem(w, http.StatusPreconditionFailed, ErrorCodePreconditionFailed)
	case errors.Is(err, e2ee.ErrOnboardingClosed):
		WriteProblem(w, http.StatusForbidden, ErrorCodeE2eeOnboardingClosed)
	case e.authFail != nil:
		e.authFail(w, r, err, true)
	default:
		e.o.Log.ErrorContext(r.Context(), what, "error", err)
		WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
	}
}

func (e *E2EEServer) ok(w http.ResponseWriter, v any) {
	noStore(w)
	writeJSONStatus(w, http.StatusOK, v)
}

func (e *E2EEServer) ReauthenticateE2EE(w http.ResponseWriter, r *http.Request, _ ReauthenticateE2EEParams) {
	p, ok := e.beginFor(w, r, RateE2EEReauth, true)
	if !ok {
		return
	}
	var body e2ee.Reauth
	if !decode(w, r, &body) {
		return
	}
	out, err := e.o.Service.Reauthenticate(r.Context(), p, body)
	if err != nil {
		e.fail(w, r, "e2ee reauthenticate", err)
		return
	}
	e.ok(w, out)
}

func (e *E2EEServer) UploadE2EEKeys(w http.ResponseWriter, r *http.Request, _ UploadE2EEKeysParams) {
	p, ok := e.begin(w, r, RateE2EEUpload)
	if !ok {
		return
	}
	var body e2ee.UploadRequest
	if !decode(w, r, &body) {
		return
	}
	out, err := e.o.Service.Upload(r.Context(), p, body)
	if err != nil {
		e.fail(w, r, "e2ee upload keys", err)
		return
	}
	e.ok(w, out)
}

func (e *E2EEServer) QueryE2EEKeys(w http.ResponseWriter, r *http.Request, _ QueryE2EEKeysParams) {
	p, ok := e.begin(w, r, RateE2EEQuery)
	if !ok {
		return
	}
	var body e2ee.QueryRequest
	if !decode(w, r, &body) {
		return
	}
	out, err := e.o.Service.Query(r.Context(), p, body)
	if err != nil {
		e.fail(w, r, "e2ee query keys", err)
		return
	}
	e.ok(w, out)
}

func (e *E2EEServer) ClaimE2EEKeys(w http.ResponseWriter, r *http.Request, _ ClaimE2EEKeysParams) {
	p, ok := e.begin(w, r, RateE2EEClaim)
	if !ok {
		return
	}
	var body e2ee.ClaimRequest
	if !decode(w, r, &body) {
		return
	}
	out, err := e.o.Service.Claim(r.Context(), p, body)
	if err != nil {
		e.fail(w, r, "e2ee claim keys", err)
		return
	}
	e.ok(w, out)
}

func (e *E2EEServer) UploadE2EESigningKeys(w http.ResponseWriter, r *http.Request, _ UploadE2EESigningKeysParams) {
	p, ok := e.begin(w, r, RateE2EESigning)
	if !ok {
		return
	}
	var body e2ee.SigningKeysRequest
	if !decode(w, r, &body) {
		return
	}
	if err := e.o.Service.UploadSigningKeys(r.Context(), p, body); err != nil {
		e.fail(w, r, "e2ee upload signing keys", err)
		return
	}
	e.ok(w, struct{}{})
}

func (e *E2EEServer) UploadE2EESignatures(w http.ResponseWriter, r *http.Request, _ UploadE2EESignaturesParams) {
	p, ok := e.begin(w, r, RateE2EESignatures)
	if !ok {
		return
	}
	var body map[string]map[string]json.RawMessage
	if !decode(w, r, &body) {
		return
	}
	out, err := e.o.Service.UploadSignatures(r.Context(), p, body)
	if err != nil {
		e.fail(w, r, "e2ee upload signatures", err)
		return
	}
	e.ok(w, out)
}

func (e *E2EEServer) SendE2EEToDevice(w http.ResponseWriter, r *http.Request, eventType string, txnID string, _ SendE2EEToDeviceParams) {
	p, ok := e.begin(w, r, RateE2EEToDevice)
	if !ok {
		return
	}
	if !e.inflate(w, r) {
		return
	}
	var body e2ee.ToDeviceRequest
	if !decode(w, r, &body) {
		return
	}
	if err := e.o.Service.SendToDevice(r.Context(), p, eventType, txnID, body); err != nil {
		e.fail(w, r, "e2ee send to device", err)
		return
	}
	e.ok(w, struct{}{})
}

func (e *E2EEServer) SyncE2EE(w http.ResponseWriter, r *http.Request, params SyncE2EEParams) {
	p, ok := e.beginFor(w, r, RateE2EESync, true)
	if !ok {
		return
	}
	since := ""
	if params.Since != nil {
		since = *params.Since
	}
	out, err := e.o.Service.Sync(r.Context(), p, since)
	if err != nil {
		e.fail(w, r, "e2ee sync", err)
		return
	}
	e.ok(w, out)
}

func (e *E2EEServer) GetE2EEAccountData(w http.ResponseWriter, r *http.Request, dataType string, _ GetE2EEAccountDataParams) {
	p, ok := e.begin(w, r, RateE2EESync)
	if !ok {
		return
	}
	content, version, err := e.o.Service.AccountData(r.Context(), p, dataType)
	if err != nil {
		e.fail(w, r, "e2ee account data", err)
		return
	}
	w.Header().Set("ETag", accountDataETag(version))
	e.ok(w, content)
}

func accountDataETag(version int64) string { return `"` + strconv.FormatInt(version, 10) + `"` }

var quotedETag = regexp.MustCompile(`^"([\x21\x23-\x7e]*)"$`)

func accountDataPrecondition(h http.Header, body *e2ee.AccountDataRequest) *ProblemError {
	match, none := h.Values("If-Match"), h.Values("If-None-Match")
	switch {
	case len(match) > 0 && len(none) > 0:
		return &ProblemError{Field: "If-Match", Message: "send If-Match or If-None-Match, not both"}
	case len(none) > 0:
		if len(none) != 1 || strings.TrimSpace(none[0]) != "*" {
			return &ProblemError{Field: "If-None-Match", Message: "only * is supported"}
		}
		body.IfNoneMatch = true
	case len(match) > 0:
		m := quotedETag.FindStringSubmatch(strings.TrimSpace(match[0]))
		if len(match) != 1 || m == nil {
			return &ProblemError{Field: "If-Match", Message: "one quoted ETag"}
		}
		version, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || version <= 0 {
			version = -1
		}
		body.IfMatch = &version
	}
	return nil
}

func (e *E2EEServer) PutE2EEAccountData(w http.ResponseWriter, r *http.Request, dataType string, _ PutE2EEAccountDataParams) {
	p, ok := e.begin(w, r, RateE2EEAccountData)
	if !ok {
		return
	}
	var body e2ee.AccountDataRequest
	if !decode(w, r, &body) {
		return
	}
	if problem := accountDataPrecondition(r.Header, &body); problem != nil {
		WriteProblem(w, http.StatusBadRequest, ErrorCodeInvalidRequest, *problem)
		return
	}
	version, err := e.o.Service.SetAccountData(r.Context(), p, dataType, body)
	if err != nil {
		e.fail(w, r, "e2ee set account data", err)
		return
	}
	w.Header().Set("ETag", accountDataETag(version))
	w.WriteHeader(http.StatusNoContent)
}

func (e *E2EEServer) GetCurrentE2EEBackup(w http.ResponseWriter, r *http.Request, _ GetCurrentE2EEBackupParams) {
	p, ok := e.begin(w, r, RateE2EESync)
	if !ok {
		return
	}
	out, err := e.o.Service.CurrentBackup(r.Context(), p)
	if err != nil {
		e.fail(w, r, "e2ee current backup", err)
		return
	}
	e.ok(w, out)
}

func (e *E2EEServer) CreateE2EEBackup(w http.ResponseWriter, r *http.Request, _ CreateE2EEBackupParams) {
	p, ok := e.begin(w, r, RateE2EEBackup)
	if !ok {
		return
	}
	var body e2ee.BackupVersionRequest
	if !decode(w, r, &body) {
		return
	}
	out, err := e.o.Service.CreateBackup(r.Context(), p, body)
	if err != nil {
		e.fail(w, r, "e2ee create backup", err)
		return
	}
	e.ok(w, out)
}

func (e *E2EEServer) GetE2EEBackup(w http.ResponseWriter, r *http.Request, version E2EEBackupVersionPath, _ GetE2EEBackupParams) {
	p, ok := e.begin(w, r, RateE2EESync)
	if !ok {
		return
	}
	out, err := e.o.Service.Backup(r.Context(), p, version)
	if err != nil {
		e.fail(w, r, "e2ee backup", err)
		return
	}
	e.ok(w, out)
}

func (e *E2EEServer) UpdateE2EEBackup(w http.ResponseWriter, r *http.Request, version E2EEBackupVersionPath, _ UpdateE2EEBackupParams) {
	p, ok := e.begin(w, r, RateE2EEBackup)
	if !ok {
		return
	}
	var body e2ee.BackupVersionRequest
	if !decode(w, r, &body) {
		return
	}
	if err := e.o.Service.UpdateBackup(r.Context(), p, version, body); err != nil {
		e.fail(w, r, "e2ee update backup", err)
		return
	}
	e.ok(w, struct{}{})
}

func (e *E2EEServer) DeleteE2EEBackup(w http.ResponseWriter, r *http.Request, version E2EEBackupVersionPath, _ DeleteE2EEBackupParams) {
	p, ok := e.begin(w, r, RateE2EEBackup)
	if !ok {
		return
	}
	var body e2ee.BackupDeleteRequest
	if !decode(w, r, &body) {
		return
	}
	if err := e.o.Service.DeleteBackup(r.Context(), p, version, body); err != nil {
		e.fail(w, r, "e2ee delete backup", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (e *E2EEServer) PutE2EEBackupKeys(w http.ResponseWriter, r *http.Request, params PutE2EEBackupKeysParams) {
	p, ok := e.begin(w, r, RateE2EEBackup)
	if !ok {
		return
	}
	var body e2ee.BackupKeys
	if !decode(w, r, &body) {
		return
	}
	out, err := e.o.Service.PutBackupKeys(r.Context(), p, params.Version, body)
	if err != nil {
		e.fail(w, r, "e2ee put backup keys", err)
		return
	}
	e.ok(w, out)
}

func (e *E2EEServer) GetE2EEBackupKeys(w http.ResponseWriter, r *http.Request, params GetE2EEBackupKeysParams) {
	p, ok := e.begin(w, r, RateE2EEBackupRead)
	if !ok {
		return
	}
	from, limit := "", 0
	if params.From != nil {
		from = *params.From
	}
	if params.Limit != nil {
		limit = *params.Limit
	}
	out, err := e.o.Service.BackupKeys(r.Context(), p, params.Version, from, limit)
	if err != nil {
		e.fail(w, r, "e2ee backup keys", err)
		return
	}
	e.ok(w, out)
}

type inflatedBody struct {
	io.Reader
	io.Closer
}

func (e *E2EEServer) inflate(w http.ResponseWriter, r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))) {
	case "", "identity":
		return true
	case "gzip":
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			writeBodyError(w, err)
			return false
		}
		r.Body = http.MaxBytesReader(w, inflatedBody{Reader: zr, Closer: r.Body}, e.o.MaxBodyBytes)
		r.Header.Del("Content-Encoding")
		return true
	default:
		WriteProblem(w, http.StatusUnsupportedMediaType, ErrorCodeUnsupportedMediaType)
		return false
	}
}

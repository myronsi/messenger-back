package e2ee

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

var (
	ErrInvalid          = errors.New("invalid request")
	ErrForbidden        = errors.New("forbidden")
	ErrNotFound         = errors.New("not found")
	ErrConflict         = errors.New("conflict")
	ErrLimit            = errors.New("limit reached")
	ErrReauthRequired   = errors.New("reauthentication required")
	ErrStrongReauth     = errors.New("reauthentication with two-factor or the recovery key required")
	ErrPrecondition     = errors.New("the stored entry does not match the precondition")
	ErrOnboardingClosed = errors.New("end-to-end encryption onboarding is stopped on this server")
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

type Config struct {
	ServerName          string
	OnboardingStopped   bool
	MaxOneTimeKeys      int
	MaxUploadKeys       int
	MaxKeyBytes         int
	MaxDeviceKeyBytes   int
	MaxQueryUsers       int
	MaxClaims           int
	MaxSignatures       int
	MaxToDeviceMessages int
	MaxToDeviceBytes    int
	InboxEntries        int
	InboxBytes          int64
	MaxSyncEvents       int
	AccountDataBytes    int
	AuthDataBytes       int
	BackupKeys          int
	BackupBytes         int64
	BackupKeyBytes      int
	MaxBackupUpload     int
	MaxBackupPage       int
	MaxFromPeer         int
	AccountDataTypes    int
	AccountDataTotal    int64
	InboxRetention      time.Duration
	TxnRetention        time.Duration
	ChangesRetention    time.Duration
}

func (c Config) withDefaults() Config {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&c.MaxOneTimeKeys, 100)
	def(&c.MaxUploadKeys, 100)
	def(&c.MaxKeyBytes, 1024)
	def(&c.MaxDeviceKeyBytes, 4096)
	def(&c.MaxQueryUsers, 1000)
	def(&c.MaxClaims, 1000)
	def(&c.MaxSignatures, 100)
	def(&c.MaxToDeviceMessages, 1000)
	def(&c.MaxToDeviceBytes, 64<<10)
	def(&c.InboxEntries, 10_000)
	def(&c.MaxSyncEvents, 100)
	def(&c.AccountDataBytes, 64<<10)
	def(&c.AuthDataBytes, 16<<10)
	def(&c.BackupKeys, 100_000)
	def(&c.BackupKeyBytes, 8<<10)
	def(&c.MaxBackupUpload, 1000)
	def(&c.MaxBackupPage, 1000)
	def(&c.MaxFromPeer, 200)
	def(&c.AccountDataTypes, 32)
	if c.AccountDataTotal <= 0 {
		c.AccountDataTotal = 256 << 10
	}
	if c.InboxBytes <= 0 {
		c.InboxBytes = 64 << 20
	}
	if c.BackupBytes <= 0 {
		c.BackupBytes = 128 << 20
	}
	if c.InboxRetention <= 0 {
		c.InboxRetention = 30 * 24 * time.Hour
	}
	if c.TxnRetention <= 0 {
		c.TxnRetention = 24 * time.Hour
	}
	if c.ChangesRetention <= 0 {
		c.ChangesRetention = 30 * 24 * time.Hour
	}
	return c
}

type Principal struct {
	UserID    int64
	SessionID uuid.UUID
}

type Reauthenticator interface {
	Reauthenticate(ctx context.Context, userID int64, sessionID uuid.UUID, password, recoveryVerifier, code string) (time.Duration, error)
	ReauthGranted(ctx context.Context, userID int64, sessionID uuid.UUID) (bool, error)
	StrongReauthGranted(ctx context.Context, userID int64, sessionID uuid.UUID) (bool, error)
}

type Notifier interface {
	E2EESessions(ctx context.Context, recipients map[uuid.UUID]int64)
	E2EEUsers(ctx context.Context, userIDs []int64)
}

type Service struct {
	cfg     Config
	repo    postgres.E2EERepository
	reauth  Reauthenticator
	notify  Notifier
	log     *slog.Logger
	onReady func(ctx context.Context, userID int64)
	stopped atomic.Bool
}

func New(cfg Config, repo postgres.E2EERepository, reauth Reauthenticator, notify Notifier, log *slog.Logger) (*Service, error) {
	if !ValidServerName(cfg.ServerName) {
		return nil, fmt.Errorf("e2ee: invalid server name %q", cfg.ServerName)
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Service{cfg: cfg.withDefaults(), repo: repo, reauth: reauth, notify: notify, log: log}
	s.stopped.Store(cfg.OnboardingStopped)
	return s, nil
}

func (s *Service) OnboardingStopped() bool { return s.stopped.Load() }

func (s *Service) SetOnboardingStopped(stopped bool) { s.stopped.Store(stopped) }

func (s *Service) Config() Config { return s.cfg }

func storeError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, postgres.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, postgres.ErrConflict):
		return ErrConflict
	case errors.Is(err, postgres.ErrLimit):
		return ErrLimit
	case errors.Is(err, postgres.ErrPrecondition):
		return ErrPrecondition
	case errors.Is(err, postgres.ErrForbidden):
		return ErrForbidden
	case errors.Is(err, postgres.ErrInvalid):
		return invalid("a value is out of range")
	}
	return err
}

func (s *Service) reauthenticate(ctx context.Context, p Principal, a *Reauth) error {
	if s.reauth == nil {
		return ErrReauthRequired
	}
	if a != nil && (a.Password != "" || a.RecoveryVerifier != "") {
		_, err := s.reauth.Reauthenticate(ctx, p.UserID, p.SessionID, a.Password, a.RecoveryVerifier, a.Code)
		return err
	}
	granted, err := s.reauth.ReauthGranted(ctx, p.UserID, p.SessionID)
	if err != nil {
		return err
	}
	if !granted {
		return ErrReauthRequired
	}
	return nil
}

func (s *Service) strongReauthenticate(ctx context.Context, p Principal, a *Reauth) error {
	if err := s.reauthenticate(ctx, p, a); err != nil {
		return err
	}
	strong, err := s.reauth.StrongReauthGranted(ctx, p.UserID, p.SessionID)
	if err != nil {
		return err
	}
	if !strong {
		return ErrStrongReauth
	}
	return nil
}

func (s *Service) Reauthenticate(ctx context.Context, p Principal, a Reauth) (ReauthGrant, error) {
	if s.reauth == nil || a.Password == "" && a.RecoveryVerifier == "" {
		return ReauthGrant{}, ErrReauthRequired
	}
	if a.Password != "" && a.RecoveryVerifier != "" {
		return ReauthGrant{}, invalid("send either password or recovery_verifier")
	}
	ttl, err := s.reauth.Reauthenticate(ctx, p.UserID, p.SessionID, a.Password, a.RecoveryVerifier, a.Code)
	if err != nil {
		return ReauthGrant{}, err
	}
	if ttl <= 0 {
		return ReauthGrant{}, errors.New("re-auth grant not stored")
	}
	strong, err := s.reauth.StrongReauthGranted(ctx, p.UserID, p.SessionID)
	if err != nil {
		return ReauthGrant{}, err
	}
	return ReauthGrant{ExpiresIn: int(ttl / time.Second), Strong: strong}, nil
}

func (s *Service) deviceListChanged(ctx context.Context, userIDs ...int64) {
	if s.notify == nil || len(userIDs) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		seen := make(map[int64]bool)
		var all []int64
		add := func(id int64) {
			if !seen[id] {
				seen[id] = true
				all = append(all, id)
			}
		}
		for _, uid := range userIDs {
			add(uid)
			peers, err := s.repo.PeersOfUser(ctx, uid)
			if err != nil {
				s.log.WarnContext(ctx, "e2ee peers for device-list change", "error", err)
				continue
			}
			for _, p := range peers {
				add(p)
			}
		}
		s.notify.E2EEUsers(ctx, all)
	}()
}

var (
	keyNamePattern   = regexp.MustCompile(`^[A-Za-z0-9+/_.=-]{1,64}$`)
	eventTypePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,255}$`)
	txnPattern       = regexp.MustCompile(`^[A-Za-z0-9._~+=-]{1,255}$`)
	roomPattern      = regexp.MustCompile(`^[!#]?[A-Za-z0-9._~:=+/-]{1,255}$`)
)

func stringMap(v any) (map[string]string, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	out := make(map[string]string, len(m))
	for k, val := range m {
		s, ok := val.(string)
		if !ok {
			return nil, false
		}
		out[k] = s
	}
	return out, true
}

type deviceKeys struct {
	obj     map[string]any
	ed25519 string
	curve   string
	stored  json.RawMessage
}

func (s *Service) parseDeviceKeys(p Principal, raw json.RawMessage) (deviceKeys, error) {
	if len(raw) > s.cfg.MaxDeviceKeyBytes {
		return deviceKeys{}, invalid("device_keys is too large")
	}
	obj, err := decodeObject(raw)
	if err != nil {
		return deviceKeys{}, invalid("device_keys must be an object")
	}
	dev := deviceID(p.SessionID)
	if obj["user_id"] != s.mxid(p.UserID) || obj["device_id"] != dev {
		return deviceKeys{}, invalid("device_keys belong to another user or device")
	}
	algs, ok := obj["algorithms"].([]any)
	if !ok || len(algs) == 0 || len(algs) > 8 {
		return deviceKeys{}, invalid("device_keys.algorithms is required")
	}
	for _, a := range algs {
		if s, ok := a.(string); !ok || len(s) == 0 || len(s) > 128 {
			return deviceKeys{}, invalid("device_keys.algorithms is invalid")
		}
	}
	keys, ok := stringMap(obj["keys"])
	if !ok {
		return deviceKeys{}, invalid("device_keys.keys is invalid")
	}
	out := deviceKeys{obj: obj, ed25519: keys["ed25519:"+dev], curve: keys["curve25519:"+dev]}
	if out.ed25519 == "" || out.curve == "" || len(keys) > 8 {
		return deviceKeys{}, invalid("device_keys.keys needs ed25519 and curve25519 keys of this device")
	}
	if err := verify(obj, s.mxid(p.UserID), "ed25519:"+dev, out.ed25519); err != nil {
		return deviceKeys{}, invalid("device_keys signature does not verify")
	}
	out.stored, err = canonical(withoutUnsigned(obj))
	if err != nil {
		return deviceKeys{}, invalid("device_keys cannot be encoded")
	}
	return out, nil
}

func sameDevice(want deviceKeys) func(json.RawMessage) bool {
	return func(stored json.RawMessage) bool {
		obj, err := decodeObject(stored)
		if err != nil {
			return false
		}
		have, ok := stringMap(obj["keys"])
		if !ok {
			return false
		}
		wantKeys, _ := stringMap(want.obj["keys"])
		if len(have) != len(wantKeys) {
			return false
		}
		for k, v := range wantKeys {
			if have[k] != v {
				return false
			}
		}
		return true
	}
}

const keyAlgorithm = "signed_curve25519"

func (s *Service) parseKeys(in map[string]json.RawMessage, field string) ([]postgres.E2EEKey, error) {
	out := make([]postgres.E2EEKey, 0, len(in))
	for id, raw := range in {
		alg, name, ok := strings.Cut(id, ":")
		if !ok || alg != keyAlgorithm || !keyNamePattern.MatchString(name) {
			return nil, invalid("%s has an invalid key id", field)
		}
		if len(raw) > s.cfg.MaxKeyBytes {
			return nil, invalid("%s has a key that is too large", field)
		}
		obj, err := decodeObject(raw)
		if err != nil {
			return nil, invalid("%s must hold key objects", field)
		}
		if _, ok := obj["key"].(string); !ok {
			return nil, invalid("%s has a key without a key", field)
		}
		stored, err := canonical(obj)
		if err != nil {
			return nil, invalid("%s cannot be encoded", field)
		}
		out = append(out, postgres.E2EEKey{KeyID: id, Algorithm: alg, JSON: stored})
	}
	slices.SortFunc(out, func(a, b postgres.E2EEKey) int { return strings.Compare(a.KeyID, b.KeyID) })
	return out, nil
}

func (s *Service) Upload(ctx context.Context, p Principal, req UploadRequest) (UploadResponse, error) {
	if len(req.OneTimeKeys) > s.cfg.MaxUploadKeys {
		return UploadResponse{}, invalid("too many one_time_keys")
	}
	if len(req.FallbackKeys) > 1 {
		return UploadResponse{}, invalid("too many fallback_keys")
	}
	upload := postgres.E2EEKeyUpload{SessionID: p.SessionID, UserID: p.UserID, MaxOneTimeKeys: s.cfg.MaxOneTimeKeys}
	if len(req.DeviceKeys) > 0 && string(req.DeviceKeys) != "null" {
		dk, err := s.parseDeviceKeys(p, req.DeviceKeys)
		if err != nil {
			return UploadResponse{}, err
		}
		upload.DeviceKeys, upload.SameDevice = dk.stored, sameDevice(dk)
	}
	var err error
	if upload.OneTimeKeys, err = s.parseKeys(req.OneTimeKeys, "one_time_keys"); err != nil {
		return UploadResponse{}, err
	}
	if upload.FallbackKeys, err = s.parseKeys(req.FallbackKeys, "fallback_keys"); err != nil {
		return UploadResponse{}, err
	}
	counts, err := s.repo.UploadKeys(ctx, upload)
	if errors.Is(err, postgres.ErrNotFound) {
		return UploadResponse{}, invalid("upload device_keys first")
	}
	if err != nil {
		return UploadResponse{}, storeError(err)
	}
	if counts.DeviceCreated {
		s.deviceListChanged(ctx, p.UserID)
	}
	out := UploadResponse{OneTimeKeyCounts: counts.OneTimeKeys}
	if out.OneTimeKeyCounts == nil {
		out.OneTimeKeyCounts = map[string]int{}
	}
	return out, nil
}

func (s *Service) reachable(ctx context.Context, viewer int64, users []int64) (map[int64]bool, error) {
	others := make([]int64, 0, len(users))
	for _, u := range users {
		if u != viewer {
			others = append(others, u)
		}
	}
	allowed, err := s.repo.Peers(ctx, viewer, others)
	if err != nil {
		return nil, err
	}
	allowed[viewer] = true
	return allowed, nil
}

func addSignature(obj map[string]any, signer, keyID, sig string) {
	sigs, _ := obj["signatures"].(map[string]any)
	if sigs == nil {
		sigs = map[string]any{}
		obj["signatures"] = sigs
	}
	byUser, _ := sigs[signer].(map[string]any)
	if byUser == nil {
		byUser = map[string]any{}
		sigs[signer] = byUser
	}
	byUser[keyID] = sig
}

func (s *Service) withSignatures(raw json.RawMessage, sigs []postgres.E2EESignature) json.RawMessage {
	if len(sigs) == 0 {
		return raw
	}
	obj, err := decodeObject(raw)
	if err != nil {
		return raw
	}
	for _, sig := range sigs {
		addSignature(obj, s.mxid(sig.SignerUserID), sig.SigningKeyID, sig.Signature)
	}
	out, err := canonical(obj)
	if err != nil {
		return raw
	}
	return out
}

type sigKey struct {
	user int64
	key  string
}

func (s *Service) Query(ctx context.Context, p Principal, req QueryRequest) (QueryResponse, error) {
	if len(req.DeviceKeys) > s.cfg.MaxQueryUsers {
		return QueryResponse{}, invalid("too many users")
	}
	out := QueryResponse{
		DeviceKeys: map[string]map[string]json.RawMessage{}, MasterKeys: map[string]json.RawMessage{},
		SelfSigningKeys: map[string]json.RawMessage{}, UserSigningKeys: map[string]json.RawMessage{},
		Failures: map[string]json.RawMessage{},
	}
	wanted := make(map[int64][]string, len(req.DeviceKeys))
	ids := make([]int64, 0, len(req.DeviceKeys))
	for mxid, devices := range req.DeviceKeys {
		uid, ok := s.userID(mxid)
		if !ok {
			continue
		}
		out.DeviceKeys[mxid] = map[string]json.RawMessage{}
		wanted[uid] = devices
		ids = append(ids, uid)
	}
	allowed, err := s.reachable(ctx, p.UserID, ids)
	if err != nil {
		return QueryResponse{}, err
	}
	visible := make([]int64, 0, len(allowed))
	for _, id := range ids {
		if allowed[id] {
			visible = append(visible, id)
		}
	}
	if len(visible) == 0 {
		return out, nil
	}
	devices, err := s.repo.Devices(ctx, visible)
	if err != nil {
		return QueryResponse{}, err
	}
	sigs, err := s.repo.SignaturesVisibleTo(ctx, p.UserID, visible)
	if err != nil {
		return QueryResponse{}, err
	}
	bySig := make(map[sigKey][]postgres.E2EESignature)
	for _, sig := range sigs {
		k := sigKey{sig.TargetUserID, sig.TargetKeyID}
		bySig[k] = append(bySig[k], sig)
	}
	for _, d := range devices {
		dev := deviceID(d.SessionID)
		if list := wanted[d.UserID]; len(list) > 0 && !contains(list, dev) {
			continue
		}
		out.DeviceKeys[s.mxid(d.UserID)][dev] = s.withSignatures(d.Keys, bySig[sigKey{d.UserID, dev}])
	}
	cross, err := s.repo.CrossSigningKeys(ctx, visible)
	if err != nil {
		return QueryResponse{}, err
	}
	for _, k := range cross {
		mx := s.mxid(k.UserID)
		raw := s.withSignatures(k.JSON, bySig[sigKey{k.UserID, k.PublicKey}])
		switch k.Usage {
		case "master":
			out.MasterKeys[mx] = raw
		case "self_signing":
			out.SelfSigningKeys[mx] = raw
		case "user_signing":
			if k.UserID == p.UserID {
				out.UserSigningKeys[mx] = raw
			}
		}
	}
	return out, nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Service) Claim(ctx context.Context, p Principal, req ClaimRequest) (ClaimResponse, error) {
	out := ClaimResponse{OneTimeKeys: map[string]map[string]map[string]json.RawMessage{}, Failures: map[string]json.RawMessage{}}
	total := 0
	ids := make([]int64, 0, len(req.OneTimeKeys))
	for mxid, devices := range req.OneTimeKeys {
		total += len(devices)
		if uid, ok := s.userID(mxid); ok {
			ids = append(ids, uid)
		}
	}
	if total > s.cfg.MaxClaims {
		return ClaimResponse{}, invalid("too many keys")
	}
	allowed, err := s.reachable(ctx, p.UserID, ids)
	if err != nil {
		return ClaimResponse{}, err
	}
	visible := make([]int64, 0, len(ids))
	for _, id := range ids {
		if allowed[id] {
			visible = append(visible, id)
		}
	}
	if len(visible) == 0 {
		return out, nil
	}
	devices, err := s.repo.Devices(ctx, visible)
	if err != nil {
		return ClaimResponse{}, err
	}
	owner := make(map[uuid.UUID]int64, len(devices))
	for _, d := range devices {
		owner[d.SessionID] = d.UserID
	}
	var claims []postgres.E2EEKeyClaim
	for mxid, byDevice := range req.OneTimeKeys {
		uid, ok := s.userID(mxid)
		if !ok || !allowed[uid] {
			continue
		}
		for dev, alg := range byDevice {
			session, ok := parseDeviceID(dev)
			if !ok || owner[session] != uid || alg != keyAlgorithm || session == p.SessionID {
				continue
			}
			claims = append(claims, postgres.E2EEKeyClaim{UserID: uid, SessionID: session, Algorithm: alg})
		}
	}
	if len(claims) == 0 {
		return out, nil
	}
	claimed, err := s.repo.ClaimKeys(ctx, claims)
	if err != nil {
		return ClaimResponse{}, err
	}
	nudge := make(map[uuid.UUID]int64, len(claimed))
	for _, c := range claimed {
		mx, dev := s.mxid(c.UserID), deviceID(c.SessionID)
		if out.OneTimeKeys[mx] == nil {
			out.OneTimeKeys[mx] = map[string]map[string]json.RawMessage{}
		}
		out.OneTimeKeys[mx][dev] = map[string]json.RawMessage{c.KeyID: c.JSON}
		nudge[c.SessionID] = c.UserID
	}
	if s.notify != nil && len(nudge) > 0 {
		s.notify.E2EESessions(context.WithoutCancel(ctx), nudge)
	}
	return out, nil
}

type crossKey struct {
	obj    map[string]any
	public string
	stored json.RawMessage
}

func (s *Service) parseCrossKey(p Principal, raw json.RawMessage, usage string) (crossKey, error) {
	if len(raw) > s.cfg.MaxDeviceKeyBytes {
		return crossKey{}, invalid("%s key is too large", usage)
	}
	obj, err := decodeObject(raw)
	if err != nil {
		return crossKey{}, invalid("%s key must be an object", usage)
	}
	if obj["user_id"] != s.mxid(p.UserID) {
		return crossKey{}, invalid("%s key belongs to another user", usage)
	}
	usages, ok := obj["usage"].([]any)
	if !ok || len(usages) != 1 || usages[0] != usage {
		return crossKey{}, invalid("%s key has the wrong usage", usage)
	}
	keys, ok := stringMap(obj["keys"])
	if !ok || len(keys) != 1 {
		return crossKey{}, invalid("%s key needs exactly one key", usage)
	}
	var out crossKey
	for id, pub := range keys {
		if id != "ed25519:"+pub {
			return crossKey{}, invalid("%s key id does not match its key", usage)
		}
		if b, err := decodeBase64(pub); err != nil || len(b) != 32 {
			return crossKey{}, invalid("%s key is not an ed25519 key", usage)
		}
		out.public = pub
	}
	out.obj = obj
	out.stored, err = canonical(withoutUnsigned(obj))
	if err != nil {
		return crossKey{}, invalid("%s key cannot be encoded", usage)
	}
	return out, nil
}

func (s *Service) UploadSigningKeys(ctx context.Context, p Principal, req SigningKeysRequest) error {
	uploaded := map[string]json.RawMessage{"master": req.MasterKey, "self_signing": req.SelfSigningKey, "user_signing": req.UserSigningKey}
	parsed := map[string]crossKey{}
	for usage, raw := range uploaded {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		k, err := s.parseCrossKey(p, raw, usage)
		if err != nil {
			return err
		}
		parsed[usage] = k
	}
	if len(parsed) == 0 {
		return invalid("no keys")
	}
	existing, err := s.repo.CrossSigningKeys(ctx, []int64{p.UserID})
	if err != nil {
		return err
	}
	current := map[string]string{}
	for _, k := range existing {
		current[k.Usage] = k.PublicKey
	}
	master := current["master"]
	if master == "" && s.OnboardingStopped() {
		return ErrOnboardingClosed
	}
	if k, ok := parsed["master"]; ok {
		master = k.public
		if current["master"] != "" && current["master"] != master {
			if _, ok := parsed["self_signing"]; !ok {
				return invalid("a new master key needs a new self_signing key")
			}
			if _, ok := parsed["user_signing"]; !ok {
				return invalid("a new master key needs a new user_signing key")
			}
		}
	}
	if master == "" {
		return invalid("master_key is required")
	}
	me := s.mxid(p.UserID)
	for _, usage := range []string{"self_signing", "user_signing"} {
		if k, ok := parsed[usage]; ok {
			if err := verify(k.obj, me, "ed25519:"+master, master); err != nil {
				return invalid("%s key is not signed by the master key", usage)
			}
		}
	}
	var changed []postgres.E2EECrossSigningKey
	replacing := false
	for _, usage := range []string{"master", "self_signing", "user_signing"} {
		k, ok := parsed[usage]
		if !ok || current[usage] == k.public {
			continue
		}
		if current[usage] != "" {
			replacing = true
		}
		changed = append(changed, postgres.E2EECrossSigningKey{UserID: p.UserID, Usage: usage, PublicKey: k.public, JSON: k.stored})
	}
	if len(changed) == 0 {
		return nil
	}
	if replacing {
		if err := s.strongReauthenticate(ctx, p, req.Auth); err != nil {
			return err
		}
	}
	var expected *string
	if m := current["master"]; m != "" {
		expected = &m
	}
	if err := storeError(s.repo.ReplaceCrossSigningKeys(ctx, p.UserID, changed, expected)); err != nil {
		return err
	}
	s.deviceListChanged(ctx, p.UserID)
	if current["master"] == "" {
		s.maybeReady(ctx, p.UserID)
	}
	return nil
}

func failure(out SignaturesResponse, mxid, keyID, code, msg string) {
	if out.Failures[mxid] == nil {
		out.Failures[mxid] = map[string]SignatureFailure{}
	}
	out.Failures[mxid][keyID] = SignatureFailure{Errcode: code, Error: msg}
}

func (s *Service) UploadSignatures(ctx context.Context, p Principal, req map[string]map[string]json.RawMessage) (SignaturesResponse, error) {
	out := SignaturesResponse{Failures: map[string]map[string]SignatureFailure{}}
	total := 0
	targets := make([]int64, 0, len(req))
	for mxid, keys := range req {
		total += len(keys)
		if uid, ok := s.userID(mxid); ok {
			targets = append(targets, uid)
		}
	}
	if total > s.cfg.MaxSignatures {
		return SignaturesResponse{}, invalid("too many signatures")
	}
	allowed, err := s.reachable(ctx, p.UserID, targets)
	if err != nil {
		return SignaturesResponse{}, err
	}
	visible := []int64{p.UserID}
	for _, t := range targets {
		if t != p.UserID && allowed[t] {
			visible = append(visible, t)
		}
	}
	cross, err := s.repo.CrossSigningKeys(ctx, visible)
	if err != nil {
		return SignaturesResponse{}, err
	}
	crossOf := map[int64]map[string]postgres.E2EECrossSigningKey{}
	for _, k := range cross {
		if crossOf[k.UserID] == nil {
			crossOf[k.UserID] = map[string]postgres.E2EECrossSigningKey{}
		}
		crossOf[k.UserID][k.Usage] = k
	}
	mine, err := s.repo.Devices(ctx, []int64{p.UserID})
	if err != nil {
		return SignaturesResponse{}, err
	}
	myDevices := map[string]postgres.E2EEDevice{}
	for _, d := range mine {
		myDevices[deviceID(d.SessionID)] = d
	}
	me := s.mxid(p.UserID)
	var sigs []postgres.E2EESignature
	for mxid, keys := range req {
		uid, ok := s.userID(mxid)
		for keyID, raw := range keys {
			if !ok || !allowed[uid] {
				failure(out, mxid, keyID, "M_NOT_FOUND", "unknown key")
				continue
			}
			obj, err := decodeObject(raw)
			if err != nil || len(raw) > s.cfg.MaxDeviceKeyBytes {
				failure(out, mxid, keyID, "M_INVALID_PARAM", "not a key object")
				continue
			}
			sig, failCode := s.signatureFor(uid, keyID, obj, me, p.UserID, myDevices, crossOf)
			if failCode != "" {
				failure(out, mxid, keyID, failCode, "signature not accepted")
				continue
			}
			sigs = append(sigs, sig)
		}
	}
	if len(sigs) > 0 {
		if err := s.repo.AddSignatures(ctx, p.UserID, sigs); err != nil {
			return SignaturesResponse{}, err
		}
		own := false
		for _, sig := range sigs {
			own = own || sig.TargetUserID == p.UserID
		}
		switch {
		case own:
			s.deviceListChanged(ctx, p.UserID)
		case s.notify != nil:
			s.notify.E2EEUsers(context.WithoutCancel(ctx), []int64{p.UserID})
		}
	}
	return out, nil
}

func (s *Service) signatureFor(target int64, keyID string, obj map[string]any, me string, self int64,
	myDevices map[string]postgres.E2EEDevice, crossOf map[int64]map[string]postgres.E2EECrossSigningKey,
) (postgres.E2EESignature, string) {
	sig := postgres.E2EESignature{TargetUserID: target, TargetKeyID: keyID, SignerUserID: self}
	if target == self {
		if d, ok := myDevices[keyID]; ok {
			ssk, ok := crossOf[self]["self_signing"]
			if !ok {
				return sig, "M_NOT_FOUND"
			}
			stored, err := decodeObject(d.Keys)
			if err != nil || !sameSignedContent(stored, obj) {
				return sig, "M_INVALID_SIGNATURE"
			}
			sig.SigningKeyID = "ed25519:" + ssk.PublicKey
			value, ok := signatureOf(obj, me, sig.SigningKeyID)
			if !ok || verifyWith(obj, value, ssk.PublicKey) != nil {
				return sig, "M_INVALID_SIGNATURE"
			}
			sig.Signature = value
			return sig, ""
		}
		master, ok := crossOf[self]["master"]
		if !ok || master.PublicKey != keyID {
			return sig, "M_NOT_FOUND"
		}
		stored, err := decodeObject(master.JSON)
		if err != nil || !sameSignedContent(stored, obj) {
			return sig, "M_INVALID_SIGNATURE"
		}
		for dev, d := range myDevices {
			value, ok := signatureOf(obj, me, "ed25519:"+dev)
			if !ok {
				continue
			}
			devObj, err := decodeObject(d.Keys)
			if err != nil {
				continue
			}
			keys, _ := stringMap(devObj["keys"])
			if verifyWith(obj, value, keys["ed25519:"+dev]) == nil {
				sig.SigningKeyID, sig.Signature = "ed25519:"+dev, value
				return sig, ""
			}
		}
		return sig, "M_INVALID_SIGNATURE"
	}
	master, ok := crossOf[target]["master"]
	if !ok || master.PublicKey != keyID {
		return sig, "M_NOT_FOUND"
	}
	usk, ok := crossOf[self]["user_signing"]
	if !ok {
		return sig, "M_NOT_FOUND"
	}
	stored, err := decodeObject(master.JSON)
	if err != nil || !sameSignedContent(stored, obj) {
		return sig, "M_INVALID_SIGNATURE"
	}
	sig.SigningKeyID = "ed25519:" + usk.PublicKey
	value, ok := signatureOf(obj, me, sig.SigningKeyID)
	if !ok || verifyWith(obj, value, usk.PublicKey) != nil {
		return sig, "M_INVALID_SIGNATURE"
	}
	sig.Signature = value
	return sig, ""
}

func allowedEventType(t string) bool {
	if !eventTypePattern.MatchString(t) {
		return false
	}
	return strings.HasPrefix(t, "m.") || strings.HasPrefix(t, "org.matrix.") || strings.HasPrefix(t, "io.messenger.")
}

func (s *Service) SendToDevice(ctx context.Context, p Principal, eventType, txnID string, req ToDeviceRequest) error {
	if !allowedEventType(eventType) {
		return invalid("event type is not allowed")
	}
	if !txnPattern.MatchString(txnID) {
		return invalid("transaction id is invalid")
	}
	total := 0
	ids := make([]int64, 0, len(req.Messages))
	for mxid, byDevice := range req.Messages {
		total += len(byDevice)
		if uid, ok := s.userID(mxid); ok {
			ids = append(ids, uid)
		}
	}
	if total > s.cfg.MaxToDeviceMessages {
		return invalid("too many messages")
	}
	allowed, err := s.reachable(ctx, p.UserID, ids)
	if err != nil {
		return err
	}
	visible := make([]int64, 0, len(ids))
	for _, id := range ids {
		if allowed[id] {
			visible = append(visible, id)
		}
	}
	devices, err := s.repo.Devices(ctx, visible)
	if err != nil {
		return err
	}
	owner := make(map[uuid.UUID]int64, len(devices))
	byUser := make(map[int64][]uuid.UUID)
	for _, d := range devices {
		owner[d.SessionID] = d.UserID
		byUser[d.UserID] = append(byUser[d.UserID], d.SessionID)
	}
	batch := postgres.E2EEToDeviceBatch{
		SenderUserID: p.UserID, SenderSessionID: p.SessionID, TxnID: txnID, EventType: eventType,
		MaxEntries: s.cfg.InboxEntries, MaxBytes: s.cfg.InboxBytes, MaxFromPeer: s.cfg.MaxFromPeer,
	}
	for mxid, byDevice := range req.Messages {
		uid, ok := s.userID(mxid)
		if !ok || !allowed[uid] {
			continue
		}
		for dev, content := range byDevice {
			if len(content) > s.cfg.MaxToDeviceBytes {
				return invalid("a message is too large")
			}
			stored, err := storedObject(content)
			if err != nil {
				return invalid("message content must be an object")
			}
			if dev == "*" {
				for _, session := range byUser[uid] {
					if session != p.SessionID {
						batch.Messages = append(batch.Messages, postgres.E2EEToDeviceMessage{SessionID: session, Content: stored})
					}
				}
				continue
			}
			session, ok := parseDeviceID(dev)
			if !ok || owner[session] != uid || session == p.SessionID {
				continue
			}
			batch.Messages = append(batch.Messages, postgres.E2EEToDeviceMessage{SessionID: session, Content: stored})
		}
	}
	delivered, duplicate, err := s.repo.SendToDevice(ctx, batch)
	if err != nil || duplicate {
		return err
	}
	if dropped := len(batch.Messages) - len(delivered); dropped > 0 {
		s.log.WarnContext(ctx, "e2ee to-device inbox full", "dropped", dropped)
	}
	if s.notify != nil && len(delivered) > 0 {
		nudge := make(map[uuid.UUID]int64, len(delivered))
		for _, session := range delivered {
			nudge[session] = owner[session]
		}
		s.notify.E2EESessions(context.WithoutCancel(ctx), nudge)
	}
	return nil
}

func parseSince(since string) (td, dl int64, ok bool) {
	parts := strings.Split(since, ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return 0, 0, false
	}
	td, err1 := strconv.ParseInt(parts[1], 10, 64)
	dl, err2 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil || td < 0 || dl < 0 {
		return 0, 0, false
	}
	return td, dl, true
}

func (s *Service) Sync(ctx context.Context, p Principal, since string) (SyncResponse, error) {
	req := postgres.E2EESyncRequest{SessionID: p.SessionID, UserID: p.UserID, MaxEvents: s.cfg.MaxSyncEvents}
	if since != "" {
		td, dl, ok := parseSince(since)
		if !ok {
			return SyncResponse{}, invalid("since is invalid")
		}
		req.HasSince, req.ToDeviceSince, req.DeviceListFrom = true, td, dl
	}
	res, err := s.repo.Sync(ctx, req)
	if err != nil {
		return SyncResponse{}, err
	}
	out := SyncResponse{
		NextBatch:                    fmt.Sprintf("v1.%d.%d", res.ToDevicePosition, res.DeviceListPosition),
		ToDevice:                     ToDeviceEvents{Events: make([]ToDeviceEvent, 0, len(res.Events)), More: res.More},
		DeviceLists:                  DeviceLists{Changed: make([]string, 0, len(res.ChangedUsers)), Left: []string{}},
		DeviceOneTimeKeysCount:       res.Counts.OneTimeKeys,
		DeviceUnusedFallbackKeyTypes: res.Counts.UnusedFallback,
		UserID:                       s.mxid(p.UserID),
		DeviceID:                     deviceID(p.SessionID),
	}
	if out.DeviceOneTimeKeysCount == nil {
		out.DeviceOneTimeKeysCount = map[string]int{}
	}
	if out.DeviceUnusedFallbackKeyTypes == nil {
		out.DeviceUnusedFallbackKeyTypes = []string{}
	}
	for _, e := range res.Events {
		out.ToDevice.Events = append(out.ToDevice.Events, ToDeviceEvent{Sender: s.mxid(e.SenderUserID), Type: e.Type, Content: e.Content})
	}
	for _, u := range res.ChangedUsers {
		out.DeviceLists.Changed = append(out.DeviceLists.Changed, s.mxid(u))
	}
	return out, nil
}

var secretStorageKeyPattern = regexp.MustCompile(`^m\.secret_storage\.key\.[A-Za-z0-9._-]{1,128}$`)

func AllowedAccountDataType(t string) bool {
	switch t {
	case "m.secret_storage.default_key", "m.cross_signing.master", "m.cross_signing.self_signing",
		"m.cross_signing.user_signing", "m.megolm_backup.v1":
		return true
	}
	return secretStorageKeyPattern.MatchString(t)
}

func (s *Service) AccountData(ctx context.Context, p Principal, dataType string) (json.RawMessage, int64, error) {
	if !AllowedAccountDataType(dataType) {
		return nil, 0, ErrNotFound
	}
	entry, err := s.repo.AccountData(ctx, p.UserID, dataType)
	return entry.Content, entry.Version, storeError(err)
}

func (s *Service) SetAccountData(ctx context.Context, p Principal, dataType string, req AccountDataRequest) (int64, error) {
	if !AllowedAccountDataType(dataType) {
		return 0, invalid("account data type is not allowed")
	}
	if len(req.Content) > s.cfg.AccountDataBytes {
		return 0, invalid("content is too large")
	}
	obj, err := decodeObject(req.Content)
	if err != nil {
		return 0, invalid("content must be an object")
	}
	stored, err := canonical(obj)
	if err != nil {
		return 0, invalid("content cannot be encoded")
	}
	cond := postgres.E2EEAccountDataCondition{IfMatch: req.IfMatch, IfNoneMatch: req.IfNoneMatch}
	existing, err := s.repo.AccountData(ctx, p.UserID, dataType)
	exists := err == nil
	if err != nil && !errors.Is(err, postgres.ErrNotFound) {
		return 0, err
	}
	same := exists && sameJSON(existing.Content, stored)
	if exists && !same {
		if err := s.reauthenticate(ctx, p, req.Auth); err != nil {
			return 0, err
		}
	}
	if !cond.Holds(exists, existing.Version) {
		return 0, ErrPrecondition
	}
	if same {
		return existing.Version, nil
	}
	version, err := s.repo.SetAccountData(ctx, p.UserID, dataType, stored, postgres.E2EEAccountDataLimits{
		MaxTypes: s.cfg.AccountDataTypes, MaxBytes: s.cfg.AccountDataTotal,
	}, cond)
	return version, storeError(err)
}

func parseVersion(v string) (int64, bool) {
	n, err := strconv.ParseInt(v, 10, 64)
	return n, err == nil && n > 0 && strconv.FormatInt(n, 10) == v
}

func backupInfo(b postgres.E2EEBackupVersion) BackupVersionInfo {
	return BackupVersionInfo{
		Algorithm: b.Algorithm, AuthData: b.AuthData, Count: b.Keys,
		Etag: strconv.FormatInt(b.Etag, 10), Version: strconv.FormatInt(b.Version, 10),
	}
}

func (s *Service) parseAuthData(req BackupVersionRequest) (json.RawMessage, map[string]any, error) {
	if !eventTypePattern.MatchString(req.Algorithm) {
		return nil, nil, invalid("algorithm is invalid")
	}
	if len(req.AuthData) > s.cfg.AuthDataBytes {
		return nil, nil, invalid("auth_data is too large")
	}
	obj, err := decodeObject(req.AuthData)
	if err != nil {
		return nil, nil, invalid("auth_data must be an object")
	}
	if pub, ok := obj["public_key"].(string); !ok || pub == "" || len(pub) > 128 {
		return nil, nil, invalid("auth_data.public_key must be a key")
	}
	stored, err := canonical(obj)
	if err != nil {
		return nil, nil, invalid("auth_data cannot be encoded")
	}
	return stored, obj, nil
}

func (s *Service) CreateBackup(ctx context.Context, p Principal, req BackupVersionRequest) (BackupVersionCreated, error) {
	auth, _, err := s.parseAuthData(req)
	if err != nil {
		return BackupVersionCreated{}, err
	}
	var expected *int64
	current, err := s.repo.CurrentBackup(ctx, p.UserID)
	switch {
	case errors.Is(err, postgres.ErrNotFound):
	case err != nil:
		return BackupVersionCreated{}, err
	default:
		if err := s.strongReauthenticate(ctx, p, req.Auth); err != nil {
			return BackupVersionCreated{}, err
		}
		expected = &current.Version
	}
	created, err := s.repo.CreateBackup(ctx, p.UserID, req.Algorithm, auth, expected)
	if err != nil {
		return BackupVersionCreated{}, storeError(err)
	}
	if expected == nil {
		s.maybeReady(ctx, p.UserID)
	}
	return BackupVersionCreated{Version: strconv.FormatInt(created.Version, 10)}, nil
}

func (s *Service) CurrentBackup(ctx context.Context, p Principal) (BackupVersionInfo, error) {
	b, err := s.repo.CurrentBackup(ctx, p.UserID)
	if err != nil {
		return BackupVersionInfo{}, storeError(err)
	}
	return backupInfo(b), nil
}

func (s *Service) Backup(ctx context.Context, p Principal, version string) (BackupVersionInfo, error) {
	v, ok := parseVersion(version)
	if !ok {
		return BackupVersionInfo{}, ErrNotFound
	}
	b, err := s.repo.Backup(ctx, p.UserID, v)
	if err != nil {
		return BackupVersionInfo{}, storeError(err)
	}
	return backupInfo(b), nil
}

func (s *Service) UpdateBackup(ctx context.Context, p Principal, version string, req BackupVersionRequest) error {
	v, ok := parseVersion(version)
	if !ok || (req.Version != "" && req.Version != version) {
		return ErrNotFound
	}
	auth, obj, err := s.parseAuthData(req)
	if err != nil {
		return err
	}
	current, err := s.repo.Backup(ctx, p.UserID, v)
	if err != nil {
		return storeError(err)
	}
	if current.Algorithm != req.Algorithm {
		return invalid("algorithm cannot change")
	}
	old, err := decodeObject(current.AuthData)
	if err != nil {
		return err
	}
	oldKey, _ := old["public_key"].(string)
	newKey, _ := obj["public_key"].(string)
	if oldKey != newKey {
		return invalid("auth_data.public_key cannot change")
	}
	if sameJSON(current.AuthData, auth) {
		return nil
	}
	if err := s.reauthenticate(ctx, p, req.Auth); err != nil {
		return err
	}
	return storeError(s.repo.UpdateBackup(ctx, p.UserID, v, req.Algorithm, auth))
}

func (s *Service) DeleteBackup(ctx context.Context, p Principal, version string, req BackupDeleteRequest) error {
	v, ok := parseVersion(version)
	if !ok {
		return ErrNotFound
	}
	if _, err := s.repo.Backup(ctx, p.UserID, v); err != nil {
		return storeError(err)
	}
	if err := s.strongReauthenticate(ctx, p, req.Auth); err != nil {
		return err
	}
	return storeError(s.repo.DeleteBackup(ctx, p.UserID, v))
}

func (s *Service) PutBackupKeys(ctx context.Context, p Principal, version string, req BackupKeys) (BackupKeysResult, error) {
	v, ok := parseVersion(version)
	if !ok {
		return BackupKeysResult{}, ErrNotFound
	}
	var keys []postgres.E2EEBackupKey
	for room, sessions := range req.Rooms {
		if !roomPattern.MatchString(room) {
			return BackupKeysResult{}, invalid("room id is invalid")
		}
		for session, data := range sessions.Sessions {
			if len(session) == 0 || len(session) > 255 || !keyNamePattern.MatchString(strings.ReplaceAll(session, "/", "_")) {
				return BackupKeysResult{}, invalid("session id is invalid")
			}
			if data.FirstMessageIndex < 0 || data.ForwardedCount < 0 || len(data.SessionData) > s.cfg.BackupKeyBytes {
				return BackupKeysResult{}, invalid("session data is invalid")
			}
			obj, err := decodeObject(data.SessionData)
			if err != nil {
				return BackupKeysResult{}, invalid("session_data must be an object")
			}
			stored, err := canonical(obj)
			if err != nil {
				return BackupKeysResult{}, invalid("session_data cannot be encoded")
			}
			keys = append(keys, postgres.E2EEBackupKey{
				RoomID: room, MegolmSessionID: session, FirstMessageIndex: data.FirstMessageIndex,
				ForwardedCount: data.ForwardedCount, IsVerified: data.IsVerified, SessionData: stored,
			})
			if len(keys) > s.cfg.MaxBackupUpload {
				return BackupKeysResult{}, invalid("too many keys")
			}
		}
	}
	b, err := s.repo.PutBackupKeys(ctx, p.UserID, v, keys, s.cfg.BackupKeys, s.cfg.BackupBytes)
	if err != nil {
		return BackupKeysResult{}, storeError(err)
	}
	return BackupKeysResult{Count: b.Keys, Etag: strconv.FormatInt(b.Etag, 10)}, nil
}

func backupCursor(room, session string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(room + "\x00" + session))
}

func parseBackupCursor(c string) (room, session string, ok bool) {
	if c == "" {
		return "", "", true
	}
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return "", "", false
	}
	room, session, ok = strings.Cut(string(raw), "\x00")
	return room, session, ok
}

func (s *Service) BackupKeys(ctx context.Context, p Principal, version, from string, limit int) (BackupKeys, error) {
	v, ok := parseVersion(version)
	if !ok {
		return BackupKeys{}, ErrNotFound
	}
	afterRoom, afterSession, ok := parseBackupCursor(from)
	if !ok {
		return BackupKeys{}, invalid("from is invalid")
	}
	if limit <= 0 || limit > s.cfg.MaxBackupPage {
		limit = s.cfg.MaxBackupPage
	}
	page, err := s.repo.BackupKeys(ctx, p.UserID, v, afterRoom, afterSession, limit)
	if err != nil {
		return BackupKeys{}, storeError(err)
	}
	out := BackupKeys{Rooms: map[string]RoomKeyBackup{}}
	if page.More && len(page.Keys) > 0 {
		last := page.Keys[len(page.Keys)-1]
		out.NextBatch = backupCursor(last.RoomID, last.MegolmSessionID)
	}
	for _, k := range page.Keys {
		room, ok := out.Rooms[k.RoomID]
		if !ok {
			room = RoomKeyBackup{Sessions: map[string]KeyBackupData{}}
			out.Rooms[k.RoomID] = room
		}
		room.Sessions[k.MegolmSessionID] = KeyBackupData{
			FirstMessageIndex: k.FirstMessageIndex, ForwardedCount: k.ForwardedCount, IsVerified: k.IsVerified, SessionData: k.SessionData,
		}
	}
	return out, nil
}

func (s *Service) SessionsEnded(ctx context.Context, sessions []uuid.UUID) {
	devices, err := s.repo.DeleteDevices(ctx, sessions)
	if err != nil {
		s.log.WarnContext(ctx, "delete e2ee devices of ended sessions", "error", err, "sessions", len(sessions))
		return
	}
	users := make([]int64, 0, len(devices))
	for _, d := range devices {
		users = append(users, d.UserID)
	}
	s.deviceListChanged(ctx, users...)
}

func (s *Service) Purge(ctx context.Context, now time.Time) (postgres.E2EEPurged, error) {
	purged, err := s.repo.Purge(ctx, now.Add(-s.cfg.InboxRetention), now.Add(-s.cfg.TxnRetention), now.Add(-s.cfg.ChangesRetention))
	if err != nil {
		return purged, err
	}
	users := make([]int64, 0, len(purged.Devices))
	for _, d := range purged.Devices {
		users = append(users, d.UserID)
	}
	s.deviceListChanged(ctx, users...)
	return purged, nil
}

func RetentionCutoffs(now time.Time) (inbox, txns, changes time.Time) {
	c := Config{}.withDefaults()
	return now.Add(-c.InboxRetention), now.Add(-c.TxnRetention), now.Add(-c.ChangesRetention)
}

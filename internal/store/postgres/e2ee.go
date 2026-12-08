package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/myronsi/messenger-back/internal/store/postgres/sqlcdb"
)

type E2EEDevice struct {
	SessionID uuid.UUID
	UserID    int64
	Keys      json.RawMessage
}

type E2EEKey struct {
	KeyID     string
	Algorithm string
	JSON      json.RawMessage
}

type E2EEKeyUpload struct {
	SessionID      uuid.UUID
	UserID         int64
	DeviceKeys     json.RawMessage
	SameDevice     func(stored json.RawMessage) bool
	OneTimeKeys    []E2EEKey
	FallbackKeys   []E2EEKey
	MaxOneTimeKeys int
}

type E2EEKeyCounts struct {
	OneTimeKeys    map[string]int
	UnusedFallback []string
}

type E2EEUploadResult struct {
	E2EEKeyCounts
	DeviceCreated bool
}

type E2EEKeyClaim struct {
	UserID    int64
	SessionID uuid.UUID
	Algorithm string
}

type E2EEClaimedKey struct {
	E2EEKeyClaim
	KeyID string
	JSON  json.RawMessage
}

type E2EECrossSigningKey struct {
	UserID    int64
	Usage     string
	PublicKey string
	JSON      json.RawMessage
}

type E2EESignature struct {
	TargetUserID int64
	TargetKeyID  string
	SignerUserID int64
	SigningKeyID string
	Signature    string
}

type E2EEToDeviceMessage struct {
	SessionID uuid.UUID
	Content   json.RawMessage
}

type E2EEToDeviceBatch struct {
	SenderUserID    int64
	SenderSessionID uuid.UUID
	TxnID           string
	EventType       string
	Messages        []E2EEToDeviceMessage
	MaxEntries      int
	MaxBytes        int64
	MaxFromPeer     int
}

type E2EEToDeviceEvent struct {
	Position     int64
	SenderUserID int64
	Type         string
	Content      json.RawMessage
}

type E2EESyncRequest struct {
	SessionID      uuid.UUID
	UserID         int64
	HasSince       bool
	ToDeviceSince  int64
	DeviceListFrom int64
	MaxEvents      int
}

type E2EESyncResult struct {
	Events             []E2EEToDeviceEvent
	More               bool
	ToDevicePosition   int64
	DeviceListPosition int64
	ChangedUsers       []int64
	Counts             E2EEKeyCounts
}

type E2EEBackupVersion struct {
	Version   int64
	UserID    int64
	Algorithm string
	AuthData  json.RawMessage
	Etag      int64
	Keys      int
}

type E2EEBackupKey struct {
	RoomID            string
	MegolmSessionID   string
	FirstMessageIndex int32
	ForwardedCount    int32
	IsVerified        bool
	SessionData       json.RawMessage
}

type E2EEBackupPage struct {
	Keys []E2EEBackupKey
	More bool
}

type E2EEAccountData struct {
	Content json.RawMessage
	Version int64
}

type E2EEAccountDataCondition struct {
	IfMatch     *int64
	IfNoneMatch bool
}

func (c E2EEAccountDataCondition) Holds(exists bool, version int64) bool {
	switch {
	case c.IfNoneMatch:
		return !exists
	case c.IfMatch != nil:
		return exists && version == *c.IfMatch
	}
	return true
}

type E2EEAccountDataLimits struct {
	MaxTypes int
	MaxBytes int64
}

type E2EEPurged struct {
	Devices       []E2EEDevice
	ToDevice      int64
	Transactions  int64
	DeviceChanges int64
}

type E2EERepository interface {
	UploadKeys(ctx context.Context, u E2EEKeyUpload) (E2EEUploadResult, error)
	Devices(ctx context.Context, userIDs []int64) ([]E2EEDevice, error)
	DeviceSessions(ctx context.Context, userID int64) ([]uuid.UUID, error)
	AnyDeviceUserID(ctx context.Context) (string, bool, error)
	CrossSigningKeys(ctx context.Context, userIDs []int64) ([]E2EECrossSigningKey, error)
	SignaturesVisibleTo(ctx context.Context, viewerID int64, userIDs []int64) ([]E2EESignature, error)
	ClaimKeys(ctx context.Context, claims []E2EEKeyClaim) ([]E2EEClaimedKey, error)
	ReplaceCrossSigningKeys(ctx context.Context, userID int64, keys []E2EECrossSigningKey, expectedMaster *string) error
	AddSignatures(ctx context.Context, signerID int64, sigs []E2EESignature) error
	Peers(ctx context.Context, viewerID int64, userIDs []int64) (map[int64]bool, error)
	PeersOfUser(ctx context.Context, userID int64) ([]int64, error)
	SendToDevice(ctx context.Context, b E2EEToDeviceBatch) (delivered []uuid.UUID, duplicate bool, err error)
	Sync(ctx context.Context, r E2EESyncRequest) (E2EESyncResult, error)
	DeleteDevices(ctx context.Context, sessionIDs []uuid.UUID) ([]E2EEDevice, error)
	Purge(ctx context.Context, inboxBefore, txnBefore, changesBefore time.Time) (E2EEPurged, error)
	AccountData(ctx context.Context, userID int64, dataType string) (E2EEAccountData, error)
	SetAccountData(ctx context.Context, userID int64, dataType string, content json.RawMessage, limits E2EEAccountDataLimits, cond E2EEAccountDataCondition) (int64, error)
	CurrentBackup(ctx context.Context, userID int64) (E2EEBackupVersion, error)
	ReadyUsers(ctx context.Context, userIDs []int64) ([]int64, error)
	Backup(ctx context.Context, userID, version int64) (E2EEBackupVersion, error)
	CreateBackup(ctx context.Context, userID int64, algorithm string, authData json.RawMessage, expectedCurrent *int64) (E2EEBackupVersion, error)
	UpdateBackup(ctx context.Context, userID, version int64, algorithm string, authData json.RawMessage) error
	DeleteBackup(ctx context.Context, userID, version int64) error
	PutBackupKeys(ctx context.Context, userID, version int64, keys []E2EEBackupKey, maxKeys int, maxBytes int64) (E2EEBackupVersion, error)
	BackupKeys(ctx context.Context, userID, version int64, afterRoom, afterSession string, limit int) (E2EEBackupPage, error)
}

func (s *Store) E2EE() E2EERepository { return e2eeRepo{s} }

type e2eeRepo struct{ s *Store }

func recordDeviceListChanges(ctx context.Context, q *sqlcdb.Queries, users []int64, onlyFor *int64) error {
	unique := slices.Clone(users)
	slices.Sort(unique)
	unique = slices.Compact(unique)
	if len(unique) == 0 {
		return nil
	}
	last, err := q.NextE2EEDeviceListPositions(ctx, int64(len(unique)))
	if err != nil {
		return err
	}
	return q.InsertE2EEDeviceListChanges(ctx, sqlcdb.InsertE2EEDeviceListChangesParams{
		First: last - int64(len(unique)) + 1, OnlyFor: onlyFor, UserIds: unique,
	})
}

func (r e2eeRepo) UploadKeys(ctx context.Context, u E2EEKeyUpload) (E2EEUploadResult, error) {
	var out E2EEUploadResult
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		out = E2EEUploadResult{}
		stored, err := q.GetE2EEDeviceForUpdate(ctx, u.SessionID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if len(u.DeviceKeys) == 0 {
				return ErrNotFound
			}
			if err = q.InsertE2EEDevice(ctx, sqlcdb.InsertE2EEDeviceParams{SessionID: u.SessionID, UserID: u.UserID, DeviceKeys: u.DeviceKeys}); err != nil {
				return err
			}
			out.DeviceCreated = true
		case err != nil:
			return err
		case stored.UserID != u.UserID:
			return ErrForbidden
		case len(u.DeviceKeys) > 0 && (u.SameDevice == nil || !u.SameDevice(stored.DeviceKeys)):
			return ErrConflict
		}
		if len(u.OneTimeKeys) > 0 {
			have, err := q.CountAllE2EEOneTimeKeys(ctx, u.SessionID)
			if err != nil {
				return err
			}
			room := min(max(u.MaxOneTimeKeys-int(have), 0), len(u.OneTimeKeys))
			p := sqlcdb.InsertE2EEOneTimeKeysParams{SessionID: u.SessionID}
			for _, k := range u.OneTimeKeys[:room] {
				p.KeyIds = append(p.KeyIds, k.KeyID)
				p.Algorithms = append(p.Algorithms, k.Algorithm)
				p.KeyJsons = append(p.KeyJsons, k.JSON)
			}
			if _, err = q.InsertE2EEOneTimeKeys(ctx, p); err != nil {
				return err
			}
		}
		for _, k := range u.FallbackKeys {
			if err := q.UpsertE2EEFallbackKey(ctx, sqlcdb.UpsertE2EEFallbackKeyParams{
				SessionID: u.SessionID, Algorithm: k.Algorithm, KeyID: k.KeyID, KeyJson: k.JSON,
			}); err != nil {
				return err
			}
		}
		if out.DeviceCreated {
			if err := recordDeviceListChanges(ctx, q, []int64{u.UserID}, nil); err != nil {
				return err
			}
		}
		out.E2EEKeyCounts, err = keyCounts(ctx, q, u.SessionID)
		return err
	})
	return out, err
}

func keyCounts(ctx context.Context, q *sqlcdb.Queries, session uuid.UUID) (E2EEKeyCounts, error) {
	rows, err := q.CountE2EEOneTimeKeys(ctx, session)
	if err != nil {
		return E2EEKeyCounts{}, err
	}
	out := E2EEKeyCounts{OneTimeKeys: make(map[string]int, len(rows))}
	for _, row := range rows {
		out.OneTimeKeys[row.Algorithm] = int(row.Count)
	}
	out.UnusedFallback, err = q.ListUnusedE2EEFallbackAlgorithms(ctx, session)
	return out, err
}

func (r e2eeRepo) Devices(ctx context.Context, userIDs []int64) ([]E2EEDevice, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListE2EEDevicesOfUsers(ctx, userIDs)
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]E2EEDevice, 0, len(rows))
	for _, row := range rows {
		out = append(out, E2EEDevice{SessionID: row.SessionID, UserID: row.UserID, Keys: row.DeviceKeys})
	}
	return out, nil
}

func (r e2eeRepo) DeviceSessions(ctx context.Context, userID int64) ([]uuid.UUID, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	ids, err := r.s.q.ListE2EEDeviceSessionsOfUser(ctx, userID)
	return ids, mapError(err)
}

func (r e2eeRepo) AnyDeviceUserID(ctx context.Context) (string, bool, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	id, err := r.s.q.AnyE2EEDeviceUserID(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, mapError(err)
	}
	return id, true, nil
}

func (r e2eeRepo) CrossSigningKeys(ctx context.Context, userIDs []int64) ([]E2EECrossSigningKey, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListE2EECrossSigningKeys(ctx, userIDs)
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]E2EECrossSigningKey, 0, len(rows))
	for _, row := range rows {
		out = append(out, E2EECrossSigningKey{UserID: row.UserID, Usage: row.Usage, PublicKey: row.PublicKey, JSON: row.KeyJson})
	}
	return out, nil
}

func (r e2eeRepo) SignaturesVisibleTo(ctx context.Context, viewerID int64, userIDs []int64) ([]E2EESignature, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListE2EESignaturesVisibleTo(ctx, sqlcdb.ListE2EESignaturesVisibleToParams{UserIds: userIDs, ViewerID: viewerID})
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]E2EESignature, 0, len(rows))
	for _, row := range rows {
		out = append(out, E2EESignature{
			TargetUserID: row.TargetUserID, TargetKeyID: row.TargetKeyID, SignerUserID: row.SignerUserID,
			SigningKeyID: row.SigningKeyID, Signature: row.Signature,
		})
	}
	return out, nil
}

func (r e2eeRepo) ClaimKeys(ctx context.Context, claims []E2EEKeyClaim) ([]E2EEClaimedKey, error) {
	type slot struct {
		session   uuid.UUID
		algorithm string
	}
	wanted := make(map[slot]E2EEKeyClaim, len(claims))
	order := make([]slot, 0, len(claims))
	for _, c := range claims {
		k := slot{c.SessionID, c.Algorithm}
		if _, ok := wanted[k]; ok {
			continue
		}
		wanted[k] = c
		order = append(order, k)
	}
	params := func(keys []slot) ([]uuid.UUID, []string) {
		sessions, algorithms := make([]uuid.UUID, len(keys)), make([]string, len(keys))
		for i, k := range keys {
			sessions[i], algorithms[i] = k.session, k.algorithm
		}
		return sessions, algorithms
	}
	var out []E2EEClaimedKey
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		out = make([]E2EEClaimedKey, 0, len(order))
		got := make(map[slot]E2EEClaimedKey, len(order))
		sessions, algorithms := params(order)
		rows, err := q.ClaimE2EEOneTimeKeys(ctx, sqlcdb.ClaimE2EEOneTimeKeysParams{SessionIds: sessions, Algorithms: algorithms})
		if err != nil {
			return err
		}
		for _, row := range rows {
			k := slot{row.SessionID, row.Algorithm}
			got[k] = E2EEClaimedKey{E2EEKeyClaim: wanted[k], KeyID: row.KeyID, JSON: row.KeyJson}
		}
		var rest []slot
		for _, k := range order {
			if _, ok := got[k]; !ok {
				rest = append(rest, k)
			}
		}
		if len(rest) > 0 {
			sessions, algorithms = params(rest)
			fallback, err := q.ClaimE2EEFallbackKeys(ctx, sqlcdb.ClaimE2EEFallbackKeysParams{SessionIds: sessions, Algorithms: algorithms})
			if err != nil {
				return err
			}
			for _, row := range fallback {
				k := slot{row.SessionID, row.Algorithm}
				got[k] = E2EEClaimedKey{E2EEKeyClaim: wanted[k], KeyID: row.KeyID, JSON: row.KeyJson}
			}
		}
		for _, k := range order {
			if c, ok := got[k]; ok {
				out = append(out, c)
			}
		}
		return nil
	})
	return out, err
}

func (r e2eeRepo) ReplaceCrossSigningKeys(ctx context.Context, userID int64, keys []E2EECrossSigningKey, expectedMaster *string) error {
	return r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		rows, err := q.ListE2EECrossSigningKeysForUpdate(ctx, userID)
		if err != nil {
			return err
		}
		current := make(map[string]string, len(rows))
		for _, row := range rows {
			current[row.Usage] = row.PublicKey
		}
		master, hasMaster := current["master"]
		if (expectedMaster == nil) == hasMaster || (expectedMaster != nil && *expectedMaster != master) {
			return ErrConflict
		}
		var replaced, signing []string
		for _, k := range keys {
			if old, ok := current[k.Usage]; ok && old != k.PublicKey {
				replaced = append(replaced, old)
				signing = append(signing, "ed25519:"+old)
			}
		}
		if len(replaced) > 0 {
			if err = q.DeleteE2EESignaturesOfKeys(ctx, sqlcdb.DeleteE2EESignaturesOfKeysParams{
				UserID: userID, KeyIds: replaced, SigningKeyIds: signing,
			}); err != nil {
				return err
			}
		}
		for _, k := range keys {
			if err = q.UpsertE2EECrossSigningKey(ctx, sqlcdb.UpsertE2EECrossSigningKeyParams{
				UserID: userID, Usage: k.Usage, PublicKey: k.PublicKey, KeyJson: k.JSON,
			}); err != nil {
				return err
			}
		}
		return recordDeviceListChanges(ctx, q, []int64{userID}, nil)
	})
}

func (r e2eeRepo) AddSignatures(ctx context.Context, signerID int64, sigs []E2EESignature) error {
	return r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		own := false
		var others []int64
		for _, sig := range sigs {
			if err := q.UpsertE2EESignature(ctx, sqlcdb.UpsertE2EESignatureParams{
				TargetUserID: sig.TargetUserID, TargetKeyID: sig.TargetKeyID, SignerUserID: signerID,
				SigningKeyID: sig.SigningKeyID, Signature: sig.Signature,
			}); err != nil {
				return err
			}
			if sig.TargetUserID == signerID {
				own = true
			} else {
				others = append(others, sig.TargetUserID)
			}
		}
		if own {
			if err := recordDeviceListChanges(ctx, q, []int64{signerID}, nil); err != nil {
				return err
			}
		}
		return recordDeviceListChanges(ctx, q, others, &signerID)
	})
}

func (r e2eeRepo) Peers(ctx context.Context, viewerID int64, userIDs []int64) (map[int64]bool, error) {
	out := make(map[int64]bool, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	ids, err := r.s.q.E2EEPeers(ctx, sqlcdb.E2EEPeersParams{ViewerID: viewerID, UserIds: userIDs})
	if err != nil {
		return nil, mapError(err)
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

func (r e2eeRepo) PeersOfUser(ctx context.Context, userID int64) ([]int64, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	ids, err := r.s.q.ListE2EEPeersOfUser(ctx, userID)
	return ids, mapError(err)
}

func (r e2eeRepo) SendToDevice(ctx context.Context, b E2EEToDeviceBatch) ([]uuid.UUID, bool, error) {
	var delivered []uuid.UUID
	var duplicate bool
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		var err error
		delivered, duplicate, err = sendToDevice(ctx, q, b)
		return err
	})
	return delivered, duplicate, err
}

func sendToDevice(ctx context.Context, q *sqlcdb.Queries, b E2EEToDeviceBatch) ([]uuid.UUID, bool, error) {
	var delivered []uuid.UUID
	n, err := q.ClaimE2EEToDeviceTxn(ctx, sqlcdb.ClaimE2EEToDeviceTxnParams{SenderSessionID: b.SenderSessionID, TxnID: b.TxnID})
	if err != nil {
		return nil, false, err
	}
	if n == 0 {
		return nil, true, nil
	}
	sessions := make([]uuid.UUID, 0, len(b.Messages))
	for _, m := range b.Messages {
		sessions = append(sessions, m.SessionID)
	}
	fromSender, err := q.E2EEInboxSenderUsage(ctx, sqlcdb.E2EEInboxSenderUsageParams{SessionIds: sessions, SenderUserID: b.SenderUserID})
	if err != nil {
		return nil, false, err
	}
	owner, err := ownE2EESessions(ctx, q, b.SenderUserID, sessions)
	if err != nil {
		return nil, false, err
	}
	locked, err := q.LockE2EEInboxes(ctx, sessions)
	if err != nil {
		return nil, false, err
	}
	type load struct {
		entries, fromSender int
		bytes               int64
	}
	seq := make(map[uuid.UUID]int64, len(locked))
	used := make(map[uuid.UUID]load, len(locked))
	for _, l := range locked {
		seq[l.SessionID] = l.ToDeviceSeq
		used[l.SessionID] = load{entries: int(l.ToDeviceEntries), bytes: l.ToDeviceBytes}
	}
	for _, f := range fromSender {
		l := used[f.SessionID]
		l.fromSender = int(f.Entries)
		used[f.SessionID] = l
	}
	p := sqlcdb.InsertE2EEToDeviceParams{SenderUserID: b.SenderUserID, SenderSessionID: b.SenderSessionID, EventType: b.EventType}
	for _, m := range b.Messages {
		next, ok := seq[m.SessionID]
		if !ok {
			continue
		}
		l := used[m.SessionID]
		size := int64(len(m.Content))
		if l.entries+1 > b.MaxEntries || l.bytes+size > b.MaxBytes {
			continue
		}
		if !owner[m.SessionID] && b.MaxFromPeer > 0 && l.fromSender+1 > b.MaxFromPeer {
			continue
		}
		used[m.SessionID] = load{entries: l.entries + 1, fromSender: l.fromSender + 1, bytes: l.bytes + size}
		seq[m.SessionID] = next + 1
		p.SessionIds = append(p.SessionIds, m.SessionID)
		p.Seqs = append(p.Seqs, next+1)
		p.Contents = append(p.Contents, m.Content)
		p.Sizes = append(p.Sizes, int32(size)) //nolint:gosec // bounded by the request body limit
		delivered = append(delivered, m.SessionID)
	}
	if len(p.SessionIds) == 0 {
		return nil, false, nil
	}
	if _, err = q.InsertE2EEToDevice(ctx, p); err != nil {
		return nil, false, err
	}
	return delivered, false, nil
}

func ownE2EESessions(ctx context.Context, q *sqlcdb.Queries, userID int64, sessions []uuid.UUID) (map[uuid.UUID]bool, error) {
	mine, err := q.ListE2EEDeviceSessionsOfUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]bool, len(mine))
	for _, s := range mine {
		if slices.Contains(sessions, s) {
			out[s] = true
		}
	}
	return out, nil
}

func (r e2eeRepo) Sync(ctx context.Context, req E2EESyncRequest) (E2EESyncResult, error) {
	var out E2EESyncResult
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		out = E2EESyncResult{ToDevicePosition: req.ToDeviceSince}
		if _, err := q.AckE2EEToDevice(ctx, sqlcdb.AckE2EEToDeviceParams{SessionID: req.SessionID, Upto: req.ToDeviceSince}); err != nil {
			return err
		}
		rows, err := q.ListE2EEToDevice(ctx, sqlcdb.ListE2EEToDeviceParams{
			SessionID: req.SessionID, After: req.ToDeviceSince, MaxEvents: int32(req.MaxEvents + 1), //nolint:gosec // small constant
		})
		if err != nil {
			return err
		}
		if len(rows) > req.MaxEvents {
			rows, out.More = rows[:req.MaxEvents], true
		}
		out.Events = make([]E2EEToDeviceEvent, 0, len(rows))
		for _, row := range rows {
			out.Events = append(out.Events, E2EEToDeviceEvent{
				Position: row.Seq, SenderUserID: row.SenderUserID, Type: row.EventType, Content: row.Content,
			})
			out.ToDevicePosition = row.Seq
		}
		stream, err := q.E2EEDeviceListStream(ctx)
		if err != nil {
			return err
		}
		out.DeviceListPosition = stream.Position
		if req.HasSince && req.DeviceListFrom < stream.Position {
			if req.DeviceListFrom < stream.PurgedUpto {
				peers, err := q.ListE2EEPeersOfUser(ctx, req.UserID)
				if err != nil {
					return err
				}
				out.ChangedUsers = append([]int64{req.UserID}, peers...)
			} else {
				out.ChangedUsers, err = q.ChangedE2EEDeviceListUsers(ctx, sqlcdb.ChangedE2EEDeviceListUsersParams{
					ViewerID: req.UserID, Since: req.DeviceListFrom, Upto: stream.Position,
				})
				if err != nil {
					return err
				}
			}
		}
		out.Counts, err = keyCounts(ctx, q, req.SessionID)
		return err
	})
	return out, err
}

func removeDevices(ctx context.Context, q *sqlcdb.Queries, rows []E2EEDevice) error {
	if len(rows) == 0 {
		return nil
	}
	p := sqlcdb.DeleteE2EESignaturesOfDevicesParams{}
	users := make([]int64, 0, len(rows))
	for _, d := range rows {
		p.UserIds = append(p.UserIds, d.UserID)
		p.KeyIds = append(p.KeyIds, d.SessionID.String())
		users = append(users, d.UserID)
	}
	if err := q.DeleteE2EESignaturesOfDevices(ctx, p); err != nil {
		return err
	}
	return recordDeviceListChanges(ctx, q, users, nil)
}

func (r e2eeRepo) DeleteDevices(ctx context.Context, sessionIDs []uuid.UUID) ([]E2EEDevice, error) {
	var out []E2EEDevice
	if len(sessionIDs) == 0 {
		return nil, nil
	}
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		rows, err := q.DeleteE2EEDevices(ctx, sessionIDs)
		if err != nil {
			return err
		}
		out = make([]E2EEDevice, 0, len(rows))
		for _, row := range rows {
			out = append(out, E2EEDevice{SessionID: row.SessionID, UserID: row.UserID})
		}
		return removeDevices(ctx, q, out)
	})
	return out, err
}

func (r e2eeRepo) Purge(ctx context.Context, inboxBefore, txnBefore, changesBefore time.Time) (E2EEPurged, error) {
	var out E2EEPurged
	for {
		var batch []E2EEDevice
		err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
			batch = nil
			rows, err := q.PurgeEndedE2EEDevices(ctx, purgeBatch)
			if err != nil {
				return err
			}
			for _, row := range rows {
				batch = append(batch, E2EEDevice{SessionID: row.SessionID, UserID: row.UserID})
			}
			return removeDevices(ctx, q, batch)
		})
		if err != nil {
			return out, err
		}
		out.Devices = append(out.Devices, batch...)
		if len(batch) < purgeBatch {
			break
		}
	}
	steps := []struct {
		total *int64
		run   func(ctx context.Context) (int64, error)
	}{
		{&out.ToDevice, func(ctx context.Context) (int64, error) {
			return r.s.q.PurgeE2EEToDevice(ctx, sqlcdb.PurgeE2EEToDeviceParams{Before: inboxBefore, Batch: purgeBatch})
		}},
		{&out.Transactions, func(ctx context.Context) (int64, error) {
			return r.s.q.PurgeE2EEToDeviceTxns(ctx, sqlcdb.PurgeE2EEToDeviceTxnsParams{Before: txnBefore, Batch: purgeBatch})
		}},
		{&out.DeviceChanges, func(ctx context.Context) (int64, error) {
			return r.s.q.PurgeE2EEDeviceListChanges(ctx, sqlcdb.PurgeE2EEDeviceListChangesParams{Before: changesBefore, Batch: purgeBatch})
		}},
	}
	for _, step := range steps {
		for {
			callCtx, cancel := r.s.call(ctx)
			n, err := step.run(callCtx)
			cancel()
			if err != nil {
				return out, mapError(err)
			}
			*step.total += n
			if n < purgeBatch {
				break
			}
		}
	}
	return out, nil
}

func (r e2eeRepo) AccountData(ctx context.Context, userID int64, dataType string) (E2EEAccountData, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	row, err := r.s.q.GetE2EEAccountData(ctx, sqlcdb.GetE2EEAccountDataParams{UserID: userID, DataType: dataType})
	return E2EEAccountData{Content: row.Content, Version: row.Version}, mapError(err)
}

func (r e2eeRepo) SetAccountData(ctx context.Context, userID int64, dataType string, content json.RawMessage, limits E2EEAccountDataLimits, cond E2EEAccountDataCondition) (int64, error) {
	var version int64
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := q.LockE2EEAccountData(ctx, userID); err != nil {
			return err
		}
		current, err := q.E2EEAccountDataVersion(ctx, sqlcdb.E2EEAccountDataVersionParams{UserID: userID, DataType: dataType})
		exists := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !cond.Holds(exists, current) {
			return ErrPrecondition
		}
		usage, err := q.E2EEAccountDataUsage(ctx, sqlcdb.E2EEAccountDataUsageParams{UserID: userID, DataType: dataType})
		if err != nil {
			return err
		}
		if int(usage.Types)+1 > limits.MaxTypes || usage.Bytes+int64(len(content)) > limits.MaxBytes {
			return ErrLimit
		}
		version, err = q.UpsertE2EEAccountData(ctx, sqlcdb.UpsertE2EEAccountDataParams{
			UserID: userID, DataType: dataType, Content: content, SizeBytes: int32(len(content)), //nolint:gosec // bounded by the request body limit
		})
		return err
	})
	return version, err
}

func backupFrom(row sqlcdb.E2eeBackupVersion) E2EEBackupVersion {
	return E2EEBackupVersion{Version: row.Version, UserID: row.UserID, Algorithm: row.Algorithm, AuthData: row.AuthData, Etag: row.Etag}
}

func withBackupCount(ctx context.Context, q *sqlcdb.Queries, row sqlcdb.E2eeBackupVersion) (E2EEBackupVersion, error) {
	out := backupFrom(row)
	usage, err := q.E2EEBackupUsage(ctx, sqlcdb.E2EEBackupUsageParams{UserID: row.UserID, Version: row.Version})
	out.Keys = int(usage.Keys)
	return out, err
}

func (r e2eeRepo) ReadyUsers(ctx context.Context, userIDs []int64) ([]int64, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	ids, err := r.s.q.ListE2EEReadyUsers(ctx, userIDs)
	return ids, mapError(err)
}

func (r e2eeRepo) CurrentBackup(ctx context.Context, userID int64) (E2EEBackupVersion, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	row, err := r.s.q.CurrentE2EEBackupVersion(ctx, userID)
	if err != nil {
		return E2EEBackupVersion{}, mapError(err)
	}
	out, err := withBackupCount(ctx, r.s.q, row)
	return out, mapError(err)
}

func (r e2eeRepo) Backup(ctx context.Context, userID, version int64) (E2EEBackupVersion, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	row, err := r.s.q.GetE2EEBackupVersion(ctx, sqlcdb.GetE2EEBackupVersionParams{UserID: userID, Version: version})
	if err != nil {
		return E2EEBackupVersion{}, mapError(err)
	}
	out, err := withBackupCount(ctx, r.s.q, row)
	return out, mapError(err)
}

func (r e2eeRepo) CreateBackup(ctx context.Context, userID int64, algorithm string, authData json.RawMessage, expectedCurrent *int64) (E2EEBackupVersion, error) {
	var out E2EEBackupVersion
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		current, err := q.CurrentE2EEBackupVersionForUpdate(ctx, userID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if expectedCurrent != nil {
				return ErrConflict
			}
		case err != nil:
			return err
		default:
			if expectedCurrent == nil || *expectedCurrent != current.Version {
				return ErrConflict
			}
			if _, err = q.DeleteE2EEBackupVersion(ctx, sqlcdb.DeleteE2EEBackupVersionParams{UserID: userID, Version: current.Version}); err != nil {
				return err
			}
			if _, err = q.DeleteE2EEBackupKeys(ctx, sqlcdb.DeleteE2EEBackupKeysParams{UserID: userID, Version: current.Version}); err != nil {
				return err
			}
		}
		row, err := q.CreateE2EEBackupVersion(ctx, sqlcdb.CreateE2EEBackupVersionParams{UserID: userID, Algorithm: algorithm, AuthData: authData})
		if err != nil {
			return err
		}
		out = backupFrom(row)
		return nil
	})
	return out, err
}

func (r e2eeRepo) UpdateBackup(ctx context.Context, userID, version int64, algorithm string, authData json.RawMessage) error {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	n, err := r.s.q.UpdateE2EEBackupAuthData(ctx, sqlcdb.UpdateE2EEBackupAuthDataParams{
		UserID: userID, Version: version, Algorithm: algorithm, AuthData: authData,
	})
	if err != nil {
		return mapError(err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (r e2eeRepo) DeleteBackup(ctx context.Context, userID, version int64) error {
	return r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		n, err := q.DeleteE2EEBackupVersion(ctx, sqlcdb.DeleteE2EEBackupVersionParams{UserID: userID, Version: version})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		_, err = q.DeleteE2EEBackupKeys(ctx, sqlcdb.DeleteE2EEBackupKeysParams{UserID: userID, Version: version})
		return err
	})
}

func (r e2eeRepo) PutBackupKeys(ctx context.Context, userID, version int64, keys []E2EEBackupKey, maxKeys int, maxBytes int64) (E2EEBackupVersion, error) {
	var out E2EEBackupVersion
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		current, err := q.CurrentE2EEBackupVersionForUpdate(ctx, userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if current.Version != version {
			return ErrConflict
		}
		usage, err := q.E2EEBackupUsage(ctx, sqlcdb.E2EEBackupUsageParams{UserID: userID, Version: version})
		if err != nil {
			return err
		}
		p := sqlcdb.UpsertE2EEBackupKeysParams{UserID: userID, Version: version}
		for _, k := range keys {
			p.RoomIds = append(p.RoomIds, k.RoomID)
			p.MegolmSessionIds = append(p.MegolmSessionIds, k.MegolmSessionID)
			p.FirstMessageIndexes = append(p.FirstMessageIndexes, k.FirstMessageIndex)
			p.ForwardedCounts = append(p.ForwardedCounts, k.ForwardedCount)
			p.Verified = append(p.Verified, k.IsVerified)
			p.SessionDatas = append(p.SessionDatas, k.SessionData)
			p.Sizes = append(p.Sizes, int32(len(k.SessionData))) //nolint:gosec // bounded by the request body limit
		}
		present, err := q.E2EEBackupKeysPresent(ctx, sqlcdb.E2EEBackupKeysPresentParams{
			RoomIds: p.RoomIds, MegolmSessionIds: p.MegolmSessionIds, UserID: userID, Version: version,
		})
		if err != nil {
			return err
		}
		type keyRef struct{ room, session string }
		had := make(map[keyRef]int64, len(present))
		for _, row := range present {
			had[keyRef{row.RoomID, row.MegolmSessionID}] = int64(row.SizeBytes)
		}
		added, grown := 0, int64(0)
		for _, k := range keys {
			old, ok := had[keyRef{k.RoomID, k.MegolmSessionID}]
			if !ok {
				added++
			}
			grown += max(0, int64(len(k.SessionData))-old)
		}
		if int(usage.Keys)+added > maxKeys || usage.Bytes+grown > maxBytes {
			return ErrLimit
		}
		if len(keys) > 0 {
			if _, err = q.UpsertE2EEBackupKeys(ctx, p); err != nil {
				return err
			}
		}
		etag, err := q.BumpE2EEBackupEtag(ctx, sqlcdb.BumpE2EEBackupEtagParams{UserID: userID, Version: version})
		if err != nil {
			return err
		}
		current.Etag = etag
		out, err = withBackupCount(ctx, q, current)
		return err
	})
	return out, err
}

func (r e2eeRepo) BackupKeys(ctx context.Context, userID, version int64, afterRoom, afterSession string, limit int) (E2EEBackupPage, error) {
	if _, err := r.Backup(ctx, userID, version); err != nil {
		return E2EEBackupPage{}, err
	}
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListE2EEBackupKeys(ctx, sqlcdb.ListE2EEBackupKeysParams{
		UserID: userID, Version: version, AfterRoom: afterRoom, AfterSession: afterSession, MaxKeys: int32(limit + 1), //nolint:gosec // small constant
	})
	if err != nil {
		return E2EEBackupPage{}, mapError(err)
	}
	var out E2EEBackupPage
	if len(rows) > limit {
		rows, out.More = rows[:limit], true
	}
	out.Keys = make([]E2EEBackupKey, 0, len(rows))
	for _, row := range rows {
		out.Keys = append(out.Keys, E2EEBackupKey{
			RoomID: row.RoomID, MegolmSessionID: row.MegolmSessionID, FirstMessageIndex: row.FirstMessageIndex,
			ForwardedCount: row.ForwardedCount, IsVerified: row.IsVerified, SessionData: row.SessionData,
		})
	}
	return out, nil
}

package e2ee

import "encoding/json"

type Reauth struct {
	Password         string `json:"password,omitempty"`
	RecoveryVerifier string `json:"recovery_verifier,omitempty"`
	Code             string `json:"code,omitempty"`
}

type ReauthGrant struct {
	ExpiresIn int  `json:"expires_in"`
	Strong    bool `json:"strong"`
}

type UploadRequest struct {
	DeviceKeys   json.RawMessage            `json:"device_keys,omitempty"`
	OneTimeKeys  map[string]json.RawMessage `json:"one_time_keys,omitempty"`
	FallbackKeys map[string]json.RawMessage `json:"fallback_keys,omitempty"`
}

type UploadResponse struct {
	OneTimeKeyCounts map[string]int `json:"one_time_key_counts"`
}

type QueryRequest struct {
	DeviceKeys map[string][]string `json:"device_keys"`
	Timeout    *int64              `json:"timeout,omitempty"`
}

type QueryResponse struct {
	DeviceKeys      map[string]map[string]json.RawMessage `json:"device_keys"`
	MasterKeys      map[string]json.RawMessage            `json:"master_keys"`
	SelfSigningKeys map[string]json.RawMessage            `json:"self_signing_keys"`
	UserSigningKeys map[string]json.RawMessage            `json:"user_signing_keys"`
	Failures        map[string]json.RawMessage            `json:"failures"`
}

type ClaimRequest struct {
	OneTimeKeys map[string]map[string]string `json:"one_time_keys"`
	Timeout     *int64                       `json:"timeout,omitempty"`
}

type ClaimResponse struct {
	OneTimeKeys map[string]map[string]map[string]json.RawMessage `json:"one_time_keys"`
	Failures    map[string]json.RawMessage                       `json:"failures"`
}

type SigningKeysRequest struct {
	MasterKey      json.RawMessage `json:"master_key,omitempty"`
	SelfSigningKey json.RawMessage `json:"self_signing_key,omitempty"`
	UserSigningKey json.RawMessage `json:"user_signing_key,omitempty"`
	Auth           *Reauth         `json:"auth,omitempty"`
}

type SignatureFailure struct {
	Errcode string `json:"errcode"`
	Error   string `json:"error"`
}

type SignaturesResponse struct {
	Failures map[string]map[string]SignatureFailure `json:"failures"`
}

type ToDeviceRequest struct {
	Messages map[string]map[string]json.RawMessage `json:"messages"`
}

type ToDeviceEvent struct {
	Sender  string          `json:"sender"`
	Type    string          `json:"type"`
	Content json.RawMessage `json:"content"`
}

type DeviceLists struct {
	Changed []string `json:"changed"`
	Left    []string `json:"left"`
}

type ToDeviceEvents struct {
	Events []ToDeviceEvent `json:"events"`
	More   bool            `json:"more"`
}

type SyncResponse struct {
	NextBatch                    string         `json:"next_batch"`
	ToDevice                     ToDeviceEvents `json:"to_device"`
	DeviceLists                  DeviceLists    `json:"device_lists"`
	DeviceOneTimeKeysCount       map[string]int `json:"device_one_time_keys_count"`
	DeviceUnusedFallbackKeyTypes []string       `json:"device_unused_fallback_key_types"`
	UserID                       string         `json:"user_id"`
	DeviceID                     string         `json:"device_id"`
}

type AccountDataRequest struct {
	Content     json.RawMessage `json:"content"`
	Auth        *Reauth         `json:"auth,omitempty"`
	IfMatch     *int64          `json:"-"`
	IfNoneMatch bool            `json:"-"`
}

type BackupVersionRequest struct {
	Algorithm string          `json:"algorithm"`
	AuthData  json.RawMessage `json:"auth_data"`
	Version   string          `json:"version,omitempty"`
	Auth      *Reauth         `json:"auth,omitempty"`
}

type BackupVersionCreated struct {
	Version string `json:"version"`
}

type BackupVersionInfo struct {
	Algorithm string          `json:"algorithm"`
	AuthData  json.RawMessage `json:"auth_data"`
	Count     int             `json:"count"`
	Etag      string          `json:"etag"`
	Version   string          `json:"version"`
}

type BackupDeleteRequest struct {
	Auth *Reauth `json:"auth,omitempty"`
}

type KeyBackupData struct {
	FirstMessageIndex int32           `json:"first_message_index"`
	ForwardedCount    int32           `json:"forwarded_count"`
	IsVerified        bool            `json:"is_verified"`
	SessionData       json.RawMessage `json:"session_data"`
}

type RoomKeyBackup struct {
	Sessions map[string]KeyBackupData `json:"sessions"`
}

type BackupKeys struct {
	Rooms     map[string]RoomKeyBackup `json:"rooms"`
	NextBatch string                   `json:"next_batch,omitempty"`
}

type BackupKeysResult struct {
	Count int    `json:"count"`
	Etag  string `json:"etag"`
}

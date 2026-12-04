-- name: GetE2EEDeviceForUpdate :one
SELECT * FROM e2ee_devices WHERE session_id = @session_id FOR UPDATE;

-- name: InsertE2EEDevice :exec
INSERT INTO e2ee_devices (session_id, user_id, device_keys) VALUES (@session_id, @user_id, @device_keys);

-- name: ListE2EEDevicesOfUsers :many
SELECT d.session_id, d.user_id, d.device_keys
FROM e2ee_devices d
JOIN user_sessions s ON s.id = d.session_id
WHERE d.user_id = ANY(@user_ids::BIGINT[]) AND s.revoked_at IS NULL AND s.expires_at > now()
ORDER BY d.user_id, d.created_at;

-- name: ListE2EEDeviceSessionsOfUser :many
SELECT d.session_id
FROM e2ee_devices d
JOIN user_sessions s ON s.id = d.session_id
WHERE d.user_id = @user_id AND s.revoked_at IS NULL AND s.expires_at > now();

-- name: DeleteE2EEDevices :many
DELETE FROM e2ee_devices WHERE session_id = ANY(@session_ids::UUID[]) RETURNING session_id, user_id;

-- name: PurgeEndedE2EEDevices :many
DELETE FROM e2ee_devices d USING user_sessions s
WHERE s.id = d.session_id AND (s.revoked_at IS NOT NULL OR s.expires_at <= now())
RETURNING d.session_id, d.user_id;

-- name: InsertE2EEOneTimeKeys :execrows
INSERT INTO e2ee_one_time_keys (session_id, key_id, algorithm, key_json)
SELECT @session_id::UUID, unnest(@key_ids::TEXT[]), unnest(@algorithms::TEXT[]), unnest(@key_jsons::JSONB[])
ON CONFLICT (session_id, key_id) DO NOTHING;

-- name: CountE2EEOneTimeKeys :many
SELECT algorithm, count(*)::INT AS count FROM e2ee_one_time_keys WHERE session_id = @session_id GROUP BY algorithm;

-- name: CountAllE2EEOneTimeKeys :one
SELECT count(*)::INT FROM e2ee_one_time_keys WHERE session_id = @session_id;

-- name: ClaimE2EEOneTimeKey :one
DELETE FROM e2ee_one_time_keys
WHERE (session_id, key_id) = (
    SELECT o.session_id, o.key_id FROM e2ee_one_time_keys o
    WHERE o.session_id = @session_id AND o.algorithm = @algorithm
    ORDER BY o.created_at, o.key_id
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING key_id, key_json;

-- name: UpsertE2EEFallbackKey :exec
INSERT INTO e2ee_fallback_keys (session_id, algorithm, key_id, key_json)
VALUES (@session_id, @algorithm, @key_id, @key_json)
ON CONFLICT (session_id, algorithm) DO UPDATE
SET key_id = EXCLUDED.key_id, key_json = EXCLUDED.key_json, used = false, created_at = now()
WHERE e2ee_fallback_keys.key_id <> EXCLUDED.key_id;

-- name: ClaimE2EEFallbackKey :one
UPDATE e2ee_fallback_keys SET used = true
WHERE session_id = @session_id AND algorithm = @algorithm
RETURNING key_id, key_json;

-- name: ListUnusedE2EEFallbackAlgorithms :many
SELECT algorithm FROM e2ee_fallback_keys WHERE session_id = @session_id AND NOT used ORDER BY algorithm;

-- name: ListE2EECrossSigningKeys :many
SELECT * FROM e2ee_cross_signing_keys WHERE user_id = ANY(@user_ids::BIGINT[]);

-- name: ListE2EECrossSigningKeysForUpdate :many
SELECT * FROM e2ee_cross_signing_keys WHERE user_id = @user_id FOR UPDATE;

-- name: UpsertE2EECrossSigningKey :exec
INSERT INTO e2ee_cross_signing_keys (user_id, usage, public_key, key_json)
VALUES (@user_id, @usage, @public_key, @key_json)
ON CONFLICT (user_id, usage) DO UPDATE
SET public_key = EXCLUDED.public_key, key_json = EXCLUDED.key_json, updated_at = now();

-- name: DeleteE2EESignaturesOfKeys :exec
DELETE FROM e2ee_signatures
WHERE (target_user_id = @user_id AND target_key_id = ANY(@key_ids::TEXT[]))
   OR (signer_user_id = @user_id AND signing_key_id = ANY(@signing_key_ids::TEXT[]));

-- name: UpsertE2EESignature :exec
INSERT INTO e2ee_signatures (target_user_id, target_key_id, signer_user_id, signing_key_id, signature)
VALUES (@target_user_id, @target_key_id, @signer_user_id, @signing_key_id, @signature)
ON CONFLICT (target_user_id, target_key_id, signer_user_id, signing_key_id) DO UPDATE
SET signature = EXCLUDED.signature, created_at = now();

-- name: ListE2EESignaturesVisibleTo :many
SELECT * FROM e2ee_signatures
WHERE target_user_id = ANY(@user_ids::BIGINT[]) AND (signer_user_id = target_user_id OR signer_user_id = @viewer_id);

-- name: InsertE2EEDeviceListChange :one
INSERT INTO e2ee_device_list_changes (user_id) VALUES (@user_id) RETURNING position;

-- name: InsertE2EEDeviceListChanges :exec
INSERT INTO e2ee_device_list_changes (user_id) SELECT DISTINCT unnest(@user_ids::BIGINT[]);

-- name: LatestE2EEDeviceListPosition :one
SELECT COALESCE(max(position), 0)::BIGINT FROM e2ee_device_list_changes;

-- name: OldestE2EEDeviceListPosition :one
SELECT COALESCE(min(position), 0)::BIGINT FROM e2ee_device_list_changes;

-- name: ChangedE2EEDeviceListUsers :many
SELECT DISTINCT c.user_id
FROM e2ee_device_list_changes c
WHERE c.position > @since AND c.position <= @upto
  AND (c.user_id = @viewer_id OR c.user_id IN (
    SELECT other.user_id
    FROM participants mine
    JOIN participants other ON other.chat_id = mine.chat_id AND other.user_id <> mine.user_id
    JOIN chats ch ON ch.id = mine.chat_id
    WHERE mine.user_id = @viewer_id AND ch.type = 'direct'
  ))
ORDER BY c.user_id;

-- name: E2EEPeers :many
SELECT DISTINCT other.user_id
FROM participants mine
JOIN participants other ON other.chat_id = mine.chat_id AND other.user_id <> mine.user_id
JOIN chats ch ON ch.id = mine.chat_id
WHERE mine.user_id = @viewer_id AND ch.type = 'direct' AND other.user_id = ANY(@user_ids::BIGINT[])
  AND NOT EXISTS (
    SELECT 1 FROM user_blocks b
    WHERE (b.blocker_id = mine.user_id AND b.blocked_id = other.user_id)
       OR (b.blocker_id = other.user_id AND b.blocked_id = mine.user_id)
  );

-- name: ListE2EEPeersOfUser :many
SELECT DISTINCT other.user_id
FROM participants mine
JOIN participants other ON other.chat_id = mine.chat_id AND other.user_id <> mine.user_id
JOIN chats ch ON ch.id = mine.chat_id
WHERE mine.user_id = @viewer_id AND ch.type = 'direct'
ORDER BY other.user_id;

-- name: PurgeE2EEDeviceListChanges :execrows
DELETE FROM e2ee_device_list_changes WHERE created_at < @before;

-- name: ClaimE2EEToDeviceTxn :execrows
INSERT INTO e2ee_to_device_txns (sender_session_id, txn_id) VALUES (@sender_session_id, @txn_id)
ON CONFLICT (sender_session_id, txn_id) DO NOTHING;

-- name: E2EEInboxUsage :many
SELECT session_id, count(*)::INT AS entries, COALESCE(sum(size_bytes), 0)::BIGINT AS bytes
FROM e2ee_to_device WHERE session_id = ANY(@session_ids::UUID[]) GROUP BY session_id;

-- name: InsertE2EEToDevice :execrows
INSERT INTO e2ee_to_device (session_id, sender_user_id, sender_session_id, event_type, content, size_bytes)
SELECT m.session_id, @sender_user_id::BIGINT, @sender_session_id::UUID, @event_type::TEXT, m.content, m.size_bytes
FROM (
    SELECT unnest(@session_ids::UUID[]) AS session_id, unnest(@contents::JSONB[]) AS content, unnest(@sizes::INT[]) AS size_bytes
) m
JOIN e2ee_devices d ON d.session_id = m.session_id;

-- name: AckE2EEToDevice :execrows
DELETE FROM e2ee_to_device WHERE session_id = @session_id AND position <= @upto;

-- name: ListE2EEToDevice :many
SELECT position, sender_user_id, event_type, content
FROM e2ee_to_device WHERE session_id = @session_id AND position > @after
ORDER BY position LIMIT @max_events;

-- name: PurgeE2EEToDevice :execrows
DELETE FROM e2ee_to_device WHERE created_at < @before;

-- name: PurgeE2EEToDeviceTxns :execrows
DELETE FROM e2ee_to_device_txns WHERE created_at < @before;

-- name: GetE2EEAccountData :one
SELECT content FROM e2ee_account_data WHERE user_id = @user_id AND data_type = @data_type;

-- name: UpsertE2EEAccountData :exec
INSERT INTO e2ee_account_data (user_id, data_type, content, size_bytes)
VALUES (@user_id, @data_type, @content, @size_bytes)
ON CONFLICT (user_id, data_type) DO UPDATE
SET content = EXCLUDED.content, size_bytes = EXCLUDED.size_bytes, updated_at = now();

-- name: CurrentE2EEBackupVersion :one
SELECT * FROM e2ee_backup_versions WHERE user_id = @user_id AND deleted_at IS NULL;

-- name: CurrentE2EEBackupVersionForUpdate :one
SELECT * FROM e2ee_backup_versions WHERE user_id = @user_id AND deleted_at IS NULL FOR UPDATE;

-- name: GetE2EEBackupVersion :one
SELECT * FROM e2ee_backup_versions WHERE user_id = @user_id AND version = @version AND deleted_at IS NULL;

-- name: CreateE2EEBackupVersion :one
INSERT INTO e2ee_backup_versions (user_id, algorithm, auth_data) VALUES (@user_id, @algorithm, @auth_data)
RETURNING *;

-- name: UpdateE2EEBackupAuthData :execrows
UPDATE e2ee_backup_versions SET auth_data = @auth_data
WHERE user_id = @user_id AND version = @version AND algorithm = @algorithm AND deleted_at IS NULL;

-- name: DeleteE2EEBackupVersion :execrows
UPDATE e2ee_backup_versions SET deleted_at = now()
WHERE user_id = @user_id AND version = @version AND deleted_at IS NULL;

-- name: DeleteE2EEBackupKeys :execrows
DELETE FROM e2ee_backup_keys WHERE version = @version;

-- name: E2EEBackupUsage :one
SELECT count(*)::INT AS keys, COALESCE(sum(size_bytes), 0)::BIGINT AS bytes FROM e2ee_backup_keys WHERE version = @version;

-- name: UpsertE2EEBackupKeys :execrows
INSERT INTO e2ee_backup_keys AS e (version, room_id, megolm_session_id, first_message_index, forwarded_count, is_verified, session_data, size_bytes)
SELECT @version::BIGINT, unnest(@room_ids::TEXT[]), unnest(@megolm_session_ids::TEXT[]), unnest(@first_message_indexes::INT[]),
       unnest(@forwarded_counts::INT[]), unnest(@verified::BOOLEAN[]), unnest(@session_datas::JSONB[]), unnest(@sizes::INT[])
ON CONFLICT (version, room_id, megolm_session_id) DO UPDATE
SET first_message_index = EXCLUDED.first_message_index, forwarded_count = EXCLUDED.forwarded_count,
    is_verified = EXCLUDED.is_verified, session_data = EXCLUDED.session_data, size_bytes = EXCLUDED.size_bytes, updated_at = now()
WHERE (EXCLUDED.is_verified AND NOT e.is_verified)
   OR (EXCLUDED.is_verified = e.is_verified AND (
        EXCLUDED.first_message_index < e.first_message_index
        OR (EXCLUDED.first_message_index = e.first_message_index AND EXCLUDED.forwarded_count < e.forwarded_count)));

-- name: BumpE2EEBackupEtag :one
UPDATE e2ee_backup_versions SET etag = etag + 1 WHERE version = @version RETURNING etag;

-- name: ListE2EEBackupKeys :many
SELECT room_id, megolm_session_id, first_message_index, forwarded_count, is_verified, session_data
FROM e2ee_backup_keys WHERE version = @version ORDER BY room_id, megolm_session_id;

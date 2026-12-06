-- name: GetE2EEDeviceForUpdate :one
SELECT * FROM e2ee_devices WHERE session_id = @session_id FOR UPDATE;

-- name: AnyE2EEDeviceUserID :one
SELECT COALESCE(device_keys->>'user_id', '')::text AS user_id FROM e2ee_devices LIMIT 1;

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

-- name: DeleteE2EESignaturesOfDevices :exec
DELETE FROM e2ee_signatures
WHERE (target_user_id, target_key_id) IN (SELECT unnest(@user_ids::BIGINT[]), unnest(@key_ids::TEXT[]))
   OR (signer_user_id, signing_key_id) IN (SELECT unnest(@user_ids::BIGINT[]), 'ed25519:' || unnest(@key_ids::TEXT[]));

-- name: DeleteE2EEDevices :many
DELETE FROM e2ee_devices WHERE session_id = ANY(@session_ids::UUID[]) RETURNING session_id, user_id;

-- name: PurgeEndedE2EEDevices :many
DELETE FROM e2ee_devices WHERE session_id IN (
    SELECT d.session_id FROM e2ee_devices d JOIN user_sessions s ON s.id = d.session_id
    WHERE s.revoked_at IS NOT NULL OR s.expires_at <= now()
    ORDER BY d.session_id LIMIT @batch
)
RETURNING session_id, user_id;

-- name: InsertE2EEOneTimeKeys :execrows
INSERT INTO e2ee_one_time_keys (session_id, key_id, algorithm, key_json)
SELECT @session_id::UUID, unnest(@key_ids::TEXT[]), unnest(@algorithms::TEXT[]), unnest(@key_jsons::JSONB[])
ON CONFLICT (session_id, key_id) DO NOTHING;

-- name: CountE2EEOneTimeKeys :many
SELECT algorithm, count(*)::INT AS count FROM e2ee_one_time_keys WHERE session_id = @session_id GROUP BY algorithm;

-- name: CountAllE2EEOneTimeKeys :one
SELECT count(*)::INT FROM e2ee_one_time_keys WHERE session_id = @session_id;

-- name: ClaimE2EEOneTimeKeys :many
WITH picked AS (
    SELECT k.session_id, k.key_id
    FROM (SELECT unnest(@session_ids::UUID[]) AS session_id, unnest(@algorithms::TEXT[]) AS algorithm) w
    CROSS JOIN LATERAL (
        SELECT o.session_id, o.key_id FROM e2ee_one_time_keys o
        WHERE o.session_id = w.session_id AND o.algorithm = w.algorithm
        ORDER BY o.created_at, o.key_id
        LIMIT 1
        FOR UPDATE SKIP LOCKED
    ) k
)
DELETE FROM e2ee_one_time_keys t
USING picked p
WHERE t.session_id = p.session_id AND t.key_id = p.key_id
RETURNING t.session_id, t.algorithm, t.key_id, t.key_json;

-- name: UpsertE2EEFallbackKey :exec
INSERT INTO e2ee_fallback_keys (session_id, algorithm, key_id, key_json)
VALUES (@session_id, @algorithm, @key_id, @key_json)
ON CONFLICT (session_id, algorithm) DO UPDATE
SET key_id = EXCLUDED.key_id, key_json = EXCLUDED.key_json, used = false, created_at = now()
WHERE e2ee_fallback_keys.key_id <> EXCLUDED.key_id;

-- name: ClaimE2EEFallbackKeys :many
UPDATE e2ee_fallback_keys f SET used = true
FROM (SELECT unnest(@session_ids::UUID[]) AS session_id, unnest(@algorithms::TEXT[]) AS algorithm) w
WHERE f.session_id = w.session_id AND f.algorithm = w.algorithm
RETURNING f.session_id, f.algorithm, f.key_id, f.key_json;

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

-- name: NextE2EEDeviceListPositions :one
UPDATE e2ee_device_list_stream SET position = position + @n::BIGINT RETURNING position;

-- name: InsertE2EEDeviceListChanges :exec
INSERT INTO e2ee_device_list_changes (position, user_id, only_for)
SELECT sqlc.arg('first')::BIGINT + t.n - 1, t.user_id, sqlc.narg('only_for')::BIGINT
FROM unnest(@user_ids::BIGINT[]) WITH ORDINALITY AS t(user_id, n);

-- name: E2EEDeviceListStream :one
SELECT position, purged_upto FROM e2ee_device_list_stream;

-- name: ChangedE2EEDeviceListUsers :many
SELECT c.user_id FROM e2ee_device_list_changes c
WHERE c.user_id = @viewer_id AND c.only_for IS NULL AND c.position > @since AND c.position <= @upto
UNION
SELECT c.user_id FROM e2ee_device_list_changes c
WHERE c.only_for = @viewer_id AND c.position > @since AND c.position <= @upto
UNION
SELECT p.user_id FROM (
    SELECT other.user_id
    FROM participants mine
    JOIN participants other ON other.chat_id = mine.chat_id AND other.user_id <> mine.user_id
    JOIN chats ch ON ch.id = mine.chat_id
    WHERE mine.user_id = @viewer_id
      AND (ch.type = 'direct' OR (ch.type = 'group' AND ch.group_mode = 'group' AND ch.encrypted_since IS NOT NULL AND ch.encrypted_until IS NULL))
      AND NOT EXISTS (
        SELECT 1 FROM user_blocks b
        WHERE (b.blocker_id = mine.user_id AND b.blocked_id = other.user_id)
           OR (b.blocker_id = other.user_id AND b.blocked_id = mine.user_id)
      )
) p
WHERE EXISTS (
    SELECT 1 FROM e2ee_device_list_changes c
    WHERE c.user_id = p.user_id AND c.only_for IS NULL AND c.position > @since AND c.position <= @upto
)
ORDER BY 1;

-- name: E2EEPeers :many
SELECT DISTINCT p.user_id FROM (
    SELECT other.user_id
    FROM participants mine
    JOIN participants other ON other.chat_id = mine.chat_id AND other.user_id <> mine.user_id
    JOIN chats ch ON ch.id = mine.chat_id
    WHERE mine.user_id = @viewer_id
      AND (ch.type = 'direct' OR (ch.type = 'group' AND ch.group_mode = 'group' AND ch.encrypted_since IS NOT NULL AND ch.encrypted_until IS NULL))
      AND NOT EXISTS (
        SELECT 1 FROM user_blocks b
        WHERE (b.blocker_id = mine.user_id AND b.blocked_id = other.user_id)
           OR (b.blocker_id = other.user_id AND b.blocked_id = mine.user_id)
      )
) p
WHERE p.user_id = ANY(@user_ids::BIGINT[]);

-- name: ListE2EEPeersOfUser :many
SELECT DISTINCT p.user_id FROM (
    SELECT other.user_id
    FROM participants mine
    JOIN participants other ON other.chat_id = mine.chat_id AND other.user_id <> mine.user_id
    JOIN chats ch ON ch.id = mine.chat_id
    WHERE mine.user_id = @viewer_id
      AND (ch.type = 'direct' OR (ch.type = 'group' AND ch.group_mode = 'group' AND ch.encrypted_since IS NOT NULL AND ch.encrypted_until IS NULL))
      AND NOT EXISTS (
        SELECT 1 FROM user_blocks b
        WHERE (b.blocker_id = mine.user_id AND b.blocked_id = other.user_id)
           OR (b.blocker_id = other.user_id AND b.blocked_id = mine.user_id)
      )
) p
ORDER BY p.user_id;

-- name: PurgeE2EEDeviceListChanges :one
WITH gone AS (
    DELETE FROM e2ee_device_list_changes WHERE position IN (
        SELECT x.position FROM e2ee_device_list_changes x WHERE x.created_at < @before ORDER BY x.position LIMIT @batch
    ) RETURNING position
), mark AS (
    UPDATE e2ee_device_list_stream SET purged_upto = GREATEST(purged_upto, (SELECT COALESCE(max(position), 0) FROM gone))
    RETURNING purged_upto
)
SELECT (SELECT count(*) FROM gone)::BIGINT AS purged FROM mark;

-- name: ClaimE2EEToDeviceTxn :execrows
INSERT INTO e2ee_to_device_txns (sender_session_id, txn_id) VALUES (@sender_session_id, @txn_id)
ON CONFLICT (sender_session_id, txn_id) DO NOTHING;

-- name: LockE2EEInboxes :many
SELECT session_id, to_device_seq FROM e2ee_devices
WHERE session_id = ANY(@session_ids::UUID[]) ORDER BY session_id FOR UPDATE;

-- name: E2EEInboxSenderUsage :many
SELECT session_id, count(*)::INT AS entries
FROM e2ee_to_device WHERE session_id = ANY(@session_ids::UUID[]) AND sender_user_id = @sender_user_id GROUP BY session_id;

-- name: E2EEInboxUsage :many
SELECT session_id, count(*)::INT AS entries, COALESCE(sum(size_bytes), 0)::BIGINT AS bytes
FROM e2ee_to_device WHERE session_id = ANY(@session_ids::UUID[]) GROUP BY session_id;

-- name: InsertE2EEToDevice :execrows
INSERT INTO e2ee_to_device (session_id, seq, sender_user_id, sender_session_id, event_type, content, size_bytes)
SELECT unnest(@session_ids::UUID[]), unnest(@seqs::BIGINT[]), @sender_user_id::BIGINT, @sender_session_id::UUID, @event_type::TEXT,
       unnest(@contents::JSONB[]), unnest(@sizes::INT[]);

-- name: SetE2EEInboxSeqs :exec
UPDATE e2ee_devices d SET to_device_seq = v.seq
FROM (SELECT unnest(@session_ids::UUID[]) AS session_id, unnest(@seqs::BIGINT[]) AS seq) v
WHERE d.session_id = v.session_id;

-- name: AckE2EEToDevice :execrows
DELETE FROM e2ee_to_device WHERE session_id = @session_id AND seq <= @upto;

-- name: ListE2EEToDevice :many
SELECT seq, sender_user_id, event_type, content
FROM e2ee_to_device WHERE session_id = @session_id AND seq > @after
ORDER BY seq LIMIT @max_events;

-- name: PurgeE2EEToDevice :execrows
DELETE FROM e2ee_to_device WHERE (session_id, seq) IN (
    SELECT x.session_id, x.seq FROM e2ee_to_device x WHERE x.created_at < @before ORDER BY x.created_at LIMIT @batch
);

-- name: PurgeE2EEToDeviceTxns :execrows
DELETE FROM e2ee_to_device_txns WHERE (sender_session_id, txn_id) IN (
    SELECT x.sender_session_id, x.txn_id FROM e2ee_to_device_txns x WHERE x.created_at < @before ORDER BY x.created_at LIMIT @batch
);

-- name: GetE2EEAccountData :one
SELECT content FROM e2ee_account_data WHERE user_id = @user_id AND data_type = @data_type;

-- name: LockE2EEAccountData :exec
SELECT pg_advisory_xact_lock(hashtextextended('e2ee_account_data', @user_id::BIGINT));

-- name: E2EEAccountDataUsage :one
SELECT count(*)::INT AS types, COALESCE(sum(size_bytes), 0)::BIGINT AS bytes
FROM e2ee_account_data WHERE user_id = @user_id AND data_type <> @data_type;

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
INSERT INTO e2ee_backup_versions (user_id, version, algorithm, auth_data)
SELECT @user_id, COALESCE(max(v.version), 0) + 1, @algorithm, @auth_data
FROM e2ee_backup_versions v WHERE v.user_id = @user_id
RETURNING *;

-- name: UpdateE2EEBackupAuthData :execrows
UPDATE e2ee_backup_versions SET auth_data = @auth_data
WHERE user_id = @user_id AND version = @version AND algorithm = @algorithm AND deleted_at IS NULL;

-- name: DeleteE2EEBackupVersion :execrows
UPDATE e2ee_backup_versions SET deleted_at = now()
WHERE user_id = @user_id AND version = @version AND deleted_at IS NULL;

-- name: DeleteE2EEBackupKeys :execrows
DELETE FROM e2ee_backup_keys WHERE user_id = @user_id AND version = @version;

-- name: E2EEBackupUsage :one
SELECT count(*)::INT AS keys, COALESCE(sum(size_bytes), 0)::BIGINT AS bytes
FROM e2ee_backup_keys WHERE user_id = @user_id AND version = @version;

-- name: E2EEBackupKeysPresent :many
SELECT k.room_id, k.megolm_session_id, k.size_bytes
FROM e2ee_backup_keys k
JOIN (SELECT unnest(@room_ids::TEXT[]) AS room_id, unnest(@megolm_session_ids::TEXT[]) AS megolm_session_id) n
  ON n.room_id = k.room_id AND n.megolm_session_id = k.megolm_session_id
WHERE k.user_id = @user_id AND k.version = @version;

-- name: UpsertE2EEBackupKeys :execrows
INSERT INTO e2ee_backup_keys AS e (user_id, version, room_id, megolm_session_id, first_message_index, forwarded_count, is_verified, session_data, size_bytes)
SELECT @user_id::BIGINT, @version::BIGINT, unnest(@room_ids::TEXT[]), unnest(@megolm_session_ids::TEXT[]), unnest(@first_message_indexes::INT[]),
       unnest(@forwarded_counts::INT[]), unnest(@verified::BOOLEAN[]), unnest(@session_datas::JSONB[]), unnest(@sizes::INT[])
ON CONFLICT (user_id, version, room_id, megolm_session_id) DO UPDATE
SET first_message_index = EXCLUDED.first_message_index, forwarded_count = EXCLUDED.forwarded_count,
    is_verified = EXCLUDED.is_verified, session_data = EXCLUDED.session_data, size_bytes = EXCLUDED.size_bytes, updated_at = now()
WHERE (EXCLUDED.is_verified AND NOT e.is_verified)
   OR (EXCLUDED.is_verified = e.is_verified AND (
        EXCLUDED.first_message_index < e.first_message_index
        OR (EXCLUDED.first_message_index = e.first_message_index AND EXCLUDED.forwarded_count < e.forwarded_count)));

-- name: BumpE2EEBackupEtag :one
UPDATE e2ee_backup_versions SET etag = etag + 1 WHERE user_id = @user_id AND version = @version RETURNING etag;

-- name: ListE2EEBackupKeys :many
SELECT room_id, megolm_session_id, first_message_index, forwarded_count, is_verified, session_data
FROM e2ee_backup_keys
WHERE user_id = @user_id AND version = @version AND (room_id, megolm_session_id) > (@after_room::TEXT, @after_session::TEXT)
ORDER BY room_id, megolm_session_id
LIMIT @max_keys;

-- name: ListE2EEReadyUsers :many
SELECT u::bigint AS user_id FROM unnest(@user_ids::bigint[]) AS u WHERE e2ee_ready(u);

-- name: InsertDirectChat :one
-- Does nothing (and returns no row) when the pair already has a chat.
INSERT INTO chats (id, type, direct_key, created_by, encrypted_since)
VALUES (COALESCE(sqlc.narg(id)::bigint, nextval(pg_get_serial_sequence('chats', 'id'))), 'direct', @direct_key, @created_by,
        CASE WHEN @encrypted::boolean THEN now() END)
ON CONFLICT (direct_key) DO NOTHING
RETURNING *;

-- name: GetDirectChat :one
SELECT * FROM chats WHERE direct_key = @direct_key;

-- name: InsertGroupChat :one
INSERT INTO chats (type, name, description, avatar_url, created_by, group_mode, encrypted_since)
VALUES ('group', @name, @description, @avatar_url, @created_by, @group_mode, CASE WHEN @encrypted::bool THEN now() END)
RETURNING *;

-- name: GetChat :one
SELECT * FROM chats WHERE id = @id;

-- name: LockChat :one
SELECT * FROM chats WHERE id = @id FOR UPDATE;

-- name: DeleteChat :execrows
WITH gone AS (DELETE FROM chats WHERE id = @id RETURNING id)
INSERT INTO chat_deletions (chat_id) SELECT id FROM gone
ON CONFLICT (chat_id) DO UPDATE SET deleted_at = now(), emitted_at = NULL, messages_done = false, search_done = false;

-- name: ListStaleChatDeletions :many
SELECT chat_id, deleted_at FROM chat_deletions
WHERE COALESCE(emitted_at, deleted_at) < @before::timestamptz
ORDER BY deleted_at
LIMIT @max_rows;

-- name: MarkChatDeletionEmitted :exec
UPDATE chat_deletions SET emitted_at = now() WHERE chat_id = @chat_id;

-- name: MarkChatDeletionDone :exec
UPDATE chat_deletions
SET messages_done = messages_done OR @messages::boolean, search_done = search_done OR @search::boolean
WHERE chat_id = @chat_id;

-- name: DeleteFinishedChatDeletion :exec
DELETE FROM chat_deletions WHERE chat_id = @chat_id AND messages_done AND search_done;

-- name: ListUserChats :many
SELECT c.*
FROM chats c
JOIN participants p ON p.chat_id = c.id
WHERE p.user_id = @user_id
ORDER BY c.updated_at DESC, c.id DESC
LIMIT @max_rows;

-- name: AddParticipant :one
INSERT INTO participants (chat_id, user_id, role, engaged)
VALUES (@chat_id, @user_id, @role, @engaged)
RETURNING *;

-- name: MarkEngaged :exec
UPDATE participants SET engaged = true WHERE chat_id = @chat_id AND user_id = @user_id AND NOT engaged;

-- name: GetParticipant :one
SELECT * FROM participants WHERE chat_id = @chat_id AND user_id = @user_id;

-- name: LockParticipant :one
SELECT * FROM participants WHERE chat_id = @chat_id AND user_id = @user_id FOR UPDATE;

-- name: ListParticipants :many
SELECT * FROM participants WHERE chat_id = @chat_id ORDER BY joined_at, user_id;

-- name: RemoveParticipant :execrows
DELETE FROM participants WHERE chat_id = @chat_id AND user_id = @user_id;

-- name: SetParticipantRole :execrows
UPDATE participants SET role = @role WHERE chat_id = @chat_id AND user_id = @user_id;

-- name: MarkRead :execrows
-- The read marker only moves forward: no row is updated when it is already at or past the message.
UPDATE participants
SET last_read_message_id = @message_id::bigint, last_read_at = now(), engaged = true
WHERE chat_id = @chat_id AND user_id = @user_id
  AND (last_read_message_id IS NULL OR last_read_message_id < @message_id::bigint);

-- name: LockChatsOfUser :many
-- Chats that reference the user as member, creator, uploader, invitation party or pinner (each side is an
-- indexed lookup, not a scan of all chats): deleting the user also rewrites
-- chats.created_by and attachments.uploader_id (SET NULL), so those chats must be locked in one id order
-- or two deletions can deadlock.
SELECT c.id
FROM chats c
WHERE c.id IN (
    SELECT ch.id FROM chats ch WHERE ch.created_by = sqlc.arg(user_id)::bigint
    UNION
    SELECT p.chat_id FROM participants p WHERE p.user_id = sqlc.arg(user_id)::bigint
    UNION
    SELECT a.chat_id FROM attachments a WHERE a.uploader_id = sqlc.arg(user_id)::bigint
    UNION
    SELECT r.chat_id FROM approval_requests r
    WHERE r.chat_id IS NOT NULL AND (r.requester_id = sqlc.arg(user_id)::bigint OR r.recipient_id = sqlc.arg(user_id)::bigint)
    UNION
    SELECT pin.chat_id FROM user_chat_pins pin WHERE pin.user_id = sqlc.arg(user_id)::bigint
)
ORDER BY c.id
FOR UPDATE OF c;

-- name: ListDirectChatIDsOfUser :many
SELECT c.id
FROM chats c
JOIN participants p ON p.chat_id = c.id
WHERE p.user_id = @user_id AND c.type = 'direct'
ORDER BY c.id
FOR UPDATE OF c;

-- name: ListOwnedGroupIDs :many
SELECT c.id
FROM chats c
JOIN participants p ON p.chat_id = c.id
WHERE p.user_id = @user_id AND p.role = 'owner' AND c.type = 'group'
ORDER BY c.id
FOR UPDATE OF c;

-- name: NextOwnerCandidate :one
-- Who inherits a group when its owner leaves: admins first, then moderators, then the longest member.
SELECT user_id
FROM participants
WHERE chat_id = @chat_id AND user_id <> @leaving_user_id
ORDER BY CASE role WHEN 'admin' THEN 0 WHEN 'moderator' THEN 1 ELSE 2 END, joined_at, user_id
LIMIT 1;

-- name: ListParticipantIDs :many
SELECT user_id FROM participants WHERE chat_id = @chat_id ORDER BY user_id;

-- name: EncryptChat :one
UPDATE chats SET encrypted_since = now()
WHERE id = @id AND type = 'direct' AND encrypted_since IS NULL
RETURNING *;

-- name: EncryptGroupChat :one
UPDATE chats SET encrypted_since = now()
WHERE id = @id AND type = 'group' AND group_mode = 'group' AND encrypted_since IS NULL AND public_name IS NULL
RETURNING *;

-- name: DisableGroupEncryption :one
UPDATE chats SET encrypted_until = now()
WHERE id = @id AND type = 'group' AND encrypted_since IS NOT NULL AND encrypted_until IS NULL
RETURNING *;

-- name: IsE2EEReady :one
SELECT e2ee_ready(@user_id::bigint)::bool;

-- name: ListNotReadyMembers :many
SELECT p.user_id FROM participants p WHERE p.chat_id = @chat_id AND NOT e2ee_ready(p.user_id) ORDER BY p.user_id;

-- name: MarkHistoryPending :execrows
UPDATE participants SET history_pending = true WHERE chat_id = @chat_id AND user_id = ANY(@user_ids::bigint[]);

-- name: ClearAllHistoryPending :execrows
UPDATE participants SET history_pending = false WHERE chat_id = @chat_id AND history_pending;

-- name: ClearHistoryPending :execrows
UPDATE participants SET history_pending = false, history_done_by = @actor_id::bigint, history_done_at = now()
WHERE chat_id = @chat_id AND user_id = @user_id AND history_pending AND e2ee_ready(user_id);

-- name: ListReadyHistoryPending :many
SELECT p.user_id FROM participants p
WHERE p.chat_id = @chat_id AND p.history_pending AND e2ee_ready(p.user_id)
ORDER BY p.joined_at, p.user_id;

-- name: ListHistoryPendingChats :many
SELECT p.chat_id FROM participants p JOIN chats c ON c.id = p.chat_id
WHERE p.user_id = @user_id AND p.history_pending AND c.encrypted_since IS NOT NULL AND c.encrypted_until IS NULL
ORDER BY p.chat_id;

-- name: ListReadyManagers :many
SELECT p.user_id FROM participants p
WHERE p.chat_id = @chat_id AND p.role IN ('owner', 'admin') AND e2ee_ready(p.user_id)
ORDER BY p.user_id;

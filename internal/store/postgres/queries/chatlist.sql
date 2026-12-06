-- name: TouchChatActivity :exec
-- A new message: the chat moves to the top of its members' lists. Never moves back for an older id.
UPDATE chats
SET last_message_id = @message_id::bigint, last_activity_at = @at
WHERE id = @chat_id AND (last_message_id IS NULL OR last_message_id < @message_id::bigint);

-- name: ListChatEntries :many
-- A user's chats: pinned ones first (by pin position), then by last activity, then by id. The cursor is the
-- last entry of the previous page: (pinned, pin position, sort time, chat id).
SELECT c.*, p.role, p.last_read_message_id, p.archived_at, p.cleared_before_message_id AS my_cleared_before_message_id, p.hidden_at, p.is_request,
       pin.pinned_at, pin.position AS pin_position,
       COALESCE(pin.pinned_at, c.last_activity_at)::timestamptz AS sort_at
FROM participants p
JOIN chats c ON c.id = p.chat_id
LEFT JOIN user_chat_pins pin ON pin.user_id = p.user_id AND pin.chat_id = p.chat_id
WHERE p.user_id = @user_id
  AND (sqlc.narg(chat_type)::text IS NULL OR c.type = sqlc.narg(chat_type)::text)
  AND (sqlc.narg(archived)::bool IS NULL OR (p.archived_at IS NOT NULL) = sqlc.narg(archived)::bool)
  AND (sqlc.narg(requests)::bool IS NULL OR p.is_request = sqlc.narg(requests)::bool)
  AND (p.hidden_at IS NULL OR c.last_message_id > COALESCE(p.cleared_before_message_id, 0))
  AND (
    sqlc.narg(after_chat_id)::bigint IS NULL
    OR (pin.pinned_at IS NULL)::int > sqlc.narg(after_unpinned)::int
    OR ((pin.pinned_at IS NULL)::int = sqlc.narg(after_unpinned)::int AND (
          COALESCE(pin.position, 0) > sqlc.narg(after_position)::int
          OR (COALESCE(pin.position, 0) = sqlc.narg(after_position)::int AND (
                COALESCE(pin.pinned_at, c.last_activity_at) < sqlc.narg(after_sort_at)::timestamptz
                OR (COALESCE(pin.pinned_at, c.last_activity_at) = sqlc.narg(after_sort_at)::timestamptz AND c.id < sqlc.narg(after_chat_id)::bigint)))))
  )
ORDER BY (pin.pinned_at IS NULL), COALESCE(pin.position, 0), COALESCE(pin.pinned_at, c.last_activity_at) DESC, c.id DESC
LIMIT @max_rows;

-- name: GetChatEntry :one
SELECT c.*, p.role, p.last_read_message_id, p.archived_at, p.cleared_before_message_id AS my_cleared_before_message_id, p.hidden_at, p.is_request,
       pin.pinned_at, pin.position AS pin_position,
       COALESCE(pin.pinned_at, c.last_activity_at)::timestamptz AS sort_at
FROM participants p
JOIN chats c ON c.id = p.chat_id
LEFT JOIN user_chat_pins pin ON pin.user_id = p.user_id AND pin.chat_id = p.chat_id
WHERE p.user_id = @user_id AND p.chat_id = @chat_id;

-- name: ListOtherParticipants :many
-- The other members of the chats (the peers of direct chats), with their read markers.
SELECT chat_id, user_id, last_read_message_id, last_read_at, is_request
FROM participants
WHERE chat_id = ANY(@chat_ids::bigint[]) AND user_id <> @user_id
ORDER BY chat_id, user_id;

-- name: ListDirectPeers :many
SELECT other.chat_id, other.user_id
FROM participants mine
JOIN chats c ON c.id = mine.chat_id AND c.type = 'direct'
JOIN participants other ON other.chat_id = mine.chat_id AND other.user_id <> mine.user_id
WHERE mine.user_id = @user_id
ORDER BY other.chat_id;

-- name: CountPins :one
-- Pins of chats the user is still in (pins of chats they left do not use up the limit).
SELECT count(*) FROM user_chat_pins pin
JOIN participants p ON p.chat_id = pin.chat_id AND p.user_id = pin.user_id
WHERE pin.user_id = @user_id;

-- name: PinChat :execrows
INSERT INTO user_chat_pins (user_id, chat_id, position)
VALUES (@user_id, @chat_id, COALESCE((SELECT min(mine.position) FROM user_chat_pins mine WHERE mine.user_id = @user_id), 1) - 1)
ON CONFLICT DO NOTHING;

-- name: ListPinnedChatIDs :many
SELECT pin.chat_id FROM user_chat_pins pin
JOIN participants p ON p.chat_id = pin.chat_id AND p.user_id = pin.user_id
WHERE pin.user_id = @user_id
ORDER BY pin.position, pin.pinned_at DESC;

-- name: SetPinPosition :exec
UPDATE user_chat_pins SET position = @position WHERE user_id = @user_id AND chat_id = @chat_id;

-- name: SetChatArchived :execrows
UPDATE participants
SET archived_at = CASE WHEN @archived::bool THEN COALESCE(archived_at, now()) ELSE NULL END
WHERE chat_id = @chat_id AND user_id = @user_id;

-- name: UnpinChat :execrows
DELETE FROM user_chat_pins WHERE user_id = @user_id AND chat_id = @chat_id;

-- name: CreateDirectRequest :one
-- A pending request of the same pair is reused (the unique index allows one), so asking twice is harmless.
INSERT INTO approval_requests (type, requester_id, recipient_id, message_text, envelope, reserved_chat_id)
VALUES ('direct_message', @requester_id, @recipient_id, sqlc.narg(message_text), sqlc.narg(envelope),
        CASE WHEN @reserve::boolean THEN nextval(pg_get_serial_sequence('chats', 'id')) END)
ON CONFLICT (requester_id, recipient_id) WHERE status = 'pending' AND type = 'direct_message'
DO UPDATE SET message_text = COALESCE(approval_requests.message_text, EXCLUDED.message_text),
              envelope = COALESCE(approval_requests.envelope, EXCLUDED.envelope),
              reserved_chat_id = COALESCE(approval_requests.reserved_chat_id, EXCLUDED.reserved_chat_id)
RETURNING *, (xmax = 0) AS created;

-- name: GetApprovalRequest :one
SELECT * FROM approval_requests WHERE id = @id;

-- name: LockApprovalRequest :one
SELECT * FROM approval_requests WHERE id = @id FOR UPDATE;

-- name: ListPendingRequests :many
-- The recipient's inbox, newest first; the cursor is the last request id.
SELECT * FROM approval_requests
WHERE recipient_id = @recipient_id AND status = 'pending'
  AND (sqlc.narg(before_id)::bigint IS NULL OR id < sqlc.narg(before_id)::bigint)
ORDER BY id DESC
LIMIT @max_rows;

-- name: RespondToRequest :execrows
UPDATE approval_requests SET status = @status, responded_at = now(), envelope = NULL WHERE id = @id AND status = 'pending';

-- name: LockDirectPair :exec
-- Serializes everything that opens a direct chat of a pair or asks for one (key: the direct_key), so a
-- request cannot be made while the chat is being opened.
SELECT pg_advisory_xact_lock(hashtextextended(@direct_key::text, 0));

-- name: ListPendingDirectRequests :many
SELECT * FROM approval_requests
WHERE type = 'direct_message' AND status = 'pending'
  AND ((requester_id = @a AND recipient_id = @b) OR (requester_id = @b AND recipient_id = @a))
ORDER BY id;

-- name: LockPendingDirectRequests :many
SELECT * FROM approval_requests
WHERE type = 'direct_message' AND status = 'pending'
  AND ((requester_id = @a AND recipient_id = @b) OR (requester_id = @b AND recipient_id = @a))
ORDER BY id
FOR UPDATE;

-- name: CloseDirectRequests :exec
-- The pair has a chat now: pending direct-message requests between them, in either direction, are done.
UPDATE approval_requests
SET status = 'approved', responded_at = now(), envelope = NULL
WHERE type = 'direct_message' AND status = 'pending'
  AND ((requester_id = @a AND recipient_id = @b) OR (requester_id = @b AND recipient_id = @a));

-- name: ListEncryptedChatIDs :many
SELECT id FROM chats WHERE encrypted_since IS NOT NULL AND id > @after_id ORDER BY id LIMIT @max_rows;

-- name: ListChatIDsAfter :many
-- Every chat, in id order, for jobs that walk all of them (rebuilding the search index).
SELECT id FROM chats WHERE id > @after_id ORDER BY id LIMIT @max_rows;

-- name: ListChatIDsActiveSince :many
-- Chats with a message since the time, for the search index reconciliation.
SELECT id FROM chats WHERE last_activity_at >= @since AND id > @after_id ORDER BY id LIMIT @max_rows;

-- name: ClearedBound :one
SELECT GREATEST(COALESCE(p.cleared_before_message_id, 0), COALESCE(c.cleared_before_message_id, 0))::bigint AS bound
FROM participants p
JOIN chats c ON c.id = p.chat_id
WHERE p.chat_id = @chat_id AND p.user_id = @user_id;

-- name: ClearedBounds :many
SELECT p.chat_id, GREATEST(COALESCE(p.cleared_before_message_id, 0), COALESCE(c.cleared_before_message_id, 0))::bigint AS bound
FROM participants p
JOIN chats c ON c.id = p.chat_id
WHERE p.user_id = @user_id AND p.chat_id = ANY(@chat_ids::bigint[]);

-- name: ClearForUser :execrows
UPDATE participants
SET cleared_before_message_id = GREATEST(COALESCE(cleared_before_message_id, 0), @bound::bigint),
    hidden_at = CASE WHEN @hide::bool THEN now() ELSE NULL END
WHERE chat_id = @chat_id AND user_id = @user_id;

-- name: ClearForEveryone :exec
UPDATE chats
SET cleared_before_message_id = GREATEST(COALESCE(cleared_before_message_id, 0), @bound::bigint)
WHERE id = @chat_id;

-- name: RaiseClearedFloor :one
UPDATE chats c
SET cleared_before_message_id = f.floor
FROM (
    SELECT MIN(GREATEST(COALESCE(p.cleared_before_message_id, 0), COALESCE(ch.cleared_before_message_id, 0)))::bigint AS floor
    FROM participants p
    JOIN chats ch ON ch.id = p.chat_id
    WHERE p.chat_id = @chat_id
) f
WHERE c.id = @chat_id AND f.floor > COALESCE(c.cleared_before_message_id, 0)
RETURNING f.floor;

-- name: UnhideChat :exec
UPDATE participants SET hidden_at = NULL WHERE chat_id = @chat_id AND user_id = @user_id AND hidden_at IS NOT NULL;

-- name: MarkChatRequest :exec
UPDATE participants SET is_request = true WHERE chat_id = @chat_id AND user_id = @user_id;

-- name: AcceptChatRequest :execrows
UPDATE participants SET is_request = false WHERE chat_id = @chat_id AND user_id = @user_id AND is_request;

-- name: ListChatRequestHolders :many
SELECT user_id FROM participants WHERE chat_id = @chat_id AND is_request ORDER BY user_id;

-- name: CountChatRequests :one
SELECT count(*) FROM participants p
JOIN chats c ON c.id = p.chat_id
WHERE p.user_id = @user_id AND p.is_request
  AND (p.hidden_at IS NULL OR c.last_message_id > COALESCE(p.cleared_before_message_id, 0));

-- name: GetChatWithRequestHolders :one
SELECT sqlc.embed(c),
       (CASE WHEN c.type = 'direct'
             THEN ARRAY(SELECT p.user_id FROM participants p WHERE p.chat_id = c.id AND p.is_request ORDER BY p.user_id)
             ELSE '{}' END)::bigint[] AS request_holders
FROM chats c
WHERE c.id = @id;

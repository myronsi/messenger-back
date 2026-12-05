-- name: UpdateGroupInfo :one
-- Changes only what is given: the name, and the description when set_description (null clears it).
UPDATE chats
SET name = COALESCE(sqlc.narg(name), name),
    description = CASE WHEN @set_description::bool THEN COALESCE(sqlc.narg(description), '') ELSE description END,
    history_for_link_joins = COALESCE(sqlc.narg(history_for_link_joins)::bool, history_for_link_joins)
WHERE id = @id AND type = 'group'
RETURNING *;

-- name: CreateGroupInvite :one
-- A pending invitation of the same requester, recipient and group is reused.
INSERT INTO approval_requests (type, requester_id, recipient_id, chat_id)
VALUES ('group_invite', @requester_id, @recipient_id, @chat_id)
ON CONFLICT (requester_id, recipient_id, chat_id) WHERE status = 'pending' AND type = 'group_invite'
DO UPDATE SET created_at = approval_requests.created_at
RETURNING *, (xmax = 0) AS created;


-- name: CloseGroupInvites :execrows
-- The user is in the group now: their pending invitations to it are settled.
UPDATE approval_requests SET status = 'approved', responded_at = now()
WHERE chat_id = @chat_id AND recipient_id = @recipient_id AND type = 'group_invite' AND status = 'pending';

-- name: AddGroupRoleEvent :exec
INSERT INTO group_role_events (chat_id, actor_id, target_id, role)
VALUES (@chat_id, @actor_id, @target_id, @role);

-- name: ListGroupRoleEvents :many
SELECT id, chat_id, actor_id, target_id, role, created_at
FROM group_role_events
WHERE chat_id = @chat_id
ORDER BY id DESC
LIMIT @max_rows;

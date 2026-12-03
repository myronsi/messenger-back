-- name: StaffUpdateChannel :one
UPDATE chats SET
    public_name = CASE WHEN @clear_public_name::boolean THEN NULL ELSE public_name END,
    public_name_locked = COALESCE(sqlc.narg(public_name_locked)::boolean, public_name_locked),
    suspended_at = CASE
        WHEN sqlc.narg(suspend)::boolean IS NULL THEN suspended_at
        WHEN sqlc.narg(suspend)::boolean THEN COALESCE(suspended_at, now())
        ELSE NULL END,
    staff_sensitive = COALESCE(sqlc.narg(staff_sensitive)::boolean, staff_sensitive),
    category = CASE WHEN @clear_category::boolean THEN NULL ELSE category END,
    tags = ARRAY(SELECT t FROM unnest(tags) WITH ORDINALITY AS u (t, o) WHERE NOT t = ANY (@remove_tags::text[]) ORDER BY o)
WHERE id = @id AND group_mode = 'channel'
RETURNING *;

-- name: AddChannelStaffAction :exec
INSERT INTO channel_staff_actions (chat_id, action, reason_code, reason_text, detail, staff_ref)
VALUES (@chat_id, @action, @reason_code, @reason_text, @detail, sqlc.narg(staff_ref));

-- name: ListChannelStaffActions :many
SELECT * FROM channel_staff_actions WHERE chat_id = @chat_id ORDER BY id DESC LIMIT 100;

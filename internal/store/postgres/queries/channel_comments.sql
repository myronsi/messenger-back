-- name: AddCommentCounts :exec
INSERT INTO channel_comment_counts (chat_id, message_id, count)
SELECT @chat_id, id, 1 FROM unnest(@message_ids::bigint[]) AS id ORDER BY id
ON CONFLICT (chat_id, message_id) DO UPDATE SET count = channel_comment_counts.count + 1;

-- name: RemoveCommentCounts :exec
UPDATE channel_comment_counts SET count = count - 1
WHERE chat_id = @chat_id AND message_id = ANY(@message_ids::bigint[]) AND count > 0;

-- name: ListCommentCounts :many
SELECT message_id, count FROM channel_comment_counts
WHERE chat_id = @chat_id AND message_id = ANY(@message_ids::bigint[]);

-- name: ListPostsWithoutComments :many
SELECT message_id FROM channel_posts_without_comments
WHERE chat_id = @chat_id AND message_id = ANY(@message_ids::bigint[]);

-- name: TurnOffPostComments :exec
INSERT INTO channel_posts_without_comments (chat_id, message_id, turned_off_by)
VALUES (@chat_id, @message_id, @turned_off_by)
ON CONFLICT DO NOTHING;

-- name: TurnOnPostComments :exec
DELETE FROM channel_posts_without_comments WHERE chat_id = @chat_id AND message_id = @message_id;

-- name: SetCommentSettings :one
UPDATE chats
SET comments_enabled = COALESCE(sqlc.narg(comments_enabled)::boolean, comments_enabled),
    comment_slow_mode = COALESCE(sqlc.narg(comment_slow_mode)::integer, comment_slow_mode)
WHERE id = @id AND group_mode = 'channel'
RETURNING *;

-- name: BanCommenter :exec
INSERT INTO channel_comment_bans (chat_id, user_id, banned_by) VALUES (@chat_id, @user_id, @banned_by)
ON CONFLICT DO NOTHING;

-- name: UnbanCommenter :execrows
DELETE FROM channel_comment_bans WHERE chat_id = @chat_id AND user_id = @user_id;

-- name: IsCommentBanned :one
SELECT EXISTS (SELECT 1 FROM channel_comment_bans WHERE chat_id = @chat_id AND user_id = @user_id)::bool;

-- name: ListCommentBans :many
SELECT * FROM channel_comment_bans
WHERE chat_id = @chat_id
  AND (sqlc.narg(after_at)::timestamptz IS NULL OR (created_at, user_id) < (sqlc.narg(after_at)::timestamptz, sqlc.narg(after_user)::bigint))
ORDER BY created_at DESC, user_id DESC
LIMIT @max_rows;

-- name: SetNotifyComments :execrows
UPDATE participants SET notify_comments = @notify WHERE chat_id = @chat_id AND user_id = @user_id;

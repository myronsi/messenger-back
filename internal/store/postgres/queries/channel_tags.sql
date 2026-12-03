-- name: SetChannelTopics :one
UPDATE chats SET category = sqlc.narg(category), tags = @tags::text[]
WHERE id = @id AND group_mode = 'channel'
RETURNING *;

-- name: BlockedTags :many
SELECT tag FROM channel_tag_blocklist WHERE tag = ANY(@tags::text[]);

-- name: ListTagBlocklist :many
SELECT * FROM channel_tag_blocklist ORDER BY tag LIMIT 1000;

-- name: AddBlockedTag :exec
INSERT INTO channel_tag_blocklist (tag, staff_ref) VALUES (@tag, sqlc.narg(staff_ref))
ON CONFLICT (tag) DO UPDATE SET staff_ref = EXCLUDED.staff_ref;

-- name: RemoveBlockedTag :execrows
DELETE FROM channel_tag_blocklist WHERE tag = @tag;

-- name: StripBlockedTag :execrows
UPDATE chats SET tags = array_remove(tags, @tag::text) WHERE tags @> ARRAY[@tag::text];

-- name: SetChannelFlags :one
UPDATE chats
SET sensitive = COALESCE(sqlc.narg(sensitive)::boolean, sensitive),
    recommendable = COALESCE(sqlc.narg(recommendable)::boolean, recommendable)
WHERE id = @id AND group_mode = 'channel'
RETURNING *;

-- name: SetSignPosts :one
UPDATE chats SET sign_posts = @sign_posts WHERE id = @id AND group_mode = 'channel' RETURNING *;

-- name: AddChannelReaction :execrows
INSERT INTO channel_reactions (chat_id, message_id, user_id, emoji, created_at)
VALUES (@chat_id, @message_id, @user_id, @emoji, @created_at)
ON CONFLICT DO NOTHING;

-- name: RemoveChannelReaction :execrows
DELETE FROM channel_reactions
WHERE chat_id = @chat_id AND message_id = @message_id AND user_id = @user_id AND emoji = @emoji;

-- name: ListOwnChannelReactions :many
SELECT message_id, emoji, created_at FROM channel_reactions
WHERE chat_id = @chat_id AND user_id = @user_id AND message_id = ANY(@message_ids::bigint[])
ORDER BY message_id, created_at, emoji;

-- name: ListChannelReactionCounts :many
SELECT message_id, emoji, count FROM channel_reaction_counts
WHERE chat_id = @chat_id AND message_id = ANY(@message_ids::bigint[]) AND count > 0
ORDER BY message_id, count DESC, emoji;

-- name: AddChannelViews :exec
INSERT INTO channel_post_views (chat_id, message_id, views)
SELECT @chat_id, id, 1 FROM unnest(@message_ids::bigint[]) AS id ORDER BY id
ON CONFLICT (chat_id, message_id) DO UPDATE SET views = channel_post_views.views + 1;

-- name: ListChannelViews :many
SELECT message_id, views FROM channel_post_views
WHERE chat_id = @chat_id AND message_id = ANY(@message_ids::bigint[]);

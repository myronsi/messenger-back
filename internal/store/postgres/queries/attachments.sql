-- name: CreateAttachment :one
INSERT INTO attachments (uploader_id, chat_id, storage_key, thumbnail_key, mime_type, size, width, height, duration, waveform, purpose, kind, filename,
                         variants, placeholder, processing_state, audio_title, audio_artist, audio_album, encrypted, part, recipient_id)
VALUES (@uploader_id, @chat_id, @storage_key, @thumbnail_key, @mime_type, @size, @width, @height, @duration, @waveform, @purpose, @kind, @filename,
        @variants, sqlc.narg(placeholder), sqlc.narg(processing_state), sqlc.narg(audio_title), sqlc.narg(audio_artist), sqlc.narg(audio_album),
        @encrypted, sqlc.narg(part), sqlc.narg(recipient_id))
RETURNING *;

-- name: DeleteKeyBundlesOfUser :many
DELETE FROM attachments
WHERE purpose = 'key_bundle' AND (uploader_id = @user_id OR recipient_id = @user_id)
RETURNING storage_key;

-- name: ListExpiredKeyBundles :many
SELECT a.id FROM attachments a
WHERE a.purpose = 'key_bundle'
  AND (a.created_at < @older_than OR a.uploader_id IS NULL OR a.recipient_id IS NULL)
ORDER BY a.created_at
LIMIT @max_rows;

-- name: GetAttachment :one
SELECT * FROM attachments WHERE id = @id;

-- name: ListAttachmentsByIDs :many
SELECT * FROM attachments WHERE id = ANY(@ids::uuid[]);

-- name: ListChatAttachments :many
SELECT * FROM attachments
WHERE chat_id = @chat_id
ORDER BY created_at DESC, id DESC
LIMIT @max_rows;

-- name: DeleteAttachment :one
DELETE FROM attachments WHERE id = @id RETURNING storage_key, thumbnail_key, variants;

-- name: ListAttachmentKeysOfChats :many
-- The stored objects of the chats' v1 attachments: files, thumbnails and display copies of images.
SELECT k::text FROM (
    SELECT storage_key AS k FROM attachments WHERE chat_id = ANY(@chat_ids::bigint[])
    UNION ALL
    SELECT thumbnail_key FROM attachments WHERE chat_id = ANY(@chat_ids::bigint[]) AND thumbnail_key IS NOT NULL
    UNION ALL
    SELECT storage_key || '.display.jpg' FROM attachments WHERE chat_id = ANY(@chat_ids::bigint[]) AND width IS NOT NULL
    UNION ALL
    SELECT v.value->>'key' FROM attachments a, jsonb_each(a.variants) v WHERE a.chat_id = ANY(@chat_ids::bigint[])
) keys
ORDER BY k;

-- name: LinkAttachment :exec
INSERT INTO attachment_links (attachment_id, chat_id, message_id, drawing) VALUES (@attachment_id, @chat_id, @message_id, sqlc.narg(drawing))
ON CONFLICT (attachment_id, chat_id, message_id) DO UPDATE SET drawing = EXCLUDED.drawing;

-- name: ListMessageDrawings :many
SELECT attachment_id, message_id, drawing
FROM attachment_links
WHERE chat_id = @chat_id AND message_id = ANY(@message_ids::bigint[]) AND drawing IS NOT NULL;

-- name: UnlinkMessageAttachments :exec
DELETE FROM attachment_links WHERE chat_id = @chat_id AND message_id = @message_id;

-- name: AttachmentLinkedOutsideChat :one
SELECT EXISTS (SELECT 1 FROM attachment_links l WHERE l.attachment_id = @attachment_id AND l.chat_id <> @chat_id)::bool;

-- name: AttachmentLinksForViewer :many
SELECT l.chat_id, l.message_id
FROM attachment_links l
WHERE l.attachment_id = @attachment_id
  AND (EXISTS (SELECT 1 FROM participants p WHERE p.chat_id = l.chat_id AND p.user_id = @viewer_id)
       OR EXISTS (SELECT 1 FROM chats c WHERE c.id = l.chat_id AND c.group_mode = 'channel' AND c.public_name IS NOT NULL))
ORDER BY l.created_at DESC
LIMIT 50;

-- name: ListLinkedAttachments :many
-- Attachments of a chat by kind, newest message first, for the media lists (photos, audio); the cursor is
-- the message id of the last one.
SELECT a.*, l.message_id, l.created_at AS linked_at
FROM attachment_links l
JOIN attachments a ON a.id = l.attachment_id
WHERE l.chat_id = @chat_id AND a.kind = ANY(@kinds::text[]) AND a.part IS NULL
  AND (sqlc.narg(before)::bigint IS NULL OR l.message_id < sqlc.narg(before)::bigint)
ORDER BY l.message_id DESC
LIMIT @max_rows;

-- name: ListUnreferencedAttachments :many
-- Uploads older than the cut-off that no message, avatar or avatar history uses (v1 rows are bound by chat_id).
SELECT a.id, a.storage_key, a.thumbnail_key
FROM attachments a
WHERE a.created_at < @older_than
  AND a.chat_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM attachment_links l WHERE l.attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM users u WHERE u.avatar_attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM chats c WHERE c.avatar_attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM users u WHERE u.music_attachment_id = a.id OR u.background_attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM chats c WHERE c.background_attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM user_avatar_history h WHERE h.attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM stickers s WHERE s.attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM custom_emoji e WHERE e.attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM chat_wallpapers w WHERE w.attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM unsent_messages m WHERE m.attachment_ids @> ARRAY[a.id])
  AND NOT EXISTS (SELECT 1 FROM content_report_files f WHERE f.attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM media_jobs j WHERE j.attachment_id = a.id AND j.state = 'running')
ORDER BY a.created_at
LIMIT @max_rows;

-- name: LockAttachment :one
-- Waits for transactions that are linking the attachment (their foreign key checks share-lock the row), so
-- the reference check that follows sees their links.
SELECT id FROM attachments WHERE id = @id FOR UPDATE;

-- name: DeleteAttachmentIfUnreferenced :one
-- Deletes the row only if it is still unreferenced (a send may have linked it since it was listed). Run it
-- after LockAttachment in the same transaction.
DELETE FROM attachments a
WHERE a.id = @id
  AND NOT EXISTS (SELECT 1 FROM attachment_links l WHERE l.attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM users u WHERE u.avatar_attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM chats c WHERE c.avatar_attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM users u WHERE u.music_attachment_id = a.id OR u.background_attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM chats c WHERE c.background_attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM user_avatar_history h WHERE h.attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM stickers s WHERE s.attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM custom_emoji e WHERE e.attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM chat_wallpapers w WHERE w.attachment_id = a.id)
  AND NOT EXISTS (SELECT 1 FROM unsent_messages m WHERE m.attachment_ids @> ARRAY[a.id])
  AND NOT EXISTS (SELECT 1 FROM content_report_files f WHERE f.attachment_id = a.id)
RETURNING a.storage_key, a.thumbnail_key, a.variants;

-- name: SetUserAvatar :execrows
UPDATE users SET avatar_attachment_id = sqlc.narg(attachment_id) WHERE id = @user_id;

-- name: ClearCurrentAvatar :exec
UPDATE user_avatar_history SET is_current = FALSE WHERE user_id = @user_id AND is_current;

-- name: AddAvatarHistory :exec
INSERT INTO user_avatar_history (user_id, attachment_id, is_current) VALUES (@user_id, @attachment_id, TRUE);

-- name: ListAvatarHistory :many
SELECT h.id, h.attachment_id, h.created_at, h.is_current
FROM user_avatar_history h
WHERE h.user_id = @user_id AND h.attachment_id IS NOT NULL
  AND (sqlc.narg(before_id)::bigint IS NULL OR h.id < sqlc.narg(before_id)::bigint)
ORDER BY h.id DESC
LIMIT @max_rows;

-- name: GetAvatarHistoryEntry :one
SELECT h.id, h.attachment_id, h.created_at, h.is_current FROM user_avatar_history h WHERE h.user_id = @user_id AND h.id = @id;

-- name: DeleteAvatarHistoryEntry :one
DELETE FROM user_avatar_history WHERE user_id = @user_id AND id = @id AND attachment_id IS NOT NULL RETURNING is_current;

-- name: PromoteLatestAvatar :one
UPDATE user_avatar_history SET is_current = TRUE
WHERE id = (
  SELECT h.id FROM user_avatar_history h WHERE h.user_id = @user_id AND h.attachment_id IS NOT NULL ORDER BY h.id DESC LIMIT 1
)
RETURNING attachment_id;

-- name: SetChatAvatar :execrows
UPDATE chats SET avatar_attachment_id = sqlc.narg(attachment_id) WHERE id = @chat_id;

-- name: ChatsWithAvatar :many
SELECT id FROM chats WHERE avatar_attachment_id = @attachment_id;

-- name: UsersWithProfileMedia :many
SELECT id FROM users WHERE music_attachment_id = @attachment_id OR background_attachment_id = @attachment_id;

-- name: ChatsWithBackground :many
SELECT id FROM chats WHERE background_attachment_id = @attachment_id;

-- name: SetChatBackground :execrows
UPDATE chats
SET background_kind = sqlc.narg(kind), background_attachment_id = sqlc.narg(attachment_id),
    background_preset = sqlc.narg(preset), background_colors = sqlc.narg(colors)::text[]
WHERE id = @chat_id;

-- name: IsStickerImage :one
SELECT EXISTS (SELECT 1 FROM stickers WHERE attachment_id = @attachment_id);

-- name: UnlinkMessagesUpTo :exec
DELETE FROM attachment_links WHERE chat_id = @chat_id AND message_id <= @message_id;

-- name: MergeAttachmentVariants :one
UPDATE attachments
SET variants = variants || @variants::jsonb,
    placeholder = COALESCE(sqlc.narg(placeholder), placeholder),
    thumbnail_key = COALESCE(sqlc.narg(thumbnail_key), thumbnail_key),
    processing_state = COALESCE(sqlc.narg(processing_state), processing_state),
    audio_title = COALESCE(sqlc.narg(audio_title), audio_title),
    audio_artist = COALESCE(sqlc.narg(audio_artist), audio_artist),
    audio_album = COALESCE(sqlc.narg(audio_album), audio_album),
    size = COALESCE(sqlc.narg(size), size),
    mime_type = COALESCE(sqlc.narg(mime_type), mime_type),
    filename = COALESCE(sqlc.narg(filename), filename),
    width = COALESCE(sqlc.narg(width), width),
    height = COALESCE(sqlc.narg(height), height),
    duration = COALESCE(sqlc.narg(duration), duration)
WHERE id = @id
RETURNING *;

-- name: SetAttachmentProcessing :exec
UPDATE attachments SET processing_state = sqlc.narg(processing_state) WHERE id = @id;

-- name: ListAttachmentsForBackfill :many
SELECT * FROM attachments
WHERE kind = ANY(@kinds::text[])
  AND purpose = ANY(@purposes::text[])
  AND NOT encrypted
  AND NOT (variants ? @missing_variant::text)
  AND id > @after
ORDER BY id
LIMIT @max_rows;

-- name: AttachmentAudience :many
SELECT DISTINCT u.user_id FROM (
    SELECT a.uploader_id AS user_id FROM attachments a WHERE a.id = @attachment_id AND a.uploader_id IS NOT NULL
    UNION ALL
    SELECT p.user_id FROM attachment_links l JOIN participants p ON p.chat_id = l.chat_id WHERE l.attachment_id = @attachment_id
) u
WHERE u.user_id IS NOT NULL
LIMIT 5000;

ALTER TABLE chats
    DROP CONSTRAINT IF EXISTS chats_sign_posts_shape,
    DROP CONSTRAINT IF EXISTS chats_group_mode_shape,
    DROP COLUMN IF EXISTS sign_posts,
    DROP COLUMN IF EXISTS group_mode;

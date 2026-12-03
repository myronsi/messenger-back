ALTER TABLE chats
    DROP CONSTRAINT IF EXISTS chats_sensitive_shape,
    DROP COLUMN IF EXISTS recommendable,
    DROP COLUMN IF EXISTS sensitive;

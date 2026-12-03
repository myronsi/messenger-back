DROP TABLE IF EXISTS channel_staff_actions;
ALTER TABLE chats
    DROP CONSTRAINT IF EXISTS chats_staff_shape,
    DROP COLUMN IF EXISTS public_name_locked,
    DROP COLUMN IF EXISTS staff_sensitive,
    DROP COLUMN IF EXISTS suspended_at;

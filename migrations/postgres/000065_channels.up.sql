ALTER TABLE chats
    ADD COLUMN group_mode TEXT NOT NULL DEFAULT 'group'
        CONSTRAINT chats_group_mode_check CHECK (group_mode IN ('group', 'channel')),
    ADD COLUMN sign_posts BOOLEAN NOT NULL DEFAULT false,
    ADD CONSTRAINT chats_group_mode_shape CHECK (group_mode = 'group' OR type = 'group'),
    ADD CONSTRAINT chats_sign_posts_shape CHECK (NOT sign_posts OR group_mode = 'channel');

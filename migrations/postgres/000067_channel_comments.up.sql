ALTER TABLE chats
    ADD COLUMN comments_enabled BOOLEAN NOT NULL DEFAULT true,
    ADD COLUMN comment_slow_mode INTEGER NOT NULL DEFAULT 0
        CONSTRAINT chats_comment_slow_mode_check CHECK (comment_slow_mode IN (0, 10, 30, 60, 300, 900, 3600));

ALTER TABLE participants ADD COLUMN notify_comments BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE channel_comment_counts (
    chat_id    BIGINT NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    message_id BIGINT NOT NULL,
    count      BIGINT NOT NULL CHECK (count >= 0),
    PRIMARY KEY (chat_id, message_id)
);

CREATE TABLE channel_posts_without_comments (
    chat_id    BIGINT      NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    message_id BIGINT      NOT NULL,
    turned_off_by BIGINT   REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (chat_id, message_id)
);

CREATE TABLE channel_comment_bans (
    chat_id    BIGINT      NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    banned_by  BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (chat_id, user_id)
);

CREATE INDEX channel_comment_bans_user_idx ON channel_comment_bans (user_id);
CREATE INDEX channel_comment_bans_list_idx ON channel_comment_bans (chat_id, created_at DESC, user_id DESC);
CREATE INDEX channel_posts_without_comments_by_idx ON channel_posts_without_comments (turned_off_by);
CREATE INDEX channel_comment_bans_banned_by_idx ON channel_comment_bans (banned_by);

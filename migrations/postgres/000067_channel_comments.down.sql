DROP TABLE IF EXISTS channel_comment_bans;
DROP TABLE IF EXISTS channel_posts_without_comments;
DROP TABLE IF EXISTS channel_comment_counts;
ALTER TABLE participants DROP COLUMN IF EXISTS notify_comments;
ALTER TABLE chats
    DROP CONSTRAINT IF EXISTS chats_comment_slow_mode_check,
    DROP COLUMN IF EXISTS comment_slow_mode,
    DROP COLUMN IF EXISTS comments_enabled;

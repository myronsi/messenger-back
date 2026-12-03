DROP TABLE IF EXISTS channel_tag_blocklist;
DROP INDEX IF EXISTS chats_category_idx;
DROP INDEX IF EXISTS chats_tags_idx;
ALTER TABLE chats
    DROP CONSTRAINT IF EXISTS chats_topics_shape,
    DROP COLUMN IF EXISTS tags,
    DROP COLUMN IF EXISTS category;

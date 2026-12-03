ALTER TABLE chats
    ADD COLUMN category TEXT
        CONSTRAINT chats_category_check CHECK (category IN (
            'news', 'tech', 'science', 'education', 'business', 'finance', 'gaming', 'music', 'movies_tv',
            'art_design', 'books', 'sports', 'health_fitness', 'food', 'travel', 'other')),
    ADD COLUMN tags TEXT[] NOT NULL DEFAULT '{}'
        CONSTRAINT chats_tags_check CHECK (cardinality(tags) <= 5),
    ADD CONSTRAINT chats_topics_shape CHECK ((category IS NULL AND cardinality(tags) = 0) OR group_mode = 'channel');

CREATE INDEX chats_tags_idx ON chats USING GIN (tags) WHERE public_name IS NOT NULL;
CREATE INDEX chats_category_idx ON chats (category, id) WHERE public_name IS NOT NULL AND category IS NOT NULL;

CREATE TABLE channel_tag_blocklist (
    tag        TEXT        PRIMARY KEY CHECK (char_length(tag) BETWEEN 1 AND 24),
    staff_ref  TEXT        CHECK (staff_ref IS NULL OR char_length(staff_ref) <= 64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

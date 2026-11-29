CREATE TABLE channel_reactions (
    chat_id    BIGINT      NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    message_id BIGINT      NOT NULL,
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    emoji      TEXT        NOT NULL CHECK (char_length(emoji) BETWEEN 1 AND 32),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (chat_id, message_id, user_id, emoji)
);

CREATE INDEX channel_reactions_user_idx ON channel_reactions (user_id);

CREATE TABLE channel_reaction_counts (
    chat_id    BIGINT  NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    message_id BIGINT  NOT NULL,
    emoji      TEXT    NOT NULL,
    count      INTEGER NOT NULL CHECK (count >= 0),
    PRIMARY KEY (chat_id, message_id, emoji)
);

CREATE TABLE channel_post_views (
    chat_id    BIGINT NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    message_id BIGINT NOT NULL,
    views      BIGINT NOT NULL CHECK (views >= 0),
    PRIMARY KEY (chat_id, message_id)
);

CREATE FUNCTION channel_reactions_count() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO channel_reaction_counts (chat_id, message_id, emoji, count)
        VALUES (NEW.chat_id, NEW.message_id, NEW.emoji, 1)
        ON CONFLICT (chat_id, message_id, emoji) DO UPDATE SET count = channel_reaction_counts.count + 1;
        RETURN NEW;
    END IF;
    UPDATE channel_reaction_counts SET count = count - 1
    WHERE chat_id = OLD.chat_id AND message_id = OLD.message_id AND emoji = OLD.emoji AND count > 0;
    RETURN OLD;
END
$$;

CREATE TRIGGER channel_reactions_count AFTER INSERT OR DELETE ON channel_reactions
    FOR EACH ROW EXECUTE FUNCTION channel_reactions_count();

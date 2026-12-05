CREATE TABLE IF NOT EXISTS message_reaction_envelopes (
    chat_id     bigint,
    message_id  bigint,
    user_id     bigint,
    reaction_id bigint,
    envelope    text,
    created_at  timestamp,
    PRIMARY KEY ((chat_id, message_id), user_id, reaction_id)
);

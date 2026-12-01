CREATE TABLE IF NOT EXISTS thread_messages (
    chat_id                    bigint,
    lane_id                    bigint,
    bucket                     int,
    message_id                 bigint,
    thread_root_id             bigint,
    parent_id                  bigint,
    sender_id                  bigint,
    type                       text,
    content                    text,
    attachment_id              uuid,
    reply_to                   bigint,
    forwarded_from_message_id  bigint,
    forwarded_from_sender_id   bigint,
    forwarded_from_sender_name text,
    edited_at                  timestamp,
    deleted                    boolean,
    created_at                 timestamp,
    album_ids                  frozen<list<uuid>>,
    sticker_id                 bigint,
    mentions                   set<bigint>,
    mentions_all               boolean,
    import_id                  bigint,
    import_sender              text,
    original_at                timestamp,
    payload                    text,
    removed_by_moderation      boolean,
    moderation_reason_code     text,
    moderation_reason_text     text,
    PRIMARY KEY ((chat_id, lane_id, bucket), message_id)
) WITH CLUSTERING ORDER BY (message_id DESC);

CREATE TABLE IF NOT EXISTS thread_buckets (
    chat_id bigint,
    lane_id bigint,
    bucket  int,
    PRIMARY KEY ((chat_id, lane_id), bucket)
) WITH CLUSTERING ORDER BY (bucket DESC);

CREATE TABLE IF NOT EXISTS chat_threads (
    chat_id bigint,
    root_id bigint,
    PRIMARY KEY (chat_id, root_id)
);

CREATE TABLE IF NOT EXISTS thread_lanes (
    chat_id bigint,
    root_id bigint,
    lane_id bigint,
    PRIMARY KEY ((chat_id, root_id), lane_id)
);

ALTER TABLE message_locations ADD lane_id bigint;
ALTER TABLE message_locations ADD root_id bigint;

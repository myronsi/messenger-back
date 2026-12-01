ALTER TABLE message_locations DROP root_id;
ALTER TABLE message_locations DROP lane_id;
DROP TABLE IF EXISTS thread_lanes;
DROP TABLE IF EXISTS chat_threads;
DROP TABLE IF EXISTS thread_buckets;
DROP TABLE IF EXISTS thread_messages;

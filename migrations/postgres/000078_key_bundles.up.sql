ALTER TABLE attachments
    ADD COLUMN recipient_id BIGINT REFERENCES users (id) ON DELETE SET NULL,
    DROP CONSTRAINT attachments_purpose_check,
    ADD CONSTRAINT attachments_purpose_check
        CHECK (purpose IN ('message', 'avatar', 'sticker', 'profile_music', 'profile_background', 'emoji', 'chat_wallpaper', 'key_bundle')),
    DROP CONSTRAINT attachments_encrypted_message,
    ADD CONSTRAINT attachments_encrypted_message CHECK (NOT encrypted OR purpose IN ('message', 'key_bundle')),
    ADD CONSTRAINT attachments_key_bundle CHECK (purpose <> 'key_bundle' OR (encrypted AND part IS NULL AND chat_id IS NOT NULL)),
    ADD CONSTRAINT attachments_recipient_bundle CHECK (recipient_id IS NULL OR purpose = 'key_bundle');

CREATE INDEX attachments_recipient_idx ON attachments (recipient_id) WHERE recipient_id IS NOT NULL;
CREATE INDEX attachments_key_bundle_idx ON attachments (created_at) WHERE purpose = 'key_bundle';

ALTER TABLE upload_sessions
    ADD COLUMN chat_id      BIGINT,
    ADD COLUMN recipient_id BIGINT;

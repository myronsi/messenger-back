DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM attachments WHERE purpose = 'key_bundle') OR EXISTS (SELECT 1 FROM upload_sessions WHERE purpose = 'key_bundle') THEN
        RAISE EXCEPTION 'key bundles exist; 000078 cannot be rolled back while they are stored';
    END IF;
END $$;

ALTER TABLE upload_sessions
    DROP COLUMN recipient_id,
    DROP COLUMN chat_id;

DROP INDEX attachments_key_bundle_idx;
DROP INDEX attachments_recipient_idx;

ALTER TABLE attachments
    DROP CONSTRAINT attachments_recipient_bundle,
    DROP CONSTRAINT attachments_key_bundle,
    DROP CONSTRAINT attachments_encrypted_message,
    ADD CONSTRAINT attachments_encrypted_message CHECK (NOT encrypted OR purpose = 'message'),
    DROP CONSTRAINT attachments_purpose_check,
    ADD CONSTRAINT attachments_purpose_check
        CHECK (purpose IN ('message', 'avatar', 'sticker', 'profile_music', 'profile_background', 'emoji', 'chat_wallpaper')),
    DROP COLUMN recipient_id;

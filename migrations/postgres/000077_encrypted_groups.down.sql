DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM chats WHERE encrypted_since IS NOT NULL AND type <> 'direct') THEN
        RAISE EXCEPTION 'encrypted groups exist; 000077 cannot be rolled back without losing which groups are encrypted';
    END IF;
END $$;

DROP INDEX participants_history_pending_idx;

DROP FUNCTION e2ee_ready(BIGINT);

ALTER TABLE participants
    DROP COLUMN history_pending;

ALTER TABLE chats
    DROP CONSTRAINT chats_encrypted_private,
    DROP CONSTRAINT chats_encrypted_until,
    DROP CONSTRAINT chats_encrypted_kind,
    DROP COLUMN history_for_link_joins,
    DROP COLUMN encrypted_until,
    ADD CONSTRAINT chats_encrypted_direct CHECK (encrypted_since IS NULL OR type = 'direct');

CREATE FUNCTION e2ee_ready(uid BIGINT) RETURNS BOOLEAN LANGUAGE sql STABLE AS $$
    SELECT EXISTS (SELECT 1 FROM e2ee_cross_signing_keys k WHERE k.user_id = uid AND k.usage = 'master')
       AND EXISTS (SELECT 1 FROM e2ee_backup_versions b WHERE b.user_id = uid AND b.deleted_at IS NULL)
$$;

ALTER TABLE chats
    DROP CONSTRAINT chats_encrypted_direct,
    ADD COLUMN encrypted_until TIMESTAMPTZ,
    ADD COLUMN history_for_link_joins BOOLEAN NOT NULL DEFAULT false,
    ADD CONSTRAINT chats_encrypted_kind CHECK (encrypted_since IS NULL OR type = 'direct' OR (type = 'group' AND group_mode = 'group')),
    ADD CONSTRAINT chats_encrypted_until CHECK (encrypted_until IS NULL OR (type = 'group' AND encrypted_since IS NOT NULL AND encrypted_until >= encrypted_since)),
    ADD CONSTRAINT chats_encrypted_private CHECK (public_name IS NULL OR encrypted_since IS NULL OR encrypted_until IS NOT NULL);

ALTER TABLE participants
    ADD COLUMN history_pending BOOLEAN NOT NULL DEFAULT false;

CREATE INDEX participants_history_pending_idx ON participants (user_id) WHERE history_pending;

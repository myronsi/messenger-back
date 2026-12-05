ALTER TABLE chats
    ADD COLUMN encrypted_since TIMESTAMPTZ,
    ADD CONSTRAINT chats_encrypted_direct CHECK (encrypted_since IS NULL OR type = 'direct');

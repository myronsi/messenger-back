ALTER TABLE chats
    DROP CONSTRAINT chats_encrypted_direct,
    DROP COLUMN encrypted_since;

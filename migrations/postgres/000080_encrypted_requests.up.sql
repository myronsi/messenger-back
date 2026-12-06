ALTER TABLE approval_requests
    ADD COLUMN reserved_chat_id BIGINT UNIQUE,
    ADD COLUMN envelope TEXT,
    ADD CONSTRAINT approval_requests_envelope_shape CHECK (
        envelope IS NULL OR (type = 'direct_message' AND reserved_chat_id IS NOT NULL)
    ),
    ADD CONSTRAINT approval_requests_reserved_shape CHECK (
        reserved_chat_id IS NULL OR type = 'direct_message'
    );

ALTER TABLE chat_imports ADD COLUMN encrypted BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE chat_import_senders ALTER COLUMN name DROP NOT NULL;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM approval_requests WHERE status = 'pending' AND reserved_chat_id IS NOT NULL)
        OR EXISTS (SELECT 1 FROM chat_imports WHERE encrypted) THEN
        RAISE EXCEPTION 'encrypted requests or imports exist; 000080 cannot be rolled back while they are stored';
    END IF;
END $$;

ALTER TABLE chat_import_senders ALTER COLUMN name SET NOT NULL;

ALTER TABLE chat_imports DROP COLUMN encrypted;

ALTER TABLE approval_requests
    DROP CONSTRAINT approval_requests_reserved_shape,
    DROP CONSTRAINT approval_requests_envelope_shape,
    DROP COLUMN envelope,
    DROP COLUMN reserved_chat_id;

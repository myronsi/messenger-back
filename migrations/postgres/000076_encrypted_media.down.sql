DROP TABLE content_report_files;

ALTER TABLE upload_sessions
    DROP COLUMN part,
    DROP COLUMN encrypted;

UPDATE attachments SET filename = 'file' WHERE char_length(filename) = 0;

ALTER TABLE attachments
    DROP CONSTRAINT attachments_filename_check,
    ADD CONSTRAINT attachments_filename_check CHECK (char_length(filename) BETWEEN 1 AND 255),
    DROP CONSTRAINT attachments_encrypted_message,
    DROP CONSTRAINT attachments_encrypted_part,
    DROP COLUMN part,
    DROP COLUMN encrypted;

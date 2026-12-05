DROP TABLE content_report_files;

ALTER TABLE upload_sessions
    DROP COLUMN part,
    DROP COLUMN encrypted;

ALTER TABLE attachments
    DROP CONSTRAINT attachments_encrypted_message,
    DROP CONSTRAINT attachments_encrypted_part,
    DROP COLUMN part,
    DROP COLUMN encrypted;

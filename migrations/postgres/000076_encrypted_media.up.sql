ALTER TABLE attachments
    ADD COLUMN encrypted BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN part      TEXT,
    ADD CONSTRAINT attachments_encrypted_part CHECK (part IS NULL OR (encrypted AND part IN ('thumbnail', 'display'))),
    ADD CONSTRAINT attachments_encrypted_message CHECK (NOT encrypted OR purpose = 'message'),
    DROP CONSTRAINT attachments_filename_check,
    ADD CONSTRAINT attachments_filename_check CHECK (char_length(filename) <= 255 AND (encrypted OR char_length(filename) >= 1));

ALTER TABLE upload_sessions
    ADD COLUMN encrypted BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN part      TEXT CHECK (part IS NULL OR part IN ('thumbnail', 'display'));

CREATE TABLE content_report_files (
    report_id     BIGINT       NOT NULL REFERENCES content_reports (id) ON DELETE CASCADE,
    n             SMALLINT     NOT NULL CHECK (n BETWEEN 0 AND 9),
    attachment_id UUID         NOT NULL REFERENCES attachments (id) ON DELETE CASCADE,
    kind          TEXT         NOT NULL,
    filename      TEXT         NOT NULL CHECK (char_length(filename) <= 255),
    content_type  TEXT         NOT NULL,
    key_id        TEXT         NOT NULL,
    wrapped_key   BYTEA        NOT NULL,
    sha256        BYTEA        NOT NULL CHECK (octet_length(sha256) = 32),
    state         TEXT         NOT NULL DEFAULT 'checking' CHECK (state IN ('checking', 'verified', 'failed')),
    checked_at    TIMESTAMPTZ,
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT now(),
    PRIMARY KEY (report_id, n)
);

CREATE INDEX content_report_files_attachment_idx ON content_report_files (attachment_id);
CREATE INDEX content_report_files_checking_idx ON content_report_files (created_at) WHERE state = 'checking';

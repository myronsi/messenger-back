CREATE TABLE e2ee_to_device (
    session_id        UUID        NOT NULL REFERENCES e2ee_devices (session_id) ON DELETE CASCADE,
    seq               BIGINT      NOT NULL,
    sender_user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    sender_session_id UUID        NOT NULL,
    event_type        TEXT        NOT NULL CHECK (length(event_type) BETWEEN 1 AND 255),
    content           JSONB       NOT NULL,
    size_bytes        INTEGER     NOT NULL CHECK (size_bytes > 0),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (session_id, seq)
);

CREATE INDEX e2ee_to_device_sender_pair_idx ON e2ee_to_device (session_id, sender_user_id);
CREATE INDEX e2ee_to_device_created_idx ON e2ee_to_device (created_at);
CREATE INDEX e2ee_to_device_sender_idx ON e2ee_to_device (sender_user_id);

CREATE TABLE e2ee_to_device_txns (
    sender_session_id UUID        NOT NULL REFERENCES user_sessions (id) ON DELETE CASCADE,
    txn_id            TEXT        NOT NULL CHECK (length(txn_id) BETWEEN 1 AND 255),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (sender_session_id, txn_id)
);

CREATE INDEX e2ee_to_device_txns_created_idx ON e2ee_to_device_txns (created_at);

CREATE TABLE e2ee_account_data (
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    data_type  TEXT        NOT NULL CHECK (length(data_type) BETWEEN 1 AND 255),
    content    JSONB       NOT NULL,
    size_bytes INTEGER     NOT NULL CHECK (size_bytes > 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, data_type)
);

CREATE TABLE e2ee_backup_versions (
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    version    BIGINT      NOT NULL CHECK (version > 0),
    algorithm  TEXT        NOT NULL CHECK (length(algorithm) BETWEEN 1 AND 255),
    auth_data  JSONB       NOT NULL,
    etag       BIGINT      NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ,
    PRIMARY KEY (user_id, version)
);

CREATE UNIQUE INDEX e2ee_backup_versions_current_idx ON e2ee_backup_versions (user_id) WHERE deleted_at IS NULL;

CREATE TABLE e2ee_backup_keys (
    user_id             BIGINT      NOT NULL,
    version             BIGINT      NOT NULL,
    room_id             TEXT        NOT NULL CHECK (length(room_id) BETWEEN 1 AND 255),
    megolm_session_id   TEXT        NOT NULL CHECK (length(megolm_session_id) BETWEEN 1 AND 255),
    first_message_index INTEGER     NOT NULL CHECK (first_message_index >= 0),
    forwarded_count     INTEGER     NOT NULL CHECK (forwarded_count >= 0),
    is_verified         BOOLEAN     NOT NULL,
    session_data        JSONB       NOT NULL,
    size_bytes          INTEGER     NOT NULL CHECK (size_bytes > 0),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, version, room_id, megolm_session_id),
    FOREIGN KEY (user_id, version) REFERENCES e2ee_backup_versions (user_id, version) ON DELETE CASCADE
);

CREATE TABLE e2ee_devices (
    session_id  UUID        PRIMARY KEY REFERENCES user_sessions (id) ON DELETE CASCADE,
    user_id     BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    device_keys JSONB       NOT NULL,
    to_device_seq BIGINT    NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX e2ee_devices_user_idx ON e2ee_devices (user_id);

CREATE TABLE e2ee_one_time_keys (
    session_id UUID        NOT NULL REFERENCES e2ee_devices (session_id) ON DELETE CASCADE,
    key_id     TEXT        NOT NULL CHECK (length(key_id) BETWEEN 3 AND 128),
    algorithm  TEXT        NOT NULL CHECK (length(algorithm) BETWEEN 1 AND 64),
    key_json   JSONB       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (session_id, key_id)
);

CREATE INDEX e2ee_one_time_keys_claim_idx ON e2ee_one_time_keys (session_id, algorithm, created_at);

CREATE TABLE e2ee_fallback_keys (
    session_id UUID        NOT NULL REFERENCES e2ee_devices (session_id) ON DELETE CASCADE,
    algorithm  TEXT        NOT NULL CHECK (length(algorithm) BETWEEN 1 AND 64),
    key_id     TEXT        NOT NULL CHECK (length(key_id) BETWEEN 3 AND 128),
    key_json   JSONB       NOT NULL,
    used       BOOLEAN     NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (session_id, algorithm)
);

CREATE TABLE e2ee_cross_signing_keys (
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    usage      TEXT        NOT NULL CHECK (usage IN ('master', 'self_signing', 'user_signing')),
    public_key TEXT        NOT NULL CHECK (length(public_key) BETWEEN 1 AND 128),
    key_json   JSONB       NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, usage)
);

CREATE TABLE e2ee_signatures (
    target_user_id BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    target_key_id  TEXT        NOT NULL CHECK (length(target_key_id) BETWEEN 1 AND 128),
    signer_user_id BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    signing_key_id TEXT        NOT NULL CHECK (length(signing_key_id) BETWEEN 1 AND 160),
    signature      TEXT        NOT NULL CHECK (length(signature) BETWEEN 1 AND 256),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (target_user_id, target_key_id, signer_user_id, signing_key_id)
);

CREATE INDEX e2ee_signatures_signer_idx ON e2ee_signatures (signer_user_id);

CREATE TABLE e2ee_device_list_stream (
    singleton   BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
    position    BIGINT  NOT NULL DEFAULT 0,
    purged_upto BIGINT  NOT NULL DEFAULT 0
);

INSERT INTO e2ee_device_list_stream DEFAULT VALUES;

CREATE TABLE e2ee_device_list_changes (
    position   BIGINT      PRIMARY KEY,
    user_id    BIGINT      NOT NULL,
    only_for   BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX e2ee_device_list_changes_user_idx ON e2ee_device_list_changes (user_id, position) WHERE only_for IS NULL;
CREATE INDEX e2ee_device_list_changes_only_for_idx ON e2ee_device_list_changes (only_for, position) WHERE only_for IS NOT NULL;
CREATE INDEX e2ee_device_list_changes_created_idx ON e2ee_device_list_changes (created_at);

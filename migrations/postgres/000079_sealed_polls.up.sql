ALTER TABLE polls
    ADD COLUMN encrypted  BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN reveal_key TEXT,
    ALTER COLUMN question DROP NOT NULL,
    ALTER COLUMN options DROP NOT NULL,
    ADD CONSTRAINT polls_sealed_shape CHECK (
        CASE WHEN encrypted
            THEN question IS NULL AND options IS NULL AND correct_option IS NULL AND explanation IS NULL
                 AND NOT multiple_answers AND (reveal_key IS NULL OR reveal_key ~ '^[A-Za-z0-9_-]{43}$')
            ELSE question IS NOT NULL AND options IS NOT NULL AND reveal_key IS NULL
        END
    );

CREATE TABLE poll_sealed_votes (
    message_id BIGINT      NOT NULL REFERENCES polls (message_id) ON DELETE CASCADE,
    voter_id   BIGINT      NOT NULL,
    slot       BYTEA       NOT NULL CHECK (length(slot) = 16),
    ciphertext TEXT,
    version    INTEGER     NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (message_id, voter_id)
);

CREATE INDEX poll_sealed_votes_version_idx ON poll_sealed_votes (message_id, version);

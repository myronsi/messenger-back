DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM polls WHERE encrypted) THEN
        RAISE EXCEPTION 'sealed polls exist; 000079 cannot be rolled back while they are stored';
    END IF;
END $$;

DROP TABLE poll_sealed_votes;

ALTER TABLE polls
    DROP CONSTRAINT polls_sealed_shape,
    ALTER COLUMN options SET NOT NULL,
    ALTER COLUMN question SET NOT NULL,
    DROP COLUMN reveal_key,
    DROP COLUMN encrypted;

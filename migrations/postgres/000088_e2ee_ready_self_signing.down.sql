ALTER TABLE participants
    DROP COLUMN history_done_at,
    DROP COLUMN history_done_by;

CREATE OR REPLACE FUNCTION e2ee_ready(uid BIGINT) RETURNS BOOLEAN LANGUAGE sql STABLE AS $$
    SELECT EXISTS (SELECT 1 FROM e2ee_cross_signing_keys k WHERE k.user_id = uid AND k.usage = 'master')
       AND EXISTS (SELECT 1 FROM e2ee_backup_versions b WHERE b.user_id = uid AND b.deleted_at IS NULL)
$$;

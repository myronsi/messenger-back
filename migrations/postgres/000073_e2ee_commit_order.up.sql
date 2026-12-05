ALTER TABLE e2ee_devices ADD COLUMN to_device_seq BIGINT NOT NULL DEFAULT 0;

CREATE TABLE e2ee_device_list_stream (
    singleton   BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
    position    BIGINT  NOT NULL DEFAULT 0,
    purged_upto BIGINT  NOT NULL DEFAULT 0
);

INSERT INTO e2ee_device_list_stream (position)
SELECT COALESCE(max(position), 0) FROM e2ee_device_list_changes;

ALTER TABLE e2ee_device_list_changes ALTER COLUMN position DROP DEFAULT;
DROP SEQUENCE IF EXISTS e2ee_device_list_changes_position_seq;
ALTER TABLE e2ee_device_list_changes DROP CONSTRAINT IF EXISTS e2ee_device_list_changes_user_id_fkey;
ALTER TABLE e2ee_device_list_changes ADD COLUMN only_for BIGINT;
DROP INDEX IF EXISTS e2ee_device_list_changes_user_idx;
CREATE INDEX e2ee_device_list_changes_user_idx ON e2ee_device_list_changes (user_id, position) WHERE only_for IS NULL;
CREATE INDEX e2ee_device_list_changes_only_for_idx ON e2ee_device_list_changes (only_for, position) WHERE only_for IS NOT NULL;

ALTER TABLE e2ee_to_device ADD COLUMN seq BIGINT;
UPDATE e2ee_to_device t SET seq = n.seq
FROM (
    SELECT position, row_number() OVER (PARTITION BY session_id ORDER BY position) AS seq
    FROM e2ee_to_device
) n
WHERE n.position = t.position;
UPDATE e2ee_devices d SET to_device_seq = m.seq
FROM (SELECT session_id, max(seq) AS seq FROM e2ee_to_device GROUP BY session_id) m
WHERE m.session_id = d.session_id;
ALTER TABLE e2ee_to_device ALTER COLUMN seq SET NOT NULL;
ALTER TABLE e2ee_to_device DROP COLUMN position;
ALTER TABLE e2ee_to_device ADD PRIMARY KEY (session_id, seq);
CREATE INDEX e2ee_to_device_sender_pair_idx ON e2ee_to_device (session_id, sender_user_id);

ALTER TABLE e2ee_backup_keys ADD COLUMN user_id BIGINT;
UPDATE e2ee_backup_keys k SET user_id = v.user_id FROM e2ee_backup_versions v WHERE v.version = k.version;
ALTER TABLE e2ee_backup_keys ALTER COLUMN user_id SET NOT NULL;
ALTER TABLE e2ee_backup_keys DROP CONSTRAINT e2ee_backup_keys_version_fkey;
ALTER TABLE e2ee_backup_keys DROP CONSTRAINT e2ee_backup_keys_pkey;

ALTER TABLE e2ee_backup_versions ALTER COLUMN version DROP DEFAULT;
DROP SEQUENCE IF EXISTS e2ee_backup_versions_version_seq;
ALTER TABLE e2ee_backup_versions DROP CONSTRAINT e2ee_backup_versions_pkey;
ALTER TABLE e2ee_backup_versions ADD PRIMARY KEY (user_id, version);
ALTER TABLE e2ee_backup_versions ADD CONSTRAINT e2ee_backup_versions_version_check CHECK (version > 0);
DROP INDEX IF EXISTS e2ee_backup_versions_user_idx;

ALTER TABLE e2ee_backup_keys ADD PRIMARY KEY (user_id, version, room_id, megolm_session_id);
ALTER TABLE e2ee_backup_keys ADD CONSTRAINT e2ee_backup_keys_user_id_version_fkey
    FOREIGN KEY (user_id, version) REFERENCES e2ee_backup_versions (user_id, version) ON DELETE CASCADE;

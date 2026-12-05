ALTER TABLE e2ee_backup_keys DROP CONSTRAINT e2ee_backup_keys_user_id_version_fkey;
ALTER TABLE e2ee_backup_keys DROP CONSTRAINT e2ee_backup_keys_pkey;

DELETE FROM e2ee_backup_versions v
WHERE EXISTS (
    SELECT 1 FROM e2ee_backup_versions o
    WHERE o.version = v.version AND o.user_id < v.user_id
);
DELETE FROM e2ee_backup_keys k
WHERE NOT EXISTS (
    SELECT 1 FROM e2ee_backup_versions v WHERE v.user_id = k.user_id AND v.version = k.version
);

ALTER TABLE e2ee_backup_versions DROP CONSTRAINT e2ee_backup_versions_version_check;
ALTER TABLE e2ee_backup_versions DROP CONSTRAINT e2ee_backup_versions_pkey;
ALTER TABLE e2ee_backup_versions ADD PRIMARY KEY (version);
CREATE SEQUENCE e2ee_backup_versions_version_seq OWNED BY e2ee_backup_versions.version;
SELECT setval('e2ee_backup_versions_version_seq', COALESCE((SELECT max(version) FROM e2ee_backup_versions), 0) + 1, false);
ALTER TABLE e2ee_backup_versions ALTER COLUMN version SET DEFAULT nextval('e2ee_backup_versions_version_seq');
CREATE INDEX e2ee_backup_versions_user_idx ON e2ee_backup_versions (user_id);

ALTER TABLE e2ee_backup_keys DROP COLUMN user_id;
ALTER TABLE e2ee_backup_keys ADD PRIMARY KEY (version, room_id, megolm_session_id);
ALTER TABLE e2ee_backup_keys ADD CONSTRAINT e2ee_backup_keys_version_fkey
    FOREIGN KEY (version) REFERENCES e2ee_backup_versions (version) ON DELETE CASCADE;

DROP INDEX IF EXISTS e2ee_to_device_sender_pair_idx;
ALTER TABLE e2ee_to_device DROP CONSTRAINT e2ee_to_device_pkey;
ALTER TABLE e2ee_to_device ADD COLUMN position BIGSERIAL PRIMARY KEY;
ALTER TABLE e2ee_to_device DROP COLUMN seq;
CREATE INDEX e2ee_to_device_session_idx ON e2ee_to_device (session_id, position);

DROP INDEX IF EXISTS e2ee_device_list_changes_only_for_idx;
DROP INDEX IF EXISTS e2ee_device_list_changes_user_idx;
DELETE FROM e2ee_device_list_changes WHERE only_for IS NOT NULL OR user_id NOT IN (SELECT id FROM users);
ALTER TABLE e2ee_device_list_changes DROP COLUMN only_for;
ALTER TABLE e2ee_device_list_changes ADD CONSTRAINT e2ee_device_list_changes_user_id_fkey
    FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE;
CREATE INDEX e2ee_device_list_changes_user_idx ON e2ee_device_list_changes (user_id, position);
CREATE SEQUENCE e2ee_device_list_changes_position_seq OWNED BY e2ee_device_list_changes.position;
SELECT setval('e2ee_device_list_changes_position_seq', COALESCE((SELECT max(position) FROM e2ee_device_list_changes), 0) + 1, false);
ALTER TABLE e2ee_device_list_changes ALTER COLUMN position SET DEFAULT nextval('e2ee_device_list_changes_position_seq');

DROP TABLE IF EXISTS e2ee_device_list_stream;

ALTER TABLE e2ee_devices DROP COLUMN to_device_seq;

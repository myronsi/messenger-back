DROP TRIGGER IF EXISTS e2ee_to_device_removed ON e2ee_to_device;
DROP TRIGGER IF EXISTS e2ee_to_device_added ON e2ee_to_device;
DROP FUNCTION IF EXISTS e2ee_inbox_removed();
DROP FUNCTION IF EXISTS e2ee_inbox_added();
ALTER TABLE e2ee_devices DROP COLUMN IF EXISTS to_device_bytes, DROP COLUMN IF EXISTS to_device_entries;

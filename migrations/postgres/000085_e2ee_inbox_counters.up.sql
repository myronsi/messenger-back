ALTER TABLE e2ee_devices
    ADD COLUMN to_device_entries INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN to_device_bytes   BIGINT  NOT NULL DEFAULT 0;

CREATE FUNCTION e2ee_inbox_added() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM e2ee_devices d
    WHERE d.session_id IN (SELECT DISTINCT n.session_id FROM added n)
    ORDER BY d.session_id FOR UPDATE;
    UPDATE e2ee_devices d
    SET to_device_seq     = GREATEST(d.to_device_seq, g.top),
        to_device_entries = d.to_device_entries + g.entries,
        to_device_bytes   = d.to_device_bytes + g.bytes
    FROM (SELECT session_id, max(seq) AS top, count(*)::INTEGER AS entries, sum(size_bytes)::BIGINT AS bytes
          FROM added GROUP BY session_id) g
    WHERE d.session_id = g.session_id;
    RETURN NULL;
END;
$$;

CREATE FUNCTION e2ee_inbox_removed() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM e2ee_devices d
    WHERE d.session_id IN (SELECT DISTINCT o.session_id FROM removed o)
    ORDER BY d.session_id FOR UPDATE;
    UPDATE e2ee_devices d
    SET to_device_entries = GREATEST(d.to_device_entries - g.entries, 0),
        to_device_bytes   = GREATEST(d.to_device_bytes - g.bytes, 0)
    FROM (SELECT session_id, count(*)::INTEGER AS entries, sum(size_bytes)::BIGINT AS bytes
          FROM removed GROUP BY session_id) g
    WHERE d.session_id = g.session_id;
    RETURN NULL;
END;
$$;

LOCK TABLE e2ee_to_device IN SHARE MODE;

UPDATE e2ee_devices d
SET to_device_entries = u.entries, to_device_bytes = u.bytes
FROM (SELECT session_id, count(*)::INTEGER AS entries, sum(size_bytes)::BIGINT AS bytes
      FROM e2ee_to_device GROUP BY session_id) u
WHERE d.session_id = u.session_id;

CREATE TRIGGER e2ee_to_device_added AFTER INSERT ON e2ee_to_device
    REFERENCING NEW TABLE AS added
    FOR EACH STATEMENT EXECUTE FUNCTION e2ee_inbox_added();

CREATE TRIGGER e2ee_to_device_removed AFTER DELETE ON e2ee_to_device
    REFERENCING OLD TABLE AS removed
    FOR EACH STATEMENT EXECUTE FUNCTION e2ee_inbox_removed();

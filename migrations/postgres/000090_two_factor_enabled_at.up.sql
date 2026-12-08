ALTER TABLE user_security_settings ADD COLUMN two_factor_enabled_at TIMESTAMPTZ;

UPDATE user_security_settings s
SET two_factor_enabled_at = COALESCE(
    (SELECT max(e.created_at) FROM user_security_events e WHERE e.user_id = s.user_id AND e.event_type = '2fa_enabled'),
    (SELECT u.created_at FROM users u WHERE u.id = s.user_id))
WHERE s.two_factor_enabled;

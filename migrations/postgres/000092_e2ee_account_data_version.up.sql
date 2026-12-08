ALTER TABLE e2ee_account_data ADD COLUMN version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0);

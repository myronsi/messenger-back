ALTER TABLE chats
    ADD COLUMN sensitive BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN recommendable BOOLEAN NOT NULL DEFAULT true,
    ADD CONSTRAINT chats_sensitive_shape CHECK (NOT sensitive OR group_mode = 'channel');

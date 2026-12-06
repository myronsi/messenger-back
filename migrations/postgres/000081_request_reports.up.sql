ALTER TABLE content_reports DROP CONSTRAINT content_reports_kind_check;
ALTER TABLE content_reports ADD CONSTRAINT content_reports_kind_check
    CHECK (kind IN ('message', 'group', 'request'));
ALTER TABLE content_reports ADD CONSTRAINT content_reports_request_shape
    CHECK (kind <> 'request' OR chat_id = 0);

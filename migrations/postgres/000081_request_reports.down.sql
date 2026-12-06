DELETE FROM content_reports WHERE kind = 'request';
ALTER TABLE content_reports DROP CONSTRAINT IF EXISTS content_reports_request_shape;
ALTER TABLE content_reports DROP CONSTRAINT content_reports_kind_check;
ALTER TABLE content_reports ADD CONSTRAINT content_reports_kind_check
    CHECK (kind IN ('message', 'group'));

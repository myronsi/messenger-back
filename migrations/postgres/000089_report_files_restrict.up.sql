ALTER TABLE content_report_files
    DROP CONSTRAINT content_report_files_attachment_id_fkey,
    ADD CONSTRAINT content_report_files_attachment_id_fkey FOREIGN KEY (attachment_id) REFERENCES attachments (id) ON DELETE RESTRICT;

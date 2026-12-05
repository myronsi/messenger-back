-- name: UpsertContentReport :one
INSERT INTO content_reports (reporter_id, kind, chat_id, message_id, target_id, reason, note, content, created_at, updated_at)
VALUES (@reporter_id, @kind, @chat_id, @message_id, sqlc.narg(target_id), @reason, sqlc.narg(note), @content, @now, @now)
ON CONFLICT (reporter_id, chat_id, message_id) DO UPDATE SET reason = EXCLUDED.reason, note = EXCLUDED.note, updated_at = EXCLUDED.updated_at, withdrawn_at = NULL
RETURNING id, (xmax = 0)::boolean AS inserted;

-- name: WithdrawContentReport :execrows
UPDATE content_reports SET withdrawn_at = @now::timestamptz, updated_at = @now::timestamptz
WHERE reporter_id = @reporter_id AND chat_id = @chat_id AND message_id = @message_id AND withdrawn_at IS NULL;

-- name: CountReportsBesideContentReport :one
SELECT ((SELECT count(*) FROM user_reports u WHERE u.reporter_id = @reporter_id AND u.updated_at >= @since)
     + (SELECT count(*) FROM content_reports c WHERE c.reporter_id = @reporter_id AND c.updated_at >= @since
          AND NOT (c.chat_id = @chat_id AND c.message_id = @message_id)))::bigint AS total;

-- name: GetContentReport :one
SELECT id, reporter_id, kind, chat_id, message_id, target_id, reason, note, content, created_at, updated_at, withdrawn_at
FROM content_reports WHERE reporter_id = @reporter_id AND chat_id = @chat_id AND message_id = @message_id;

-- name: DeleteContentReportsBefore :execrows
DELETE FROM content_reports WHERE created_at < @before;

-- name: DeleteContentReportFiles :execrows
DELETE FROM content_report_files WHERE report_id = @report_id;

-- name: DeleteContentReportFilesOf :exec
DELETE FROM content_report_files f USING content_reports c
WHERE f.report_id = c.id AND c.reporter_id = @reporter_id AND c.chat_id = @chat_id AND c.message_id = @message_id;

-- name: InsertContentReportFile :exec
INSERT INTO content_report_files (report_id, n, attachment_id, kind, filename, content_type, key_id, wrapped_key, sha256)
VALUES (@report_id, @n, @attachment_id, @kind, @filename, @content_type, @key_id, @wrapped_key, @sha256);

-- name: ListContentReportFiles :many
SELECT f.report_id, f.n, f.attachment_id, f.kind, f.filename, f.content_type, f.key_id, f.wrapped_key, f.sha256, f.state,
       f.checked_at, f.created_at, a.storage_key, a.size
FROM content_report_files f JOIN attachments a ON a.id = f.attachment_id
WHERE f.report_id = @report_id
ORDER BY f.n;

-- name: ListCheckingContentReportFiles :many
SELECT f.report_id, f.n, f.attachment_id, f.kind, f.filename, f.content_type, f.key_id, f.wrapped_key, f.sha256, f.state,
       f.checked_at, f.created_at, a.storage_key, a.size
FROM content_report_files f JOIN attachments a ON a.id = f.attachment_id
WHERE f.state = 'checking'
ORDER BY f.created_at
LIMIT @max_rows;

-- name: SetContentReportFileState :exec
UPDATE content_report_files SET state = @state, checked_at = @checked_at
WHERE report_id = @report_id AND n = @n AND state = 'checking';

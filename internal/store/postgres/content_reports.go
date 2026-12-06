package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/store/postgres/sqlcdb"
)

const (
	ContentReportMessage = "message"
	ContentReportGroup   = "group"
	ContentReportRequest = "request"
)

type ContentReport struct {
	ID          int64
	ReporterID  int64
	Kind        string
	ChatID      int64
	MessageID   int64
	TargetID    *int64
	Reason      string
	Note        *string
	Content     []byte
	CreatedAt   time.Time
	UpdatedAt   time.Time
	WithdrawnAt *time.Time
	Files       []ContentReportFile
}

const (
	ReportFileChecking = "checking"
	ReportFileVerified = "verified"
	ReportFileFailed   = "failed"
)

type ContentReportFile struct {
	ReportID     int64
	N            int
	AttachmentID uuid.UUID
	Kind         string
	Filename     string
	ContentType  string
	KeyID        string
	WrappedKey   []byte
	SHA256       []byte
	State        string
	CheckedAt    *time.Time
	CreatedAt    time.Time
	StorageKey   string
	Size         int64
}

type ContentReportRepository interface {
	Save(ctx context.Context, r ContentReport, rateSince time.Time, maxInRate int) (id int64, inserted bool, err error)
	Withdraw(ctx context.Context, reporterID, chatID, messageID int64, now time.Time) (bool, error)
	Get(ctx context.Context, reporterID, chatID, messageID int64) (ContentReport, error)
	Purge(ctx context.Context, before time.Time) (int64, error)
	Files(ctx context.Context, reportID int64) ([]ContentReportFile, error)
	ReleaseFiles(ctx context.Context, reportID int64) (int64, error)
	CheckingFiles(ctx context.Context, limit int) ([]ContentReportFile, error)
	SetFileState(ctx context.Context, reportID int64, n int, state string, at time.Time) error
}

type contentReportRepo struct{ s *Store }

var _ ContentReportRepository = contentReportRepo{}

func (s *Store) ContentReports() ContentReportRepository { return contentReportRepo{s} }

func (r contentReportRepo) Save(ctx context.Context, rep ContentReport, rateSince time.Time, maxInRate int) (int64, bool, error) {
	var id int64
	var inserted bool
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		reporter := rep.ReporterID
		row, err := q.UpsertContentReport(ctx, sqlcdb.UpsertContentReportParams{
			ReporterID: &reporter, Kind: rep.Kind, ChatID: rep.ChatID, MessageID: rep.MessageID, TargetID: rep.TargetID,
			Reason: rep.Reason, Note: rep.Note, Content: rep.Content, Now: rep.CreatedAt,
		})
		if err != nil {
			return err
		}
		n, err := q.CountReportsBesideContentReport(ctx, sqlcdb.CountReportsBesideContentReportParams{
			ReporterID: rep.ReporterID, Since: rateSince, ChatID: rep.ChatID, MessageID: rep.MessageID,
		})
		if err != nil {
			return err
		}
		if int(n) >= maxInRate {
			return ErrLimit
		}
		id, inserted = row.ID, row.Inserted
		if len(rep.Files) == 0 {
			return nil
		}
		if _, err := q.DeleteContentReportFiles(ctx, id); err != nil {
			return err
		}
		for _, f := range rep.Files {
			n, err := reportFileNumber(f.N)
			if err != nil {
				return err
			}
			if err := q.InsertContentReportFile(ctx, sqlcdb.InsertContentReportFileParams{
				ReportID: id, N: n, AttachmentID: f.AttachmentID, Kind: f.Kind, Filename: f.Filename,
				ContentType: f.ContentType, KeyID: f.KeyID, WrappedKey: f.WrappedKey, Sha256: f.SHA256,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return id, inserted, mapError(err)
}

func (r contentReportRepo) Withdraw(ctx context.Context, reporterID, chatID, messageID int64, now time.Time) (bool, error) {
	var n int64
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		var err error
		n, err = q.WithdrawContentReport(ctx, sqlcdb.WithdrawContentReportParams{ReporterID: &reporterID, ChatID: chatID, MessageID: messageID, Now: now})
		if err != nil {
			return err
		}
		return q.DeleteContentReportFilesOf(ctx, sqlcdb.DeleteContentReportFilesOfParams{ReporterID: &reporterID, ChatID: chatID, MessageID: messageID})
	})
	return n > 0, mapError(err)
}

func (r contentReportRepo) Get(ctx context.Context, reporterID, chatID, messageID int64) (ContentReport, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	row, err := r.s.q.GetContentReport(ctx, sqlcdb.GetContentReportParams{ReporterID: &reporterID, ChatID: chatID, MessageID: messageID})
	if err != nil {
		return ContentReport{}, mapError(err)
	}
	out := ContentReport{
		ID: row.ID, Kind: row.Kind, ChatID: row.ChatID, MessageID: row.MessageID, TargetID: row.TargetID,
		Reason: row.Reason, Note: row.Note, Content: row.Content, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		WithdrawnAt: row.WithdrawnAt,
	}
	if row.ReporterID != nil {
		out.ReporterID = *row.ReporterID
	}
	return out, nil
}

func (r contentReportRepo) Purge(ctx context.Context, before time.Time) (int64, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	n, err := r.s.q.DeleteContentReportsBefore(ctx, before)
	return n, mapError(err)
}

func reportFileFrom(f sqlcdb.ListContentReportFilesRow) ContentReportFile {
	return ContentReportFile{
		ReportID: f.ReportID, N: int(f.N), AttachmentID: f.AttachmentID, Kind: f.Kind, Filename: f.Filename,
		ContentType: f.ContentType, KeyID: f.KeyID, WrappedKey: f.WrappedKey, SHA256: f.Sha256, State: f.State,
		CheckedAt: f.CheckedAt, CreatedAt: f.CreatedAt, StorageKey: f.StorageKey, Size: f.Size,
	}
}

func (r contentReportRepo) Files(ctx context.Context, reportID int64) ([]ContentReportFile, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListContentReportFiles(ctx, reportID)
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]ContentReportFile, len(rows))
	for i, row := range rows {
		out[i] = reportFileFrom(row)
	}
	return out, nil
}

func (r contentReportRepo) ReleaseFiles(ctx context.Context, reportID int64) (int64, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	n, err := r.s.q.DeleteContentReportFiles(ctx, reportID)
	return n, mapError(err)
}

func (r contentReportRepo) CheckingFiles(ctx context.Context, limit int) ([]ContentReportFile, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListCheckingContentReportFiles(ctx, clampLimit(limit))
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]ContentReportFile, len(rows))
	for i, row := range rows {
		out[i] = reportFileFrom(sqlcdb.ListContentReportFilesRow(row))
	}
	return out, nil
}

func (r contentReportRepo) SetFileState(ctx context.Context, reportID int64, n int, state string, at time.Time) error {
	num, err := reportFileNumber(n)
	if err != nil {
		return err
	}
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	return mapError(r.s.q.SetContentReportFileState(ctx, sqlcdb.SetContentReportFileStateParams{
		ReportID: reportID, N: num, State: state, CheckedAt: &at,
	}))
}

func reportFileNumber(n int) (int16, error) {
	if n < 0 || n > 9 {
		return 0, fmt.Errorf("postgres: report file number %d is out of range", n)
	}
	return int16(n), nil
}

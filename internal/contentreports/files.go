package contentreports

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"slices"

	"github.com/myronsi/messenger-back/internal/media"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

var (
	ErrFileNotVerified = errors.New("contentreports: the reported file is not verified")
	ErrNoStorage       = errors.New("contentreports: no file storage")
)

type Storage interface {
	Get(ctx context.Context, key string) (media.Object, error)
}

func (s *Service) reportFiles(files []reportedFile) ([]postgres.ContentReportFile, error) {
	out := make([]postgres.ContentReportFile, 0, len(files))
	for n, f := range files {
		plain := append(slices.Clone(f.key), f.iv...)
		keyID, wrapped, err := s.d.Franking.Wrap(plain, f.attachment[:])
		clear(plain)
		if err != nil {
			return nil, err
		}
		out = append(out, postgres.ContentReportFile{
			N: n, AttachmentID: f.attachment, Kind: f.kind, Filename: f.filename, ContentType: f.contentType,
			KeyID: keyID, WrappedKey: wrapped, SHA256: f.sha256,
		})
	}
	return out, nil
}

func (s *Service) Files(ctx context.Context, reportID int64) ([]postgres.ContentReportFile, error) {
	files, err := s.d.Store.ContentReports().Files(ctx, reportID)
	if err != nil {
		return nil, unavailable(err)
	}
	return files, nil
}

func (s *Service) ReleaseFiles(ctx context.Context, reportID int64) (int64, error) {
	n, err := s.d.Store.ContentReports().ReleaseFiles(ctx, reportID)
	if err != nil {
		return 0, unavailable(err)
	}
	return n, nil
}

type OpenedFile struct {
	File postgres.ContentReportFile
	Body io.ReadCloser
}

type decrypting struct {
	io.Reader
	io.Closer
}

func (s *Service) OpenFile(ctx context.Context, reportID int64, n int) (OpenedFile, error) {
	if s.d.Storage == nil {
		return OpenedFile{}, ErrNoStorage
	}
	files, err := s.Files(ctx, reportID)
	if err != nil {
		return OpenedFile{}, err
	}
	i := slices.IndexFunc(files, func(f postgres.ContentReportFile) bool { return f.N == n })
	if i < 0 {
		return OpenedFile{}, moderation.ErrNotFound
	}
	f := files[i]
	if f.State != postgres.ReportFileVerified {
		return OpenedFile{}, ErrFileNotVerified
	}
	secret, err := s.d.Franking.Unwrap(f.KeyID, f.WrappedKey, f.AttachmentID[:])
	if err != nil {
		return OpenedFile{}, err
	}
	defer clear(secret)
	if len(secret) != FileKeyBytes+FileIVBytes {
		return OpenedFile{}, ErrFileNotVerified
	}
	block, err := aes.NewCipher(secret[:FileKeyBytes])
	if err != nil {
		return OpenedFile{}, err
	}
	obj, err := s.d.Storage.Get(ctx, f.StorageKey)
	if errors.Is(err, media.ErrNotFound) {
		return OpenedFile{}, moderation.ErrNotFound
	}
	if err != nil {
		return OpenedFile{}, unavailable(err)
	}
	stream := cipher.NewCTR(block, secret[FileKeyBytes:])
	return OpenedFile{File: f, Body: decrypting{cipher.StreamReader{S: stream, R: obj.Body}, obj.Body}}, nil
}

func (s *Service) CheckFiles(ctx context.Context, batch int) (int, error) {
	if s.d.Storage == nil {
		return 0, ErrNoStorage
	}
	files, err := s.d.Store.ContentReports().CheckingFiles(ctx, batch)
	if err != nil {
		return 0, unavailable(err)
	}
	for _, f := range files {
		state, err := s.checkFile(ctx, f)
		if err != nil {
			return 0, err
		}
		if err := s.d.Store.ContentReports().SetFileState(ctx, f.ReportID, f.N, state, s.d.Now()); err != nil {
			return 0, unavailable(err)
		}
	}
	return len(files), nil
}

func (s *Service) checkFile(ctx context.Context, f postgres.ContentReportFile) (string, error) {
	obj, err := s.d.Storage.Get(ctx, f.StorageKey)
	if errors.Is(err, media.ErrNotFound) {
		return postgres.ReportFileFailed, nil
	}
	if err != nil {
		return "", unavailable(err)
	}
	defer func() { _ = obj.Body.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, obj.Body); err != nil {
		return "", unavailable(err)
	}
	if subtle.ConstantTimeCompare(h.Sum(nil), f.SHA256) != 1 {
		return postgres.ReportFileFailed, nil
	}
	return postgres.ReportFileVerified, nil
}

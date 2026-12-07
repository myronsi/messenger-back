package contentreports

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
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
	file := &decryptedFile{ctx: ctx, storage: s.d.Storage, key: f.StorageKey, size: f.Size, block: block}
	copy(file.iv[:], secret[FileKeyBytes:])
	file.start(obj.Body)
	return OpenedFile{File: f, Body: file}, nil
}

type decryptedFile struct {
	ctx     context.Context
	storage Storage
	key     string
	size    int64
	block   cipher.Block
	iv      [aes.BlockSize]byte
	off     int64
	body    io.ReadCloser
	stream  cipher.Stream
}

func (f *decryptedFile) start(body io.ReadCloser) {
	counter := f.iv
	blocks := f.off / aes.BlockSize
	if blocks < 0 {
		blocks = 0
	}
	low, carry := bits.Add64(binary.BigEndian.Uint64(counter[8:]), uint64(blocks), 0)
	binary.BigEndian.PutUint64(counter[8:], low)
	binary.BigEndian.PutUint64(counter[:8], binary.BigEndian.Uint64(counter[:8])+carry)
	f.stream = cipher.NewCTR(f.block, counter[:])
	if skip := int(f.off % aes.BlockSize); skip > 0 {
		var junk [aes.BlockSize]byte
		f.stream.XORKeyStream(junk[:skip], junk[:skip])
	}
	f.body = body
}

func (f *decryptedFile) open() error {
	var obj media.Object
	var err error
	if ranged, ok := f.storage.(media.RangeStorage); ok {
		obj, err = ranged.GetFrom(f.ctx, f.key, f.off)
	} else {
		obj, err = f.storage.Get(f.ctx, f.key)
		if err == nil {
			if _, err = io.CopyN(io.Discard, obj.Body, f.off); err != nil {
				_ = obj.Body.Close()
			}
		}
	}
	if err != nil {
		return unavailable(err)
	}
	f.start(obj.Body)
	return nil
}

func (f *decryptedFile) Read(p []byte) (int, error) {
	if f.off >= f.size {
		return 0, io.EOF
	}
	if f.body == nil {
		if err := f.open(); err != nil {
			return 0, err
		}
	}
	if rest := f.size - f.off; int64(len(p)) > rest {
		p = p[:rest]
	}
	n, err := f.body.Read(p)
	f.stream.XORKeyStream(p[:n], p[:n])
	f.off += int64(n)
	if errors.Is(err, io.EOF) && f.off < f.size {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (f *decryptedFile) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = f.off + offset
	case io.SeekEnd:
		abs = f.size + offset
	default:
		return 0, errors.New("contentreports: invalid whence")
	}
	if abs < 0 {
		return 0, errors.New("contentreports: negative position")
	}
	if abs != f.off {
		_ = f.Close()
		f.off = abs
	}
	return abs, nil
}

func (f *decryptedFile) Close() error {
	if f.body == nil {
		return nil
	}
	err := f.body.Close()
	f.body, f.stream = nil, nil
	return err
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

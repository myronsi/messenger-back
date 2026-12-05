package media

import (
	"context"
	"fmt"
	"io"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

const (
	PartThumbnail         = "thumbnail"
	PartDisplay           = "display"
	MaxEncryptedThumbnail = 1 << 20
	EncryptedContentType  = "application/octet-stream"
)

func (s *Service) encryptedLimit(purpose, kind, part string) (int64, error) {
	if purpose != PurposeMessage {
		return 0, fmt.Errorf("%w: only message uploads can be encrypted", ErrInvalid)
	}
	switch kind {
	case KindImage, KindAudio, KindVoice, KindVideo, KindFile:
	default:
		return 0, fmt.Errorf("%w: an encrypted upload needs its kind", ErrInvalid)
	}
	switch part {
	case "":
	case PartThumbnail:
		return MaxEncryptedThumbnail, nil
	case PartDisplay:
	default:
		return 0, fmt.Errorf("%w: unknown part", ErrInvalid)
	}
	return s.o.Limits.of(PurposeMessage, kind), nil
}

func (s *Service) uploadEncrypted(ctx context.Context, u Upload) (postgres.Attachment, error) {
	limit, err := s.encryptedLimit(u.Purpose, u.Kind, u.Part)
	if err != nil {
		return postgres.Attachment{}, err
	}
	if u.DurationMS != nil || len(u.Waveform) > 0 || u.StartMS != nil || u.EndMS != nil || u.Crop != nil || u.ForImport {
		return postgres.Attachment{}, fmt.Errorf("%w: an encrypted upload carries only the file", ErrInvalid)
	}
	tmp, size, cleanup, err := spool(u.Body, limit)
	if err != nil {
		return postgres.Attachment{}, err
	}
	defer cleanup()
	if size > limit {
		return postgres.Attachment{}, ErrTooLarge
	}
	if size == 0 {
		return postgres.Attachment{}, fmt.Errorf("%w: empty file", ErrInvalid)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return postgres.Attachment{}, err
	}
	rec := postgres.NewAttachment{
		UploaderID: &u.UploaderID, Purpose: PurposeMessage, Kind: u.Kind, StorageKey: "attachments/" + uuid.New().String(),
		MimeType: EncryptedContentType, Size: size, Encrypted: true,
	}
	if u.Part != "" {
		part := u.Part
		rec.Part = &part
	}
	puts := []put{{rec.StorageKey, tmp, size, rec.MimeType}}
	if err := s.putAll(ctx, puts); err != nil {
		return postgres.Attachment{}, err
	}
	a, err := s.o.Attachments.Create(ctx, rec)
	if err != nil {
		s.remove(ctx, puts)
		return postgres.Attachment{}, err
	}
	return a, nil
}

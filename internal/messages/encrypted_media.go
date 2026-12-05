package messages

import (
	"context"
	"errors"
	"fmt"

	"github.com/gocql/gocql"
	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

const MaxAttachmentParts = 20

func validateEncryptedUploads(r SendRequest) error {
	if r.Type == scylla.TypeText {
		if r.AttachmentID != nil || r.AlbumIDs != nil || r.Parts != nil {
			return invalid("an encrypted text message has no attachment")
		}
		return nil
	}
	if r.Type != scylla.TypeFile && r.Type != scylla.TypeVoice {
		return invalid("an encrypted message has type text, file or voice")
	}
	switch {
	case r.AttachmentID == nil && len(r.AlbumIDs) == 0:
		return invalid("a %s message needs attachment_id", r.Type)
	case r.AttachmentID != nil && r.AlbumIDs != nil:
		return invalid("send attachment_id or attachment_ids, not both")
	case r.AlbumIDs != nil && (r.Type != scylla.TypeFile || len(r.AlbumIDs) < 2 || len(r.AlbumIDs) > MaxAlbumItems):
		return invalid("attachment_ids must contain 2 to %d items and is only valid for a file message", MaxAlbumItems)
	case len(r.Parts) > MaxAttachmentParts:
		return invalid("attachment_parts must contain at most %d items", MaxAttachmentParts)
	}
	return nil
}

func (s *Service) encryptedUpload(ctx context.Context, r SendRequest, id uuid.UUID) (postgres.Attachment, error) {
	a, err := s.d.Store.Attachments().Get(ctx, id)
	if errors.Is(err, postgres.ErrNotFound) {
		return postgres.Attachment{}, invalid("attachment is not one of your uploads")
	}
	if err != nil {
		return postgres.Attachment{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if f := r.ForwardedFrom; f != nil && a.Purpose == postgres.PurposeMessage && a.ChatID == nil {
		ok, err := s.VisibleAttachment(ctx, r.SenderID, f.ChatID, f.MessageID, id)
		if err != nil {
			return postgres.Attachment{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		if ok {
			if !a.Encrypted {
				return postgres.Attachment{}, fmt.Errorf("%w: an encrypted message takes only encrypted uploads", ErrChatEncrypted)
			}
			return a, nil
		}
	}
	if a.UploaderID == nil || *a.UploaderID != r.SenderID || a.Purpose != postgres.PurposeMessage || a.ChatID != nil {
		return postgres.Attachment{}, invalid("attachment is not one of your uploads")
	}
	if !a.Encrypted {
		return postgres.Attachment{}, fmt.Errorf("%w: an encrypted message takes only encrypted uploads", ErrChatEncrypted)
	}
	links, err := s.d.Store.Attachments().LinksForViewer(ctx, a.ID, r.SenderID)
	if err != nil {
		return postgres.Attachment{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	for _, l := range links {
		if l.ChatID != r.ChatID {
			return postgres.Attachment{}, invalid("an encrypted upload belongs to one chat")
		}
	}
	return a, nil
}

func (s *Service) checkEncryptedAttachments(ctx context.Context, r SendRequest) (files, all []gocql.UUID, err error) {
	ids := r.AlbumIDs
	if r.AttachmentID != nil {
		ids = []uuid.UUID{*r.AttachmentID}
	}
	seen := make(map[uuid.UUID]bool, len(ids)+len(r.Parts))
	for _, id := range ids {
		if seen[id] {
			return nil, nil, invalid("attachment_ids must be unique")
		}
		seen[id] = true
		a, err := s.encryptedUpload(ctx, r, id)
		if err != nil {
			return nil, nil, err
		}
		if a.Part != nil {
			return nil, nil, invalid("a thumbnail or display copy goes in attachment_parts")
		}
		if len(ids) > 1 && a.Kind != "image" && a.Kind != "video" {
			return nil, nil, invalid("an album can only contain images and videos")
		}
		if r.Type == scylla.TypeVoice && a.Kind != "voice" && a.Kind != "audio" {
			return nil, nil, invalid("a voice message needs a voice or audio attachment")
		}
		files = append(files, gocql.UUID(id))
	}
	all = append(all, files...)
	for _, id := range r.Parts {
		if seen[id] {
			return nil, nil, invalid("attachment_parts must not repeat an attachment")
		}
		seen[id] = true
		a, err := s.encryptedUpload(ctx, r, id)
		if err != nil {
			return nil, nil, err
		}
		if a.Part == nil {
			return nil, nil, invalid("attachment_parts takes only thumbnails and display copies")
		}
		all = append(all, gocql.UUID(id))
	}
	return files, all, nil
}

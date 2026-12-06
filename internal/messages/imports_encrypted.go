package messages

import (
	"context"
	"fmt"

	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

func importBytes(batch []ImportedMessage) int {
	n := 0
	for _, in := range batch {
		if e := in.Encrypted; e != nil {
			n += len(e.Ciphertext) + len(e.SessionID) + len(e.SenderKey) + len(in.Commitment)
		}
	}
	return n
}

func (s *Service) encryptedImported(ctx context.Context, imp postgres.ChatImport, windows []postgres.ImportWindow, keys map[string]bool, index int, in ImportedMessage, m scylla.Message) (scylla.Message, error) {
	if in.Type == ImportTypeNote || in.Type == scylla.TypeSticker || in.StickerID != nil {
		return scylla.Message{}, invalid("message %d: an encrypted import has no notes or stickers", index)
	}
	if !keys[in.SenderKey] {
		return scylla.Message{}, invalid("message %d: sender_key is not a sender of the import", index)
	}
	if in.Commitment == "" {
		return scylla.Message{}, invalid("message %d: franking_commitment is required with encrypted", index)
	}
	sender := *imp.ImportedBy
	req := SendRequest{
		ChatID: imp.ChatID, SenderID: sender, ClientTempID: "import", Type: in.Type, Content: in.Content,
		Encrypted: in.Encrypted, SessionID: in.SessionID, FrankingCommitment: in.Commitment, Parts: in.Parts,
	}
	switch len(in.AttachmentIDs) {
	case 0:
	case 1:
		req.AttachmentID = &in.AttachmentIDs[0]
	default:
		req.AlbumIDs = in.AttachmentIDs
	}
	if err := validateEncryptedSend(req); err != nil {
		return scylla.Message{}, fmt.Errorf("message %d: %w", index, err)
	}
	_, stored, err := s.checkEncryptedAttachments(ctx, req)
	if err != nil {
		return scylla.Message{}, fmt.Errorf("message %d: %w", index, err)
	}
	if in.ReplyToIndex != nil {
		reply := positionID(windows, *in.ReplyToIndex+1)
		m.ReplyTo = &reply
	}
	m.SenderID, m.Type = &sender, in.Type
	if len(stored) > 0 {
		m.AttachmentID = &stored[0]
	}
	if len(stored) > 1 {
		m.AlbumIDs = stored
	}
	envelope := s.stamp(*in.Encrypted, in.Commitment, imp.ChatID, sender, m.ID, m.CreatedAt).encode()
	m.Envelope = &envelope
	return m, nil
}

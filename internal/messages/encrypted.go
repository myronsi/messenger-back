package messages

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/franking"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

const (
	MegolmAlgorithm = "m.megolm.v1.aes-sha2"
	MaxCiphertext   = 24576
	MaxEnvelopeID   = 128
	MaxMentions     = 50
)

var (
	ErrChatEncrypted    = fmt.Errorf("%w: the chat is end-to-end encrypted", ErrConflict)
	ErrChatNotEncrypted = fmt.Errorf("%w: the chat is not end-to-end encrypted", ErrConflict)
)

type Envelope struct {
	Algorithm  string    `json:"algorithm"`
	Ciphertext string    `json:"ciphertext"`
	SessionID  string    `json:"session_id"`
	SenderKey  string    `json:"sender_key"`
	DeviceID   uuid.UUID `json:"device_id"`
}

type EncryptedEdit struct {
	Envelope           Envelope
	SessionID          uuid.UUID
	Mentions           []int64
	MentionsAll        bool
	FrankingCommitment string
}

type StoredEnvelope struct {
	Envelope
	Franking *franking.Stamp `json:"franking,omitempty"`
}

func ParseEnvelope(raw *string) (StoredEnvelope, bool) {
	if raw == nil {
		return StoredEnvelope{}, false
	}
	var e StoredEnvelope
	if err := json.Unmarshal([]byte(*raw), &e); err != nil {
		return StoredEnvelope{}, false
	}
	return e, true
}

func (e StoredEnvelope) encode() string {
	b, _ := json.Marshal(e)
	return string(b)
}

func validCommitment(c string) error {
	if c == "" {
		return nil
	}
	if _, ok := franking.DecodeCommitment(c); !ok {
		return invalid("franking_commitment must be 32 bytes of unpadded base64")
	}
	return nil
}

func requireCommitment(c string) error {
	if c == "" {
		return invalid("franking_commitment is required with an encrypted message")
	}
	return validCommitment(c)
}

func (s *Service) stamp(e Envelope, commitment string, chatID, senderID, messageID int64, at time.Time) StoredEnvelope {
	out := StoredEnvelope{Envelope: e}
	if c, ok := franking.DecodeCommitment(commitment); ok && s.d.Franking != nil {
		st := s.d.Franking.Stamp(c, chatID, senderID, messageID, at)
		out.Franking = &st
	}
	return out
}

func (e Envelope) validate(session uuid.UUID) error {
	if e.Algorithm != MegolmAlgorithm {
		return invalid("encrypted.algorithm must be %s", MegolmAlgorithm)
	}
	if n := len(e.Ciphertext); n == 0 || n > MaxCiphertext {
		return invalid("encrypted.ciphertext must be 1 to %d characters", MaxCiphertext)
	}
	if _, err := base64.RawStdEncoding.DecodeString(e.Ciphertext); err != nil {
		return invalid("encrypted.ciphertext must be unpadded base64")
	}
	if !validEnvelopeID(e.SessionID) {
		return invalid("encrypted.session_id must be 1 to %d characters", MaxEnvelopeID)
	}
	if !validEnvelopeID(e.SenderKey) {
		return invalid("encrypted.sender_key must be 1 to %d characters", MaxEnvelopeID)
	}
	if e.DeviceID == uuid.Nil || e.DeviceID != session {
		return invalid("encrypted.device_id must be the sending session")
	}
	return nil
}

func (e Envelope) CheckFirst(session uuid.UUID, commitment string) error {
	if err := e.validate(session); err != nil {
		return err
	}
	return requireCommitment(commitment)
}

func validEnvelopeID(s string) bool {
	if s == "" || len(s) > MaxEnvelopeID {
		return false
	}
	for i := range len(s) {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

func validateMentionIDs(ids []int64) error {
	if len(ids) > MaxMentions {
		return invalid("mentions must contain at most %d items", MaxMentions)
	}
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return invalid("mentions must be unique")
		}
		seen[id] = true
	}
	return nil
}

func validateEncryptedSend(r SendRequest) error {
	if err := validateSealedPollShape(r); err != nil {
		return err
	}
	switch r.Type {
	case scylla.TypePoll:
	case scylla.TypeSticker:
		if r.StickerID == nil {
			return invalid("a sticker message needs sticker_id")
		}
		if r.AttachmentID != nil || r.AlbumIDs != nil || r.Parts != nil {
			return invalid("a sticker message has no attachment")
		}
	default:
		if err := validateEncryptedUploads(r); err != nil {
			return err
		}
		if r.StickerID != nil {
			return invalid("only a sticker message has sticker_id")
		}
	}
	if r.Content != nil || len(r.Drawings) > 0 || r.Poll != nil || r.Contact != nil || r.Location != nil {
		return invalid("an encrypted message has no content, drawings, poll, contact or location")
	}
	if r.ThreadRootID != nil {
		return invalid("an encrypted message cannot be a comment")
	}
	if err := r.Encrypted.validate(r.SessionID); err != nil {
		return err
	}
	if err := requireCommitment(r.FrankingCommitment); err != nil {
		return err
	}
	return validateMentionIDs(r.Mentions)
}

func (e EncryptedEdit) validate() error {
	if err := e.Envelope.validate(e.SessionID); err != nil {
		return err
	}
	if err := requireCommitment(e.FrankingCommitment); err != nil {
		return err
	}
	return validateMentionIDs(e.Mentions)
}

func (s *Service) encryptedMentions(ctx context.Context, chat postgres.Chat, sender int64, members, ids []int64, all bool) ([]int64, bool) {
	if chat.Type != postgres.ChatGroup {
		return nil, false
	}
	in := make(map[int64]bool, len(members))
	for _, m := range members {
		in[m] = true
	}
	var out []int64
	for _, id := range ids {
		if id != sender && in[id] {
			out = append(out, id)
		}
	}
	if all && !chat.IsChannel() {
		p, err := s.d.Store.Chats().Participant(ctx, chat.ID, sender)
		all = err == nil && (p.Role == postgres.RoleOwner || p.Role == postgres.RoleAdmin)
	} else {
		all = false
	}
	return out, all
}

func checkEncryption(chat postgres.Chat, encrypted bool) error {
	switch {
	case chat.Encrypted() && !encrypted:
		return ErrChatEncrypted
	case !chat.Encrypted() && encrypted:
		return ErrChatNotEncrypted
	}
	return nil
}

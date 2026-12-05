package messages

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

const (
	SealedVoteBytes = 80
	PollSlotBytes   = 16
	pollSlotLabel   = "messenger poll slots v1"
)

var revealKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

type SealedPollInput struct {
	Anonymous bool
	Quiz      bool
	CloseAt   *time.Time
	RevealKey *string
}

type SealedVotesPage struct {
	View    PollView
	Visible bool
	Votes   []postgres.SealedVote
}

func DerivePollSlotKey(secret string) []byte {
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, pollSlotLabel, 32)
	if err != nil {
		panic(err)
	}
	return key
}

func randomSlotKey() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return key
}

func (s *Service) pollSlot(messageID, voterID int64) []byte {
	in, _ := binary.Append(nil, binary.BigEndian, [2]int64{messageID, voterID})
	mac := hmac.New(sha256.New, s.d.PollSlotKey)
	mac.Write(in)
	return mac.Sum(nil)[:PollSlotBytes]
}

func validateSealedPollShape(r SendRequest) error {
	if r.Type != scylla.TypePoll {
		if r.SealedPoll != nil {
			return invalid("sealed_poll goes only with type poll")
		}
		return nil
	}
	p := r.SealedPoll
	if p == nil {
		return invalid("an encrypted poll message needs sealed_poll")
	}
	if r.AttachmentID != nil || r.AlbumIDs != nil || r.Parts != nil || r.StickerID != nil {
		return invalid("a poll message has no attachment or sticker")
	}
	if p.Quiz != (p.RevealKey != nil) {
		return invalid("sealed_poll.reveal_key goes with a quiz, and a quiz needs it")
	}
	if p.RevealKey != nil && !revealKeyPattern.MatchString(*p.RevealKey) {
		return invalid("sealed_poll.reveal_key must be 43 characters of base64url")
	}
	return nil
}

func (s *Service) checkSealedPollTime(p *SealedPollInput) error {
	if p == nil || p.CloseAt == nil {
		return nil
	}
	return s.checkPollTime(&PollInput{CloseAt: p.CloseAt})
}

func (s *Service) createSealedPoll(ctx context.Context, m scylla.Message, p SealedPollInput) error {
	err := s.d.Store.Polls().CreateSealedPoll(ctx, postgres.Poll{
		MessageID: m.ID, ChatID: m.ChatID, CreatorID: *m.SenderID, Anonymous: p.Anonymous, CloseAt: p.CloseAt,
		RevealKey: p.RevealKey, Encrypted: true,
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func SealedPollViewFor(p postgres.Poll, viewer int64, myVote *string, role postgres.Role, group bool, now time.Time) PollView {
	view := PollViewFor(p, viewer, nil, role, group, now)
	view.MyVote = myVote
	view.ResultsVisible = myVote != nil || view.Closed || p.CreatorID == viewer
	return view
}

func normalizeSealedVote(c string) (string, error) {
	raw := strings.TrimRight(c, "=")
	b, err := base64.RawStdEncoding.DecodeString(raw)
	if err != nil || len(b) != SealedVoteBytes || len(c)-len(raw) > 2 {
		return "", invalid("ciphertext must be %d bytes of base64", SealedVoteBytes)
	}
	return raw, nil
}

func (s *Service) VoteSealed(ctx context.Context, userID, chatID, messageID int64, ciphertext *string) (PollView, error) {
	if ciphertext != nil {
		c, err := normalizeSealedVote(*ciphertext)
		if err != nil {
			return PollView{}, err
		}
		ciphertext = &c
	}
	p, err := s.pollMessage(ctx, userID, chatID, messageID)
	if err != nil {
		return PollView{}, err
	}
	if !p.Encrypted {
		return PollView{}, ErrChatNotEncrypted
	}
	if err := s.allow(ctx, userID, moderation.Send); err != nil {
		return PollView{}, err
	}
	if err := s.requireNotBlocked(ctx, userID, chatID); err != nil {
		return PollView{}, err
	}
	updated, changed, err := s.d.Store.Polls().SealedVote(ctx, messageID, userID, s.pollSlot(messageID, userID), ciphertext, s.now().UTC())
	switch {
	case errors.Is(err, postgres.ErrPollClosed):
		return PollView{}, ErrPollClosed
	case errors.Is(err, postgres.ErrQuizAnswered):
		return PollView{}, ErrQuizAnswered
	case errors.Is(err, postgres.ErrNotFound):
		return PollView{}, ErrNotFound
	case err != nil:
		return PollView{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if changed {
		s.sealedVotesChanged(ctx, updated)
	}
	return s.viewFor(ctx, updated, userID)
}

func (s *Service) SealedVotes(ctx context.Context, userID, chatID, messageID int64, after int) (SealedVotesPage, error) {
	if after < 0 {
		return SealedVotesPage{}, invalid("after must be a version")
	}
	p, err := s.pollMessage(ctx, userID, chatID, messageID)
	if err != nil {
		return SealedVotesPage{}, err
	}
	if !p.Encrypted {
		return SealedVotesPage{}, ErrChatNotEncrypted
	}
	view, err := s.viewFor(ctx, p, userID)
	if err != nil {
		return SealedVotesPage{}, err
	}
	if !view.ResultsVisible {
		return SealedVotesPage{View: view}, nil
	}
	votes, err := s.d.Store.Polls().SealedVotes(ctx, messageID, after)
	if err != nil {
		return SealedVotesPage{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return SealedVotesPage{View: view, Visible: true, Votes: votes}, nil
}

func (s *Service) sealedVotesChanged(ctx context.Context, p postgres.Poll) {
	if p.Anonymous {
		chat, err := s.d.Store.Chats().Get(ctx, p.ChatID)
		if err == nil && chat.Type == postgres.ChatGroup {
			s.d.Notifier.PollChangedLater(ctx, p.ChatID, p.MessageID)
			s.recordChange(ctx, postgres.SyncChange{ChatID: p.ChatID, Kind: postgres.SyncPoll, MessageID: p.MessageID})
			return
		}
	}
	s.pollChanged(ctx, p.ChatID, p.MessageID)
}

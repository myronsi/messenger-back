package messages

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/events"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

const (
	MaxReactionsPerUser  = 20
	ReactionsPerMessage  = 50
	MaxReactionPageLimit = 100
)

type EncryptedReaction struct {
	Envelope           Envelope
	SessionID          uuid.UUID
	FrankingCommitment string
}

func (s *Service) reactionTarget(ctx context.Context, userID, chatID, messageID int64) (postgres.Chat, error) {
	if err := s.requireMember(ctx, chatID, userID); err != nil {
		return postgres.Chat{}, err
	}
	if err := s.allow(ctx, userID, moderation.Send); err != nil {
		return postgres.Chat{}, err
	}
	chat, err := s.d.Store.Chats().Get(ctx, chatID)
	if errors.Is(err, postgres.ErrNotFound) {
		return postgres.Chat{}, ErrNotFound
	}
	if err != nil {
		return postgres.Chat{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	m, err := s.message(ctx, chatID, messageID)
	if err != nil {
		return postgres.Chat{}, err
	}
	if m.Deleted {
		return postgres.Chat{}, ErrNotFound
	}
	if err := s.requireNotBlocked(ctx, userID, chatID); err != nil {
		return postgres.Chat{}, err
	}
	return chat, nil
}

func (s *Service) ReactEncrypted(ctx context.Context, userID, chatID, messageID int64, r EncryptedReaction) (int64, error) {
	if err := r.Envelope.validate(r.SessionID); err != nil {
		return 0, err
	}
	if err := requireCommitment(r.FrankingCommitment); err != nil {
		return 0, err
	}
	chat, err := s.reactionTarget(ctx, userID, chatID, messageID)
	if err != nil {
		return 0, err
	}
	if !chat.Encrypted() {
		return 0, ErrChatNotEncrypted
	}
	id, err := s.d.IDs.Next()
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	at := s.now().UTC()
	stored := s.stamp(r.Envelope, r.FrankingCommitment, chatID, userID, id, at)
	row := scylla.EnvelopeReaction{ReactionID: id, UserID: userID, Envelope: stored.encode(), CreatedAt: at}
	if err := s.d.Messages.AddReactionEnvelope(ctx, chatID, messageID, row); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	first, err := s.d.Messages.FirstReactionIDs(ctx, chatID, messageID, userID, MaxReactionsPerUser)
	if err == nil && !slices.Contains(first, id) {
		_, err = s.d.Messages.RemoveReactionEnvelope(context.WithoutCancel(ctx), chatID, messageID, userID, id)
		if err != nil {
			s.d.Log.WarnContext(ctx, "drop reaction over the limit", "error", err, "chat_id", chatID)
		}
		return 0, fmt.Errorf("%w: at most %d reactions per message", ErrLimit, MaxReactionsPerUser)
	}
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	s.reactionEnvelopeChanged(ctx, chatID, messageID, userID, row, true)
	return id, nil
}

func (s *Service) RemoveEncryptedReaction(ctx context.Context, userID, chatID, messageID, reactionID int64) error {
	if reactionID <= 0 {
		return invalid("reaction_id is required")
	}
	if err := s.requireMember(ctx, chatID, userID); err != nil {
		return err
	}
	removed, err := s.d.Messages.RemoveReactionEnvelope(ctx, chatID, messageID, userID, reactionID)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !removed {
		return ErrNotFound
	}
	s.reactionEnvelopeChanged(ctx, chatID, messageID, userID, scylla.EnvelopeReaction{ReactionID: reactionID, UserID: userID, CreatedAt: s.now().UTC()}, false)
	return nil
}

func (s *Service) reactionEnvelopeChanged(ctx context.Context, chatID, messageID, userID int64, row scylla.EnvelopeReaction, added bool) {
	if members, err := s.Members(ctx, chatID); err == nil {
		s.d.Notifier.ReactionEnvelopeChanged(ctx, chatID, messageID, row, added, members)
	}
	s.emit(ctx, events.Event{Type: events.ReactionChanged, ChatID: chatID, MessageID: messageID, ActorID: userID, At: row.CreatedAt})
	s.recordChange(ctx, postgres.SyncChange{ChatID: chatID, Kind: postgres.SyncReactions, MessageID: messageID})
}

type ReactionEnvelopePage struct {
	Items []scylla.EnvelopeReaction
	Next  *scylla.ReactionCursor
}

func (s *Service) ListEncryptedReactions(ctx context.Context, userID, chatID, messageID int64, after *scylla.ReactionCursor, limit int) (ReactionEnvelopePage, error) {
	if limit <= 0 || limit > MaxReactionPageLimit {
		limit = MaxReactionPageLimit
	}
	if err := s.requireMember(ctx, chatID, userID); err != nil {
		return ReactionEnvelopePage{}, err
	}
	ok, err := s.Visible(ctx, userID, chatID, messageID)
	if err != nil {
		return ReactionEnvelopePage{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !ok {
		return ReactionEnvelopePage{}, ErrNotFound
	}
	rows, err := s.d.Messages.ReactionEnvelopePage(ctx, chatID, messageID, after, limit+1)
	if err != nil {
		return ReactionEnvelopePage{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	out := ReactionEnvelopePage{Items: rows}
	if len(rows) > limit {
		out.Items = rows[:limit]
		last := rows[limit-1]
		out.Next = &scylla.ReactionCursor{UserID: last.UserID, ReactionID: last.ReactionID}
	}
	return out, nil
}

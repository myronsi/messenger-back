package chats

import (
	"context"
	"fmt"
	"time"

	"github.com/myronsi/messenger-back/internal/events"
)

const (
	ClearUpToNewest     = "newest"
	ClearUpToEncryption = "encryption"
)

var ErrClearNotEncrypted = fmt.Errorf("%w: the chat never switched to end-to-end encryption", ErrInvalid)

func (s *Service) purgeClearedByAll(ctx context.Context, chatID int64) {
	floor, raised, err := s.d.Store.Chats().RaiseClearedFloor(ctx, chatID)
	if err != nil {
		s.d.Log.WarnContext(ctx, "raise cleared floor", "error", err, "chat_id", chatID)
		return
	}
	if !raised {
		return
	}
	if err := s.d.Store.MessagePins().ClearPins(ctx, chatID, floor); err != nil {
		s.d.Log.WarnContext(ctx, "clear pins below the floor", "error", err, "chat_id", chatID)
	}
	if err := s.d.Store.Polls().DeletePollsUpTo(ctx, chatID, floor); err != nil {
		s.d.Log.WarnContext(ctx, "clear polls below the floor", "error", err, "chat_id", chatID)
	}
	s.emit(ctx, events.Event{Type: events.HistoryCleared, ChatID: chatID, MessageID: floor, At: time.Now()})
}

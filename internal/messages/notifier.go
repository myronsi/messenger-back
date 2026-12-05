package messages

import (
	"context"
	"time"

	"github.com/myronsi/messenger-back/internal/store/scylla"
)

// Notifier delivers what happened to the users it concerns. Implementations render the events for every
// recipient and must not fail the action: the change is stored, delivery is best effort, and clients catch
// up through the history after a reconnect.
type Notifier interface {
	// MessageCreated: a new (or resent) message; clientTempID is set for the sender's own copy.
	MessageCreated(ctx context.Context, m scylla.Message, recipients []int64, clientTempID string)
	ChannelPostCreated(ctx context.Context, m scylla.Message, recipients []int64, clientTempID string)
	PostStatsChanged(ctx context.Context, chatID int64, messageIDs []int64)
	CommentStatsChanged(ctx context.Context, chatID, rootID int64, messageIDs []int64)
	CommentCreated(ctx context.Context, m scylla.Message, clientTempID string)
	CommentEdited(ctx context.Context, m scylla.Message)
	CommentDeleted(ctx context.Context, m scylla.Message)
	MessageEdited(ctx context.Context, m scylla.Message, recipients []int64)
	// MessageDeleted for everyone (recipients: the members) or for the user only (recipients: the user).
	MessageDeleted(ctx context.Context, chatID, messageID int64, scope string, recipients []int64)
	MessageRemoved(ctx context.Context, m scylla.Message, recipients []int64)
	ReactionChanged(ctx context.Context, chatID, messageID int64, r scylla.Reaction, added bool, recipients []int64)
	ReactionEnvelopeChanged(ctx context.Context, chatID, messageID int64, r scylla.EnvelopeReaction, added bool, recipients []int64)
	PollChangedLater(ctx context.Context, chatID, messageID int64)
	Read(ctx context.Context, chatID, userID, messageID int64, at time.Time, recipients []int64)
	Typing(ctx context.Context, chatID, userID int64, typing bool, action string, recipients []int64)
	PinChanged(ctx context.Context, c PinChange, recipients []int64)
	PollChanged(ctx context.Context, chatID, messageID int64, recipients []int64)
	PollCountsChanged(ctx context.Context, chatID int64, messageIDs []int64)
	ImportChanged(ctx context.Context, c ImportChange, recipients []int64)
	ImportSenderChanged(ctx context.Context, c ImportSenderChange, recipients []int64)
}

const (
	TypingText    = "typing"
	TypingVoice   = "recording_voice"
	TypingSticker = "choosing_sticker"
	TypingPhoto   = "uploading_photo"
	TypingVideo   = "uploading_video"
	TypingFile    = "uploading_file"
)

func ValidTypingAction(action string) bool {
	switch action {
	case TypingText, TypingVoice, TypingSticker, TypingPhoto, TypingVideo, TypingFile:
		return true
	}
	return false
}

// NopNotifier delivers nothing.
type NopNotifier struct{}

var _ Notifier = NopNotifier{}

func (NopNotifier) MessageCreated(context.Context, scylla.Message, []int64, string)               {}
func (NopNotifier) ChannelPostCreated(context.Context, scylla.Message, []int64, string)           {}
func (NopNotifier) PostStatsChanged(context.Context, int64, []int64)                              {}
func (NopNotifier) CommentStatsChanged(context.Context, int64, int64, []int64)                    {}
func (NopNotifier) CommentCreated(context.Context, scylla.Message, string)                        {}
func (NopNotifier) CommentEdited(context.Context, scylla.Message)                                 {}
func (NopNotifier) CommentDeleted(context.Context, scylla.Message)                                {}
func (NopNotifier) MessageEdited(context.Context, scylla.Message, []int64)                        {}
func (NopNotifier) MessageDeleted(context.Context, int64, int64, string, []int64)                 {}
func (NopNotifier) MessageRemoved(context.Context, scylla.Message, []int64)                       {}
func (NopNotifier) ReactionChanged(context.Context, int64, int64, scylla.Reaction, bool, []int64) {}
func (NopNotifier) PollChangedLater(context.Context, int64, int64)                                {}

func (NopNotifier) ReactionEnvelopeChanged(context.Context, int64, int64, scylla.EnvelopeReaction, bool, []int64) {
}
func (NopNotifier) Read(context.Context, int64, int64, int64, time.Time, []int64)    {}
func (NopNotifier) Typing(context.Context, int64, int64, bool, string, []int64)      {}
func (NopNotifier) PinChanged(context.Context, PinChange, []int64)                   {}
func (NopNotifier) PollChanged(context.Context, int64, int64, []int64)               {}
func (NopNotifier) PollCountsChanged(context.Context, int64, []int64)                {}
func (NopNotifier) ImportChanged(context.Context, ImportChange, []int64)             {}
func (NopNotifier) ImportSenderChanged(context.Context, ImportSenderChange, []int64) {}

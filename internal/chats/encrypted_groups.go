package chats

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/myronsi/messenger-back/internal/events"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

var (
	ErrChatPublic    = fmt.Errorf("%w: remove the public name before turning on end-to-end encryption", ErrConflict)
	ErrChatEncrypted = fmt.Errorf("%w: an end-to-end encrypted group cannot have a public name", ErrConflict)
)

const (
	EventSetupNeeded      = "e2ee_setup_needed"
	EventHistoryRequested = "group_history_requested"
)

type UserEvents interface {
	UserEvent(ctx context.Context, kind string, chatID int64, data any, userIDs []int64)
}

type SetupNotice struct {
	ChatID    int64
	ChatName  string
	ActorName string
	UserIDs   []int64
}

type SetupPush interface {
	SetupNeeded(ctx context.Context, n SetupNotice)
}

type EncryptionPreview struct {
	Members  int
	NotReady int
	Allowed  bool
	Reason   string
}

const (
	ReasonLimit    = "limit_reached"
	ReasonPublic   = "chat_public"
	ReasonNotReady = "e2ee_not_ready"
	ReasonConflict = "conflict"
)

func encryptedGroupError(err error) error {
	switch {
	case errors.Is(err, postgres.ErrE2EENotReady):
		return ErrE2EENotReady
	case errors.Is(err, postgres.ErrChatPublic):
		return ErrChatPublic
	case errors.Is(err, postgres.ErrChatEncrypted):
		return ErrChatEncrypted
	}
	return nil
}

func encryptedGroupFull() error {
	return fmt.Errorf("%w: an end-to-end encrypted group has at most %d members", ErrLimit, postgres.MaxEncryptedGroupMembers)
}

func (s *Service) encryptGroup(ctx context.Context, userID int64, chat postgres.Chat) error {
	if err := s.allow(ctx, userID, moderation.ManageGroup, 0); err != nil {
		return err
	}
	if chat.EncryptedSince == nil && s.onboardingStopped() {
		return ErrOnboardingClosed
	}
	chat, switched, notReady, err := s.d.Store.Chats().EncryptGroupAs(ctx, chat.ID, userID)
	switch {
	case errors.Is(err, postgres.ErrGroupFull):
		return encryptedGroupFull()
	case errors.Is(err, postgres.ErrConflict) && encryptedGroupError(err) == nil:
		return fmt.Errorf("%w: this group cannot be end-to-end encrypted", ErrConflict)
	case err != nil:
		return groupError(err)
	}
	if switched {
		s.encryptionEnabled(ctx, chat, userID, nil, notReady)
	}
	return nil
}

func (s *Service) encryptionEnabled(ctx context.Context, chat postgres.Chat, actor int64, members, notReady []int64) {
	s.logGroup(ctx, chat.ID, actor, messages.SystemEvent{Kind: messages.SystemEncryptionEnabled})
	s.emit(ctx, events.Event{Type: events.EncryptionEnabled, ChatID: chat.ID, ActorID: actor, At: time.Now()})
	if chat.Type != postgres.ChatGroup {
		if s.d.Notifier != nil {
			s.d.Notifier.ChatUpdated(ctx, chat.ID, s.viewsFor(ctx, chat.ID, members))
		}
		return
	}
	s.changed(ctx, chat.ID)
	s.setupNeeded(ctx, chat, actor, notReady)
}

func (s *Service) setupNeeded(ctx context.Context, chat postgres.Chat, actor int64, userIDs []int64) {
	if len(userIDs) == 0 {
		return
	}
	if ev, ok := s.d.Notifier.(UserEvents); ok {
		ev.UserEvent(ctx, EventSetupNeeded, chat.ID, struct{}{}, userIDs)
	}
	if s.d.SetupPush == nil {
		return
	}
	n := SetupNotice{ChatID: chat.ID, UserIDs: userIDs}
	if chat.Name != nil {
		n.ChatName = *chat.Name
	}
	if found, err := s.d.Store.Users().GetMany(ctx, []int64{actor}); err == nil {
		if u, ok := found[actor]; ok {
			n.ActorName = u.DisplayName
			if n.ActorName == "" {
				n.ActorName = u.Username
			}
		}
	}
	s.d.SetupPush.SetupNeeded(context.WithoutCancel(ctx), n)
}

func (s *Service) EncryptionPreview(ctx context.Context, userID, chatID int64) (EncryptionPreview, error) {
	if s.d.E2EE == nil {
		return EncryptionPreview{}, ErrE2EEDisabled
	}
	p, err := s.d.Store.Chats().Participant(ctx, chatID, userID)
	if err != nil {
		return EncryptionPreview{}, notFoundOr(err)
	}
	pv, err := s.d.Store.Chats().EncryptionPreview(ctx, chatID)
	if err != nil {
		return EncryptionPreview{}, notFoundOr(err)
	}
	out := EncryptionPreview{Members: pv.Members, NotReady: pv.NotReady}
	chat := pv.Chat
	if chat.Type == postgres.ChatGroup && p.Role != postgres.RoleOwner {
		return EncryptionPreview{}, fmt.Errorf("%w: only the owner can turn on end-to-end encryption", ErrForbidden)
	}
	switch {
	case chat.EncryptedSince != nil, chat.IsChannel():
		out.Reason = ReasonConflict
	case chat.Type != postgres.ChatGroup:
		if pv.NotReady > 0 {
			out.Reason = ReasonNotReady
		}
	case chat.PublicName != nil:
		out.Reason = ReasonPublic
	case pv.Members > postgres.MaxEncryptedGroupMembers:
		out.Reason = ReasonLimit
	default:
		ready, err := s.d.Store.Chats().E2EEReady(ctx, userID)
		if err != nil {
			return EncryptionPreview{}, unavailable(err)
		}
		if !ready {
			out.Reason = ReasonNotReady
		}
	}
	out.Allowed = out.Reason == ""
	return out, nil
}

func (s *Service) DisableEncryption(ctx context.Context, userID, chatID int64) (GroupView, error) {
	if err := s.allow(ctx, userID, moderation.ManageGroup, 0); err != nil {
		return GroupView{}, err
	}
	chat, switched, err := s.d.Store.Chats().DisableEncryptionAs(ctx, chatID, userID)
	switch {
	case errors.Is(err, postgres.ErrConflict):
		return GroupView{}, fmt.Errorf("%w: the group is not end-to-end encrypted", ErrConflict)
	case err != nil:
		return GroupView{}, groupError(err)
	}
	if switched {
		s.logGroup(ctx, chat.ID, userID, messages.SystemEvent{Kind: messages.SystemEncryptionDisabled})
		s.changed(ctx, chat.ID)
	}
	return s.group(ctx, userID, chatID)
}

func (s *Service) requireManager(ctx context.Context, userID, chatID int64) error {
	p, err := s.d.Store.Chats().Participant(ctx, chatID, userID)
	if err != nil {
		return notFoundOr(err)
	}
	if !isManager(p.Role) {
		return fmt.Errorf("%w: only the owner and admins", ErrForbidden)
	}
	return nil
}

func (s *Service) HistoryRequests(ctx context.Context, userID, chatID int64) ([]int64, error) {
	if err := s.requireManager(ctx, userID, chatID); err != nil {
		return nil, err
	}
	ids, err := s.d.Store.Chats().HistoryRequests(ctx, chatID)
	if err != nil {
		return nil, unavailable(err)
	}
	if ids == nil {
		ids = []int64{}
	}
	return ids, nil
}

func (s *Service) HistoryDone(ctx context.Context, userID, chatID, target int64) error {
	err := s.d.Store.Chats().HistoryDoneAs(ctx, chatID, userID, target)
	if errors.Is(err, postgres.ErrConflict) {
		return fmt.Errorf("%w: no open history request for this member", ErrConflict)
	}
	if err != nil {
		return groupError(err)
	}
	s.changed(ctx, chatID)
	return nil
}

func (s *Service) UserReady(ctx context.Context, userID int64) {
	ev, ok := s.d.Notifier.(UserEvents)
	if !ok {
		return
	}
	chats, err := s.d.Store.Chats().HistoryPendingChats(ctx, userID)
	if err != nil {
		s.d.Log.WarnContext(ctx, "history requests", "error", err)
		return
	}
	for _, chatID := range chats {
		managers, err := s.d.Store.Chats().ReadyManagers(ctx, chatID)
		if err != nil {
			s.d.Log.WarnContext(ctx, "history request managers", "error", err, "chat_id", chatID)
			continue
		}
		managers = slices.DeleteFunc(managers, func(id int64) bool { return id == userID })
		if len(managers) > 0 {
			ev.UserEvent(ctx, EventHistoryRequested, chatID, map[string]string{"user_id": strconv.FormatInt(userID, 10)}, managers)
		}
	}
}

func (s *Service) MemberIDs(ctx context.Context, userID, chatID int64) ([]int64, error) {
	if err := s.requireGroupMember(ctx, userID, chatID); err != nil {
		return nil, err
	}
	chat, err := s.d.Store.Chats().Get(ctx, chatID)
	if err != nil {
		return nil, notFoundOr(err)
	}
	if chat.Type != postgres.ChatGroup || !chat.Encrypted() {
		return nil, fmt.Errorf("%w: only for end-to-end encrypted groups", ErrConflict)
	}
	ps, err := s.d.Store.Chats().Participants(ctx, chatID)
	if err != nil {
		return nil, unavailable(err)
	}
	ids := make([]int64, len(ps))
	for i, p := range ps {
		ids[i] = p.UserID
	}
	slices.Sort(ids)
	return ids, nil
}

func (s *Service) SetHistoryForLinkJoins(ctx context.Context, userID, chatID int64, on bool) (GroupView, error) {
	if err := s.allow(ctx, userID, moderation.ManageGroup, 0); err != nil {
		return GroupView{}, err
	}
	chat, err := s.d.Store.Chats().Get(ctx, chatID)
	if err != nil {
		return GroupView{}, notFoundOr(err)
	}
	if chat.IsChannel() {
		return GroupView{}, fmt.Errorf("%w: history_for_link_joins is for groups, not channels", ErrInvalid)
	}
	if err := s.d.Store.Chats().SetHistoryForLinkJoinsAs(ctx, chatID, userID, on); err != nil {
		return GroupView{}, groupError(err)
	}
	s.changed(ctx, chatID)
	return s.group(ctx, userID, chatID)
}

func (s *Service) e2eeReady(ctx context.Context, userIDs []int64) (map[int64]bool, error) {
	if len(userIDs) == 0 {
		return map[int64]bool{}, nil
	}
	ready, err := s.d.E2EE.ReadyUsers(ctx, userIDs)
	if err != nil {
		return nil, unavailable(err)
	}
	return ready, nil
}

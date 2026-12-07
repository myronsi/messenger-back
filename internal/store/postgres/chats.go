package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/myronsi/messenger-back/internal/store/postgres/sqlcdb"
)

type chatRepo struct{ s *Store }

var _ ChatRepository = chatRepo{}

func chatFrom(c sqlcdb.Chat) Chat {
	return Chat{
		ID:          c.ID,
		Type:        ChatType(c.Type),
		Name:        c.Name,
		Description: c.Description,
		AvatarURL:   c.AvatarUrl,

		AvatarAttachmentID: c.AvatarAttachmentID,
		CreatedBy:          c.CreatedBy,
		CreatedAt:          c.CreatedAt,
		UpdatedAt:          c.UpdatedAt,
		LastMessageID:      c.LastMessageID,
		LastActivityAt:     c.LastActivityAt,

		ClearedBeforeMessageID: c.ClearedBeforeMessageID,
		Background:             backgroundFrom(c.BackgroundKind, c.BackgroundAttachmentID, c.BackgroundPreset, c.BackgroundColors),
		PublicName:             c.PublicName,
		GroupMode:              GroupMode(c.GroupMode),
		CommentsEnabled:        c.CommentsEnabled,
		CommentSlowMode:        int(c.CommentSlowMode),
		Category:               c.Category,
		Tags:                   c.Tags,
		Sensitive:              c.Sensitive,
		Recommendable:          c.Recommendable,
		SignPosts:              c.SignPosts,
		SuspendedAt:            c.SuspendedAt,
		StaffSensitive:         c.StaffSensitive,
		PublicNameLocked:       c.PublicNameLocked,
		EncryptedSince:         c.EncryptedSince,
		EncryptedUntil:         c.EncryptedUntil,
		HistoryForLinkJoins:    c.HistoryForLinkJoins,
	}
}

func participantFrom(p sqlcdb.Participant) Participant {
	return Participant{
		ChatID:            p.ChatID,
		UserID:            p.UserID,
		Role:              Role(p.Role),
		LastReadMessageID: p.LastReadMessageID,
		LastReadAt:        p.LastReadAt,
		JoinedAt:          p.JoinedAt,
		IsRequest:         p.IsRequest,
		Engaged:           p.Engaged,
		NotifyComments:    p.NotifyComments,
		HistoryPending:    p.HistoryPending,
	}
}

func (r chatRepo) CreateDirect(ctx context.Context, creatorID, otherID int64) (Chat, bool, error) {
	chat, created, _, err := r.OpenDirect(ctx, creatorID, otherID, false, false, nil)
	return chat, created, err
}

func (r chatRepo) OpenDirect(ctx context.Context, creatorID, otherID int64, otherAsRequest, ready bool, want *bool) (Chat, bool, []ApprovalRequest, error) {
	var (
		chat    Chat
		created bool
		closed  []ApprovalRequest
	)
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		var err error
		chat, created, closed, err = createDirect(ctx, q, creatorID, otherID, ready, nil, want)
		if err != nil || !created || !otherAsRequest || creatorID == otherID {
			return err
		}
		for _, req := range closed {
			if req.RequesterID == otherID {
				return nil
			}
		}
		return q.MarkChatRequest(ctx, sqlcdb.MarkChatRequestParams{ChatID: chat.ID, UserID: otherID})
	})
	if err != nil {
		return Chat{}, false, nil, err
	}
	return chat, created, closed, nil
}

func directKey(a, b int64) string { return fmt.Sprintf("%d:%d", min(a, b), max(a, b)) }

// createDirect returns the pair's chat, creating it with both participants inside the caller's transaction,
// and closes the pair's pending direct-message requests (returned, so their messages can be sent).
var ErrStartMode = errors.New("the chat's encryption does not match the first message")

func DirectStartsEncrypted(reqs []ApprovalRequest, ready bool) (*int64, bool) {
	var reserved *int64
	plain := false
	for _, r := range reqs {
		if reserved == nil && r.ReservedChatID != nil {
			reserved = r.ReservedChatID
		}
		if r.MessageText != nil && strings.TrimSpace(*r.MessageText) != "" {
			plain = true
		}
	}
	return reserved, reserved != nil || (ready && !plain)
}

func createDirect(ctx context.Context, q *sqlcdb.Queries, creatorID, otherID int64, ready bool, approved *ApprovalRequest, want *bool) (Chat, bool, []ApprovalRequest, error) {
	key := directKey(creatorID, otherID)
	if err := q.LockDirectPair(ctx, key); err != nil {
		return Chat{}, false, nil, err
	}
	pending, err := q.LockPendingDirectRequests(ctx, sqlcdb.LockPendingDirectRequestsParams{A: creatorID, B: otherID})
	if err != nil {
		return Chat{}, false, nil, err
	}
	closed := make([]ApprovalRequest, len(pending))
	now := time.Now()
	for i, p := range pending {
		closed[i] = requestFrom(p)
		closed[i].Status, closed[i].RespondedAt = RequestApproved, &now
	}
	reqs := closed
	if approved != nil {
		reqs = append([]ApprovalRequest{*approved}, closed...)
	}
	reserved, encrypted := DirectStartsEncrypted(reqs, ready)
	created := true
	row, err := q.InsertDirectChat(ctx, sqlcdb.InsertDirectChatParams{
		ID: reserved, DirectKey: &key, CreatedBy: &creatorID, Encrypted: encrypted,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The pair has a chat already (possibly committed a moment ago by a concurrent call).
		row, err = q.GetDirectChat(ctx, &key)
		created = false
	}
	if err != nil {
		return Chat{}, false, nil, err
	}
	if want != nil && *want != chatFrom(row).Encrypted() {
		return Chat{}, false, nil, ErrStartMode
	}
	if created {
		members := []int64{min(creatorID, otherID), max(creatorID, otherID)}
		if creatorID == otherID {
			members = members[:1]
		}
		for _, uid := range members {
			if _, err := q.AddParticipant(ctx, sqlcdb.AddParticipantParams{ChatID: row.ID, UserID: uid, Role: string(RoleMember), Engaged: false}); err != nil {
				return Chat{}, false, nil, err
			}
		}
	} else if err := q.UnhideChat(ctx, sqlcdb.UnhideChatParams{ChatID: row.ID, UserID: creatorID}); err != nil {
		return Chat{}, false, nil, err
	}
	if err := q.CloseDirectRequests(ctx, sqlcdb.CloseDirectRequestsParams{A: creatorID, B: otherID}); err != nil {
		return Chat{}, false, nil, err
	}
	return chatFrom(row), created, closed, nil
}

func (r chatRepo) CreateGroup(ctx context.Context, g NewGroup) (Chat, error) {
	var chat Chat
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		row, err := q.InsertGroupChat(ctx, sqlcdb.InsertGroupChatParams{
			Name: &g.Name, Description: g.Description, AvatarUrl: g.AvatarURL, CreatedBy: &g.OwnerID,
			GroupMode: string(cmp.Or(g.Mode, ModeGroup)), Encrypted: g.Encrypted,
		})
		if err != nil {
			return err
		}
		if _, err := q.AddParticipant(ctx, sqlcdb.AddParticipantParams{ChatID: row.ID, UserID: g.OwnerID, Role: string(RoleOwner), Engaged: true}); err != nil {
			return err
		}
		members := slices.Clone(g.MemberIDs)
		slices.Sort(members)
		for i, uid := range members {
			if uid == g.OwnerID || (i > 0 && members[i-1] == uid) {
				continue
			}
			if _, err := q.AddParticipant(ctx, sqlcdb.AddParticipantParams{ChatID: row.ID, UserID: uid, Role: string(RoleMember), Engaged: false}); err != nil {
				return err
			}
		}
		chat = chatFrom(row)
		return nil
	})
	if err != nil {
		return Chat{}, err
	}
	return chat, nil
}

func (r chatRepo) Get(ctx context.Context, id int64) (Chat, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	c, err := r.s.q.GetChat(ctx, id)
	if err != nil {
		return Chat{}, mapError(err)
	}
	return chatFrom(c), nil
}

func (r chatRepo) Encrypt(ctx context.Context, id int64) (Chat, bool, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	var c sqlcdb.Chat
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		var err error
		if c, err = q.EncryptChat(ctx, id); err != nil {
			return err
		}
		return q.DeleteChatUnsentMessages(ctx, id)
	})
	if err == nil {
		return chatFrom(c), true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Chat{}, false, mapError(err)
	}
	c, err = r.s.q.GetChat(ctx, id)
	if err != nil {
		return Chat{}, false, mapError(err)
	}
	if c.EncryptedSince == nil {
		return Chat{}, false, ErrConflict
	}
	return chatFrom(c), false, nil
}

func (r chatRepo) ListForUser(ctx context.Context, userID int64, limit int) ([]Chat, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListUserChats(ctx, sqlcdb.ListUserChatsParams{UserID: userID, MaxRows: clampLimit(limit)})
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]Chat, len(rows))
	for i, c := range rows {
		out[i] = chatFrom(c)
	}
	return out, nil
}

func (r chatRepo) Participants(ctx context.Context, chatID int64) ([]Participant, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListParticipants(ctx, chatID)
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]Participant, len(rows))
	for i, p := range rows {
		out[i] = participantFrom(p)
	}
	return out, nil
}

func (r chatRepo) Participant(ctx context.Context, chatID, userID int64) (Participant, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	p, err := r.s.q.GetParticipant(ctx, sqlcdb.GetParticipantParams{ChatID: chatID, UserID: userID})
	if err != nil {
		return Participant{}, mapError(err)
	}
	return participantFrom(p), nil
}

// lockGroup locks the chat row, so membership changes of one group run one after another.
func lockGroup(ctx context.Context, q *sqlcdb.Queries, chatID int64) error {
	c, err := q.LockChat(ctx, chatID)
	if err != nil {
		return err
	}
	if ChatType(c.Type) != ChatGroup {
		return ErrNotGroup
	}
	return nil
}

func (r chatRepo) AddMember(ctx context.Context, chatID, userID int64) error {
	return r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		// User before chat, like DeleteAccount: the insert would otherwise take the user lock while holding the chat.
		if _, err := q.LockUserShared(ctx, userID); err != nil {
			return err
		}
		if err := lockGroup(ctx, q, chatID); err != nil {
			return err
		}
		_, err := q.AddParticipant(ctx, sqlcdb.AddParticipantParams{ChatID: chatID, UserID: userID, Role: string(RoleMember), Engaged: false})
		return err
	})
}

func (r chatRepo) RemoveMember(ctx context.Context, chatID, userID int64) error {
	return r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := lockGroup(ctx, q, chatID); err != nil {
			return err
		}
		p, err := q.LockParticipant(ctx, sqlcdb.LockParticipantParams{ChatID: chatID, UserID: userID})
		if err != nil {
			return err
		}
		if Role(p.Role) == RoleOwner {
			return ErrOwnerMustTransfer
		}
		_, err = q.RemoveParticipant(ctx, sqlcdb.RemoveParticipantParams{ChatID: chatID, UserID: userID})
		return err
	})
}

func (r chatRepo) SetRole(ctx context.Context, chatID, userID int64, role Role) error {
	switch role {
	case RoleAdmin, RoleModerator, RoleMember:
	default:
		return fmt.Errorf("%w: role must be admin, moderator or member", ErrInvalid)
	}
	return r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := lockGroup(ctx, q, chatID); err != nil {
			return err
		}
		p, err := q.LockParticipant(ctx, sqlcdb.LockParticipantParams{ChatID: chatID, UserID: userID})
		if err != nil {
			return err
		}
		if Role(p.Role) == RoleOwner {
			return ErrOwnerMustTransfer
		}
		return setRole(ctx, q, chatID, userID, role)
	})
}

func (r chatRepo) TransferOwnership(ctx context.Context, chatID, fromID, toID int64) error {
	if fromID == toID {
		return fmt.Errorf("%w: the new owner must be someone else", ErrInvalid)
	}
	return r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := lockUsersShared(ctx, q, fromID, toID); err != nil {
			return err
		}
		if err := lockGroup(ctx, q, chatID); err != nil {
			return err
		}
		from, err := q.LockParticipant(ctx, sqlcdb.LockParticipantParams{ChatID: chatID, UserID: fromID})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && Role(from.Role) != RoleOwner) {
			return ErrNotOwner
		}
		if err != nil {
			return err
		}
		if _, err := q.LockParticipant(ctx, sqlcdb.LockParticipantParams{ChatID: chatID, UserID: toID}); err != nil {
			return err
		}
		// Demote first: a group has at most one owner at any moment.
		if err := setRole(ctx, q, chatID, fromID, RoleAdmin); err != nil {
			return err
		}
		if err := setRole(ctx, q, chatID, toID, RoleOwner); err != nil {
			return err
		}
		return addRoleEvent(ctx, q, chatID, fromID, toID, RoleOwner)
	})
}

func (r chatRepo) MarkEngaged(ctx context.Context, chatID, userID int64) error {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	return mapError(r.s.q.MarkEngaged(ctx, sqlcdb.MarkEngagedParams{ChatID: chatID, UserID: userID}))
}

func (r chatRepo) MarkRead(ctx context.Context, chatID, userID, messageID int64) (bool, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	n, err := r.s.q.MarkRead(ctx, sqlcdb.MarkReadParams{ChatID: chatID, UserID: userID, MessageID: messageID})
	if err != nil {
		return false, mapError(err)
	}
	if n > 0 {
		return true, nil
	}
	// Nothing changed: the marker was already further, or the user is not in the chat.
	if _, err := r.s.q.GetParticipant(ctx, sqlcdb.GetParticipantParams{ChatID: chatID, UserID: userID}); err != nil {
		return false, mapError(err)
	}
	return false, nil
}

func (r chatRepo) StaleDeletions(ctx context.Context, olderThan time.Duration, limit int) ([]ChatDeletion, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListStaleChatDeletions(ctx, sqlcdb.ListStaleChatDeletionsParams{Before: time.Now().Add(-olderThan), MaxRows: clampLimit(limit)})
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]ChatDeletion, len(rows))
	for i, row := range rows {
		out[i] = ChatDeletion{ChatID: row.ChatID, DeletedAt: row.DeletedAt}
	}
	return out, nil
}

func (r chatRepo) MarkDeletionEmitted(ctx context.Context, chatID int64) error {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	return mapError(r.s.q.MarkChatDeletionEmitted(ctx, chatID))
}

func (r chatRepo) MessagesDeleted(ctx context.Context, chatID int64) error {
	return r.deletionDone(ctx, chatID, true, false)
}

func (r chatRepo) SearchDropped(ctx context.Context, chatID int64) error {
	return r.deletionDone(ctx, chatID, false, true)
}

func (r chatRepo) deletionDone(ctx context.Context, chatID int64, messages, search bool) error {
	return mapError(r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := q.MarkChatDeletionDone(ctx, sqlcdb.MarkChatDeletionDoneParams{ChatID: chatID, Messages: messages, Search: search}); err != nil {
			return err
		}
		return q.DeleteFinishedChatDeletion(ctx, chatID)
	}))
}

func (r chatRepo) Delete(ctx context.Context, chatID int64) ([]string, error) {
	var keys []string
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		// Lock first so attachments added concurrently are listed or rejected, never orphaned.
		if _, err := q.LockChat(ctx, chatID); err != nil {
			return mapError(err)
		}
		var err error
		if keys, err = q.ListAttachmentKeysOfChats(ctx, []int64{chatID}); err != nil {
			return err
		}
		n, err := q.DeleteChat(ctx, chatID)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return keys, nil
}

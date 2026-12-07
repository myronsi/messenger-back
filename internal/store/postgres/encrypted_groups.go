package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/myronsi/messenger-back/internal/store/postgres/sqlcdb"
)

var ErrChatPublic = errors.New("the group has a public name")

type EncryptionPreview struct {
	Chat     Chat
	Members  int
	NotReady int
}

func (r chatRepo) EncryptGroupAs(ctx context.Context, chatID, actorID int64) (Chat, bool, []int64, error) {
	var (
		chat     Chat
		switched bool
		notReady []int64
	)
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		switched, notReady = false, nil
		if err := actingIn(ctx, q, chatID, actorID, []Role{RoleOwner}); err != nil {
			return err
		}
		c, err := q.GetChat(ctx, chatID)
		if err != nil {
			return err
		}
		chat = chatFrom(c)
		switch {
		case chat.EncryptedUntil != nil:
			return ErrConflict
		case chat.EncryptedSince != nil:
			return nil
		case chat.IsChannel():
			return ErrConflict
		case chat.PublicName != nil:
			return ErrChatPublic
		}
		n, err := q.CountChatMembers(ctx, chatID)
		if err != nil {
			return err
		}
		if int(n) > MaxEncryptedGroupMembers {
			return ErrGroupFull
		}
		ready, err := q.IsE2EEReady(ctx, actorID)
		if err != nil {
			return err
		}
		if !ready {
			return ErrE2EENotReady
		}
		c, err = q.EncryptGroupChat(ctx, chatID)
		if err != nil {
			return err
		}
		chat, switched = chatFrom(c), true
		if err := q.DeleteChatUnsentMessages(ctx, chatID); err != nil {
			return err
		}
		notReady, err = q.ListNotReadyMembers(ctx, chatID)
		if err != nil {
			return err
		}
		if len(notReady) > 0 {
			if _, err := q.MarkHistoryPending(ctx, sqlcdb.MarkHistoryPendingParams{ChatID: chatID, UserIds: notReady}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Chat{}, false, nil, mapError(err)
	}
	return chat, switched, notReady, nil
}

func (r chatRepo) EncryptionPreview(ctx context.Context, chatID int64) (EncryptionPreview, error) {
	var out EncryptionPreview
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		c, err := q.GetChat(ctx, chatID)
		if err != nil {
			return err
		}
		n, err := q.CountChatMembers(ctx, chatID)
		if err != nil {
			return err
		}
		notReady, err := q.ListNotReadyMembers(ctx, chatID)
		if err != nil {
			return err
		}
		out = EncryptionPreview{Chat: chatFrom(c), Members: int(n), NotReady: len(notReady)}
		return nil
	})
	return out, mapError(err)
}

func (r chatRepo) DisableEncryptionAs(ctx context.Context, chatID, actorID int64) (Chat, bool, error) {
	var (
		chat     Chat
		switched bool
	)
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		switched = false
		if err := actingIn(ctx, q, chatID, actorID, []Role{RoleOwner}); err != nil {
			return err
		}
		c, err := q.DisableGroupEncryption(ctx, chatID)
		if errors.Is(err, pgx.ErrNoRows) {
			cur, err := q.GetChat(ctx, chatID)
			if err != nil {
				return err
			}
			chat = chatFrom(cur)
			if chat.EncryptedUntil == nil {
				return ErrConflict
			}
			return nil
		}
		if err != nil {
			return err
		}
		chat, switched = chatFrom(c), true
		_, err = q.ClearAllHistoryPending(ctx, chatID)
		return err
	})
	if err != nil {
		return Chat{}, false, mapError(err)
	}
	return chat, switched, nil
}

func (r chatRepo) E2EEReady(ctx context.Context, userID int64) (bool, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	ok, err := r.s.q.IsE2EEReady(ctx, userID)
	return ok, mapError(err)
}

func (r chatRepo) HistoryRequests(ctx context.Context, chatID int64) ([]int64, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	ids, err := r.s.q.ListReadyHistoryPending(ctx, chatID)
	return ids, mapError(err)
}

func (r chatRepo) HistoryDoneAs(ctx context.Context, chatID, actorID, userID int64) error {
	return mapError(r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := actingIn(ctx, q, chatID, actorID, managers); err != nil {
			return err
		}
		n, err := q.ClearHistoryPending(ctx, sqlcdb.ClearHistoryPendingParams{ChatID: chatID, UserID: userID})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrConflict
		}
		return nil
	}))
}

func (r chatRepo) HistoryPendingChats(ctx context.Context, userID int64) ([]int64, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	ids, err := r.s.q.ListHistoryPendingChats(ctx, userID)
	return ids, mapError(err)
}

func (r chatRepo) ReadyManagers(ctx context.Context, chatID int64) ([]int64, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	ids, err := r.s.q.ListReadyManagers(ctx, chatID)
	return ids, mapError(err)
}

func (r chatRepo) SetHistoryForLinkJoinsAs(ctx context.Context, chatID, actorID int64, on bool) error {
	return mapError(r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		if err := actingIn(ctx, q, chatID, actorID, managers); err != nil {
			return err
		}
		_, err := q.UpdateGroupInfo(ctx, sqlcdb.UpdateGroupInfoParams{ID: chatID, HistoryForLinkJoins: &on})
		return err
	}))
}

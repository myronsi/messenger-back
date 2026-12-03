package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/myronsi/messenger-back/internal/store/postgres/sqlcdb"
)

type ChannelStaffAction struct {
	ID         int64
	ChatID     int64
	Action     string
	ReasonCode string
	ReasonText string
	Detail     string
	StaffRef   *string
	CreatedAt  time.Time
}

type ChannelStaffChange struct {
	Action           string
	ReasonCode       string
	ReasonText       string
	Detail           string
	StaffRef         *string
	ClearPublicName  bool
	PublicNameLocked *bool
	Suspend          *bool
	StaffSensitive   *bool
	ClearCategory    bool
	RemoveTags       []string
}

type ChannelStaffRepository interface {
	Apply(ctx context.Context, chatID int64, c ChannelStaffChange) (before, after Chat, err error)
	Actions(ctx context.Context, chatID int64) ([]ChannelStaffAction, error)
}

func (s *Store) ChannelStaff() ChannelStaffRepository { return channelStaffRepo{s} }

type channelStaffRepo struct{ s *Store }

func (r channelStaffRepo) Apply(ctx context.Context, chatID int64, c ChannelStaffChange) (Chat, Chat, error) {
	var before, after Chat
	err := r.s.inTx(ctx, func(ctx context.Context, q *sqlcdb.Queries) error {
		locked, err := q.LockChat(ctx, chatID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		before = chatFrom(locked)
		if !before.IsChannel() {
			return ErrNotFound
		}
		tags := c.RemoveTags
		if tags == nil {
			tags = []string{}
		}
		row, err := q.StaffUpdateChannel(ctx, sqlcdb.StaffUpdateChannelParams{
			ID: chatID, ClearPublicName: c.ClearPublicName, PublicNameLocked: c.PublicNameLocked, Suspend: c.Suspend,
			StaffSensitive: c.StaffSensitive, ClearCategory: c.ClearCategory, RemoveTags: tags,
		})
		if err != nil {
			return err
		}
		after = chatFrom(row)
		return q.AddChannelStaffAction(ctx, sqlcdb.AddChannelStaffActionParams{
			ChatID: chatID, Action: c.Action, ReasonCode: c.ReasonCode, ReasonText: c.ReasonText, Detail: c.Detail, StaffRef: c.StaffRef,
		})
	})
	return before, after, mapError(err)
}

func (r channelStaffRepo) Actions(ctx context.Context, chatID int64) ([]ChannelStaffAction, error) {
	ctx, cancel := r.s.call(ctx)
	defer cancel()
	rows, err := r.s.q.ListChannelStaffActions(ctx, chatID)
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]ChannelStaffAction, len(rows))
	for i, a := range rows {
		out[i] = ChannelStaffAction{
			ID: a.ID, ChatID: a.ChatID, Action: a.Action, ReasonCode: a.ReasonCode, ReasonText: a.ReasonText,
			Detail: a.Detail, StaffRef: a.StaffRef, CreatedAt: a.CreatedAt,
		}
	}
	return out, nil
}

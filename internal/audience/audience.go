package audience

import (
	"context"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

type Gate struct{}

func (g Gate) MaySee(ctx context.Context, viewerID int64, chat postgres.Chat) (bool, error) {
	if !chat.IsSensitive() {
		return true, nil
	}
	return g.adult(ctx, viewerID)
}

func (Gate) adult(context.Context, int64) (bool, error) {
	return true, nil
}

package e2ee

import (
	"context"
	"errors"

	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func (s *Service) Ready(ctx context.Context, userIDs []int64) (bool, error) {
	if len(userIDs) == 0 {
		return false, nil
	}
	keys, err := s.repo.CrossSigningKeys(ctx, userIDs)
	if err != nil {
		return false, err
	}
	master := make(map[int64]bool, len(userIDs))
	for _, k := range keys {
		if k.Usage == "master" {
			master[k.UserID] = true
		}
	}
	for _, id := range userIDs {
		if !master[id] {
			return false, nil
		}
		_, err := s.repo.CurrentBackup(ctx, id)
		if errors.Is(err, postgres.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	return true, nil
}

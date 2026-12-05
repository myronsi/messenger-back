package e2ee

import (
	"context"
	"slices"
)

func (s *Service) Ready(ctx context.Context, userIDs []int64) (bool, error) {
	if len(userIDs) == 0 {
		return false, nil
	}
	ready, err := s.ReadyUsers(ctx, userIDs)
	if err != nil {
		return false, err
	}
	for _, id := range userIDs {
		if !ready[id] {
			return false, nil
		}
	}
	return true, nil
}

func (s *Service) ReadyUsers(ctx context.Context, userIDs []int64) (map[int64]bool, error) {
	ids := slices.Clone(userIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	found, err := s.repo.ReadyUsers(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(found))
	for _, id := range found {
		out[id] = true
	}
	return out, nil
}

func (s *Service) OnReady(hook func(ctx context.Context, userID int64)) {
	s.onReady = hook
}

func (s *Service) maybeReady(ctx context.Context, userID int64) {
	if s.onReady == nil {
		return
	}
	ready, err := s.Ready(ctx, []int64{userID})
	if err != nil {
		s.log.WarnContext(ctx, "e2ee readiness after setup", "error", err)
		return
	}
	if ready {
		s.onReady(context.WithoutCancel(ctx), userID)
	}
}

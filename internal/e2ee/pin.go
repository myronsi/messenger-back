package e2ee

import (
	"context"
	"fmt"
	"strings"
)

func (s *Service) CheckServerName(ctx context.Context) error {
	userID, found, err := s.repo.AnyDeviceUserID(ctx)
	if err != nil {
		return fmt.Errorf("e2ee: read a stored device key: %w", err)
	}
	if !found {
		return nil
	}
	_, stored, ok := strings.Cut(strings.TrimPrefix(userID, "@"), ":")
	if !ok || stored != s.cfg.ServerName {
		return fmt.Errorf("e2ee: E2EE_SERVER_NAME is %q but the stored device keys belong to server %q (user id %q); the name must never change once keys exist", s.cfg.ServerName, stored, userID)
	}
	return nil
}

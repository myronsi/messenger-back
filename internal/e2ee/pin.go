package e2ee

import (
	"context"
	"fmt"
	"strings"
)

func (s *Service) CheckServerName(ctx context.Context) error {
	names, err := s.repo.StoredServerNames(ctx)
	if err != nil {
		return fmt.Errorf("e2ee: read the stored keys: %w", err)
	}
	var other []string
	for _, name := range names {
		if name != s.cfg.ServerName {
			other = append(other, fmt.Sprintf("%q", name))
		}
	}
	if len(other) > 0 {
		return fmt.Errorf("e2ee: E2EE_SERVER_NAME is %q but stored device or cross-signing keys belong to server %s; the name must never change once keys exist", s.cfg.ServerName, strings.Join(other, ", "))
	}
	return nil
}

package redis

import (
	"context"
	"errors"
	"fmt"

	goredis "github.com/redis/go-redis/v9"
)

type Marker struct {
	rdb Client
	key string
}

func NewMarker(rdb Client, prefix, key string) *Marker {
	return &Marker{rdb: rdb, key: prefix + key}
}

func (m *Marker) IsSet(ctx context.Context) (bool, error) {
	err := m.rdb.Get(ctx, m.key).Err()
	if errors.Is(err, goredis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("marker %s: %w", m.key, err)
	}
	return true, nil
}

func (m *Marker) Set(ctx context.Context) error {
	if err := m.rdb.Set(ctx, m.key, 1, 0).Err(); err != nil {
		return fmt.Errorf("marker %s: %w", m.key, err)
	}
	return nil
}

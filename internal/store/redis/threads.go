package redis

import (
	"context"
	"fmt"
	"strconv"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

const ThreadViewTTL = 2 * time.Minute

type ThreadWatch struct {
	rdb    goredis.UniversalClient
	prefix string
	ttl    time.Duration
	now    func() time.Time
}

func NewThreadWatch(rdb goredis.UniversalClient, prefix string) *ThreadWatch {
	return &ThreadWatch{rdb: rdb, prefix: prefix, ttl: ThreadViewTTL, now: time.Now}
}

func (w *ThreadWatch) key(chatID, rootID int64) string {
	return fmt.Sprintf("%sthread:%d:%d", w.prefix, chatID, rootID)
}

func (w *ThreadWatch) Open(ctx context.Context, chatID, rootID, userID int64) error {
	now := w.now()
	key := w.key(chatID, rootID)
	pipe := w.rdb.TxPipeline()
	pipe.ZRemRangeByScore(ctx, key, "-inf", strconv.FormatInt(now.UnixMilli(), 10))
	pipe.ZAdd(ctx, key, goredis.Z{Score: float64(now.Add(w.ttl).UnixMilli()), Member: strconv.FormatInt(userID, 10)})
	pipe.PExpire(ctx, key, w.ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("open thread: %w", err)
	}
	return nil
}

func (w *ThreadWatch) Close(ctx context.Context, chatID, rootID, userID int64) error {
	if err := w.rdb.ZRem(ctx, w.key(chatID, rootID), strconv.FormatInt(userID, 10)).Err(); err != nil {
		return fmt.Errorf("close thread: %w", err)
	}
	return nil
}

func (w *ThreadWatch) Viewers(ctx context.Context, chatID, rootID int64) ([]int64, error) {
	members, err := w.rdb.ZRangeByScore(ctx, w.key(chatID, rootID), &goredis.ZRangeBy{
		Min: "(" + strconv.FormatInt(w.now().UnixMilli(), 10), Max: "+inf",
	}).Result()
	if err != nil {
		return nil, fmt.Errorf("thread viewers: %w", err)
	}
	out := make([]int64, 0, len(members))
	for _, m := range members {
		if id, err := strconv.ParseInt(m, 10, 64); err == nil {
			out = append(out, id)
		}
	}
	return out, nil
}

type SlowMode struct {
	rdb    goredis.UniversalClient
	prefix string
}

func NewSlowMode(rdb goredis.UniversalClient, prefix string) *SlowMode {
	return &SlowMode{rdb: rdb, prefix: prefix}
}

func (s *SlowMode) Allow(ctx context.Context, chatID, userID int64, every time.Duration) (bool, error) {
	ok, err := s.rdb.SetNX(ctx, fmt.Sprintf("%sslow:%d:%d", s.prefix, chatID, userID), 1, every).Result()
	if err != nil {
		return false, fmt.Errorf("slow mode: %w", err)
	}
	return ok, nil
}

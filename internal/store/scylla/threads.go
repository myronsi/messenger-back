package scylla

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/gocql/gocql"

	"github.com/myronsi/messenger-back/internal/ids"
)

const insertThreadMessage = `INSERT INTO thread_messages (chat_id, lane_id, bucket, thread_root_id, parent_id, ` + messageColumns +
	`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

func (r *Messages) insertThreadMessage(ctx context.Context, sess *gocql.Session, m Message, bucket int) error {
	if m.Type == TypeSystem {
		return errors.New("insert message: a comment cannot be a system message")
	}
	root, lane := *m.ThreadRootID, m.Lane()
	ts := m.CreatedAt.UnixMicro()
	writes := []struct {
		stmt string
		args []any
	}{
		{`INSERT INTO thread_buckets (chat_id, lane_id, bucket) VALUES (?, ?, ?) USING TIMESTAMP ?`, []any{m.ChatID, lane, bucket, ts}},
		{`INSERT INTO chat_threads (chat_id, root_id) VALUES (?, ?) USING TIMESTAMP ?`, []any{m.ChatID, root, ts}},
		{`INSERT INTO thread_lanes (chat_id, root_id, lane_id) VALUES (?, ?, ?) USING TIMESTAMP ?`, []any{m.ChatID, root, lane, ts}},
		{`INSERT INTO message_locations (message_id, chat_id, bucket, lane_id, root_id) VALUES (?, ?, ?, ?, ?) USING TTL ? AND TIMESTAMP ?`,
			[]any{m.ID, m.ChatID, bucket, lane, root, int(provisionalLocationTTL.Seconds()), ts}},
	}
	var wg sync.WaitGroup
	errs := make([]error, len(writes))
	for i, w := range writes {
		wg.Go(func() {
			errs[i] = sess.Query(w.stmt, w.args...).WithContext(ctx).Idempotent(true).Exec()
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("insert comment: %w", err)
	}
	values := insertValues(m, bucket)
	args := append([]any{m.ChatID, lane, bucket, root, m.ParentID}, values[2:]...)
	if err := sess.Query(insertThreadMessage+` USING TIMESTAMP ?`, append(args, ts)...).WithContext(ctx).Idempotent(true).Exec(); err != nil {
		return fmt.Errorf("insert comment: %w", err)
	}
	err := sess.Query(`INSERT INTO message_locations (message_id, chat_id, bucket, lane_id, root_id) VALUES (?, ?, ?, ?, ?) USING TIMESTAMP ?`,
		m.ID, m.ChatID, bucket, lane, root, ts+1).WithContext(ctx).Idempotent(true).Exec()
	if err != nil {
		return fmt.Errorf("insert comment: %w", err)
	}
	return nil
}

func (r *Messages) laneOf(ctx context.Context, sess *gocql.Session, chatID, messageID int64) (int64, error) {
	var chat int64
	var lane *int64
	err := sess.Query(`SELECT chat_id, lane_id FROM message_locations WHERE message_id = ?`, messageID).WithContext(ctx).Scan(&chat, &lane)
	if errors.Is(err, gocql.ErrNotFound) || (err == nil && (chat != chatID || lane == nil || *lane == 0)) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("locate comment: %w", err)
	}
	return *lane, nil
}

func (r *Messages) getThreadMessage(ctx context.Context, sess *gocql.Session, chatID, messageID int64, bucket int) (Message, place, error) {
	lane, err := r.laneOf(ctx, sess, chatID, messageID)
	if err != nil {
		return Message{}, place{}, err
	}
	iter := sess.Query(`SELECT `+threadSelectColumns+` FROM thread_messages WHERE chat_id = ? AND lane_id = ? AND bucket = ? AND message_id = ?`,
		chatID, lane, bucket, messageID).WithContext(ctx).Iter()
	m, ok := scanThreadMessage(chatID, iter.Scan)
	if err := iter.Close(); err != nil {
		return Message{}, place{}, fmt.Errorf("get comment: %w", err)
	}
	if !ok || m.Type == "" {
		return Message{}, place{}, ErrNotFound
	}
	return m, place{bucket: bucket, lane: lane}, nil
}

func (r *Messages) threadMessages(ctx context.Context, sess *gocql.Session, chatID int64, missing []int64) (map[int64]Message, error) {
	var (
		mu     sync.Mutex
		byLane = map[place][]int64{}
	)
	err := each(ctx, missing, func(ctx context.Context, id int64) error {
		lane, err := r.laneOf(ctx, sess, chatID, id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		p := place{bucket: BucketOf(ids.Time(id)), lane: lane}
		mu.Lock()
		byLane[p] = append(byLane[p], id)
		mu.Unlock()
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := map[int64]Message{}
	type chunk struct {
		p   place
		ids []int64
	}
	var chunks []chunk
	for p, list := range byLane {
		for _, c := range chunked(list) {
			chunks = append(chunks, chunk{p, c})
		}
	}
	err = each(ctx, chunks, func(ctx context.Context, c chunk) error {
		iter := sess.Query(`SELECT `+threadSelectColumns+` FROM thread_messages WHERE chat_id = ? AND lane_id = ? AND bucket = ? AND message_id IN ?`,
			chatID, c.p.lane, c.p.bucket, c.ids).WithContext(ctx).Iter()
		var rows []Message
		for {
			m, ok := scanThreadMessage(chatID, iter.Scan)
			if !ok {
				break
			}
			if m.Type != "" {
				rows = append(rows, m)
			}
		}
		if err := iter.Close(); err != nil {
			return err
		}
		mu.Lock()
		for _, m := range rows {
			out[m.ID] = m
		}
		mu.Unlock()
		return nil
	})
	return out, err
}

func (r *Messages) deleteThreads(ctx context.Context, sess *gocql.Session, chatID, upTo int64) error {
	lctx, cancel := context.WithTimeout(ctx, r.timeout)
	iter := sess.Query(`SELECT root_id FROM chat_threads WHERE chat_id = ?`, chatID).WithContext(lctx).Iter()
	var roots []int64
	var root int64
	for iter.Scan(&root) {
		if upTo == 0 || root <= upTo {
			roots = append(roots, root)
		}
	}
	err := iter.Close()
	cancel()
	if err != nil {
		return fmt.Errorf("delete threads: %w", err)
	}
	for _, root := range roots {
		if err := r.deleteThread(ctx, sess, chatID, root); err != nil {
			return fmt.Errorf("delete threads: %w", err)
		}
	}
	return nil
}

func (r *Messages) deleteThread(ctx context.Context, sess *gocql.Session, chatID, root int64) error {
	lctx, cancel := context.WithTimeout(ctx, r.timeout)
	iter := sess.Query(`SELECT lane_id FROM thread_lanes WHERE chat_id = ? AND root_id = ?`, chatID, root).WithContext(lctx).Iter()
	var lanes []int64
	var lane int64
	for iter.Scan(&lane) {
		lanes = append(lanes, lane)
	}
	err := iter.Close()
	cancel()
	if err != nil {
		return err
	}
	for _, lane := range lanes {
		if err := r.deleteLane(ctx, sess, chatID, lane); err != nil {
			return err
		}
	}
	ctx, cancel = context.WithTimeout(ctx, r.timeout)
	defer cancel()
	if err := sess.Query(`DELETE FROM thread_lanes WHERE chat_id = ? AND root_id = ?`, chatID, root).WithContext(ctx).Idempotent(true).Exec(); err != nil {
		return err
	}
	return sess.Query(`DELETE FROM chat_threads WHERE chat_id = ? AND root_id = ?`, chatID, root).WithContext(ctx).Idempotent(true).Exec()
}

func (r *Messages) deleteLane(ctx context.Context, sess *gocql.Session, chatID, lane int64) error {
	lctx, cancel := context.WithTimeout(ctx, r.timeout)
	iter := sess.Query(`SELECT bucket FROM thread_buckets WHERE chat_id = ? AND lane_id = ?`, chatID, lane).WithContext(lctx).Iter()
	var buckets []int
	var b int
	for iter.Scan(&b) {
		buckets = append(buckets, b)
	}
	err := iter.Close()
	cancel()
	if err != nil {
		return err
	}
	for _, b := range buckets {
		for {
			done, err := r.deleteLaneChunk(ctx, sess, chatID, lane, b)
			if err != nil {
				return err
			}
			if done {
				break
			}
		}
	}
	ctx, cancel = context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return sess.Query(`DELETE FROM thread_buckets WHERE chat_id = ? AND lane_id = ?`, chatID, lane).WithContext(ctx).Idempotent(true).Exec()
}

func (r *Messages) deleteLaneChunk(ctx context.Context, sess *gocql.Session, chatID, lane int64, b int) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	iter := sess.Query(`SELECT message_id FROM thread_messages WHERE chat_id = ? AND lane_id = ? AND bucket = ? LIMIT ?`, chatID, lane, b, deleteChunk).WithContext(ctx).Iter()
	var ids []int64
	var id int64
	for iter.Scan(&id) {
		ids = append(ids, id)
	}
	if err := iter.Close(); err != nil {
		return false, err
	}
	if len(ids) == 0 {
		err := sess.Query(`DELETE FROM thread_messages WHERE chat_id = ? AND lane_id = ? AND bucket = ?`, chatID, lane, b).WithContext(ctx).Idempotent(true).Exec()
		return err == nil, err
	}
	err := each(ctx, ids, func(ctx context.Context, id int64) error {
		return sess.Query(`DELETE FROM message_locations WHERE message_id = ?`, id).WithContext(ctx).Idempotent(true).Exec()
	})
	if err != nil {
		return false, err
	}
	err = sess.Query(`DELETE FROM thread_messages WHERE chat_id = ? AND lane_id = ? AND bucket = ? AND message_id >= ? AND message_id <= ?`,
		chatID, lane, b, ids[len(ids)-1], ids[0]).WithContext(ctx).Idempotent(true).Exec()
	return false, err
}

func (r *Messages) Lanes(ctx context.Context, chatID int64) ([]int64, error) {
	ctx, cancel, sess, err := r.session(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	iter := sess.Query(`SELECT root_id FROM chat_threads WHERE chat_id = ?`, chatID).WithContext(ctx).Iter()
	var roots []int64
	var root int64
	for iter.Scan(&root) {
		roots = append(roots, root)
	}
	if err := iter.Close(); err != nil {
		return nil, fmt.Errorf("thread lanes: %w", err)
	}
	var out []int64
	for _, root := range roots {
		iter := sess.Query(`SELECT lane_id FROM thread_lanes WHERE chat_id = ? AND root_id = ?`, chatID, root).WithContext(ctx).Iter()
		var lane int64
		for iter.Scan(&lane) {
			out = append(out, lane)
		}
		if err := iter.Close(); err != nil {
			return nil, fmt.Errorf("thread lanes: %w", err)
		}
	}
	return out, nil
}

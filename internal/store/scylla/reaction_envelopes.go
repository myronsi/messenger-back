package scylla

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gocql/gocql"
)

type EnvelopeReaction struct {
	ReactionID int64
	UserID     int64
	Envelope   string
	CreatedAt  time.Time
}

type ReactionCursor struct {
	UserID     int64
	ReactionID int64
}

func (r *Messages) AddReactionEnvelope(ctx context.Context, chatID, messageID int64, e EnvelopeReaction) error {
	ctx, cancel, sess, err := r.session(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	err = sess.Query(`INSERT INTO message_reaction_envelopes (chat_id, message_id, user_id, reaction_id, envelope, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		chatID, messageID, e.UserID, e.ReactionID, e.Envelope, e.CreatedAt).WithContext(ctx).Idempotent(true).Exec()
	if err != nil {
		return fmt.Errorf("add reaction envelope: %w", err)
	}
	return nil
}

func (r *Messages) RemoveReactionEnvelope(ctx context.Context, chatID, messageID, userID, reactionID int64) (bool, error) {
	ctx, cancel, sess, err := r.session(ctx)
	if err != nil {
		return false, err
	}
	defer cancel()
	var found int64
	err = sess.Query(`SELECT reaction_id FROM message_reaction_envelopes WHERE chat_id = ? AND message_id = ? AND user_id = ? AND reaction_id = ?`,
		chatID, messageID, userID, reactionID).WithContext(ctx).Scan(&found)
	if errors.Is(err, gocql.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find reaction envelope: %w", err)
	}
	err = sess.Query(`DELETE FROM message_reaction_envelopes WHERE chat_id = ? AND message_id = ? AND user_id = ? AND reaction_id = ?`,
		chatID, messageID, userID, reactionID).WithContext(ctx).Idempotent(true).Exec()
	if err != nil {
		return false, fmt.Errorf("remove reaction envelope: %w", err)
	}
	return true, nil
}

func (r *Messages) CountReactionEnvelopes(ctx context.Context, chatID, messageID, userID int64) (int, error) {
	ctx, cancel, sess, err := r.session(ctx)
	if err != nil {
		return 0, err
	}
	defer cancel()
	var n int64
	err = sess.Query(`SELECT COUNT(*) FROM message_reaction_envelopes WHERE chat_id = ? AND message_id = ? AND user_id = ?`,
		chatID, messageID, userID).WithContext(ctx).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count reaction envelopes: %w", err)
	}
	return int(n), nil
}

func (r *Messages) FirstReactionIDs(ctx context.Context, chatID, messageID, userID int64, n int) ([]int64, error) {
	ctx, cancel, sess, err := r.session(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	iter := sess.Query(`SELECT reaction_id FROM message_reaction_envelopes WHERE chat_id = ? AND message_id = ? AND user_id = ? LIMIT ?`,
		chatID, messageID, userID, n).WithContext(ctx).Iter()
	var out []int64
	var id int64
	for iter.Scan(&id) {
		out = append(out, id)
	}
	if err := iter.Close(); err != nil {
		return nil, fmt.Errorf("first reaction ids: %w", err)
	}
	return out, nil
}

func (r *Messages) ReactionEnvelopes(ctx context.Context, chatID int64, messageIDs []int64, perMessage int) (map[int64][]EnvelopeReaction, map[int64]int, error) {
	out, totals := map[int64][]EnvelopeReaction{}, map[int64]int{}
	if len(messageIDs) == 0 {
		return out, totals, nil
	}
	ctx, cancel, sess, err := r.session(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer cancel()
	iter := sess.Query(`SELECT message_id, COUNT(*) FROM message_reaction_envelopes WHERE chat_id = ? AND message_id IN ? GROUP BY chat_id, message_id`,
		chatID, messageIDs).WithContext(ctx).Iter()
	var id, n int64
	for iter.Scan(&id, &n) {
		totals[id] = int(n)
	}
	if err := iter.Close(); err != nil {
		return nil, nil, fmt.Errorf("count reaction envelopes: %w", err)
	}
	if len(totals) == 0 {
		return out, totals, nil
	}
	iter = sess.Query(`SELECT message_id, user_id, reaction_id, envelope, created_at FROM message_reaction_envelopes WHERE chat_id = ? AND message_id IN ? PER PARTITION LIMIT ?`,
		chatID, messageIDs, perMessage).WithContext(ctx).Iter()
	var e EnvelopeReaction
	for iter.Scan(&id, &e.UserID, &e.ReactionID, &e.Envelope, &e.CreatedAt) {
		out[id] = append(out[id], e)
		e = EnvelopeReaction{}
	}
	if err := iter.Close(); err != nil {
		return nil, nil, fmt.Errorf("reaction envelopes: %w", err)
	}
	return out, totals, nil
}

func (r *Messages) ReactionEnvelopePage(ctx context.Context, chatID, messageID int64, after *ReactionCursor, limit int) ([]EnvelopeReaction, error) {
	ctx, cancel, sess, err := r.session(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	q := sess.Query(`SELECT user_id, reaction_id, envelope, created_at FROM message_reaction_envelopes WHERE chat_id = ? AND message_id = ? LIMIT ?`,
		chatID, messageID, limit)
	if after != nil {
		q = sess.Query(`SELECT user_id, reaction_id, envelope, created_at FROM message_reaction_envelopes WHERE chat_id = ? AND message_id = ? AND (user_id, reaction_id) > (?, ?) LIMIT ?`,
			chatID, messageID, after.UserID, after.ReactionID, limit)
	}
	iter := q.WithContext(ctx).Iter()
	var out []EnvelopeReaction
	var e EnvelopeReaction
	for iter.Scan(&e.UserID, &e.ReactionID, &e.Envelope, &e.CreatedAt) {
		out = append(out, e)
		e = EnvelopeReaction{}
	}
	if err := iter.Close(); err != nil {
		return nil, fmt.Errorf("reaction envelope page: %w", err)
	}
	return out, nil
}

func deleteReactionEnvelopes(ctx context.Context, sess *gocql.Session, chatID, messageID int64) error {
	return sess.Query(`DELETE FROM message_reaction_envelopes WHERE chat_id = ? AND message_id = ?`, chatID, messageID).WithContext(ctx).Idempotent(true).Exec()
}

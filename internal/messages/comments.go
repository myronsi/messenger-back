package messages

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/myronsi/messenger-back/internal/events"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/scylla"
)

var (
	ErrCommentsOff    = fmt.Errorf("%w: comments are turned off", ErrForbidden)
	ErrCommentBanned  = fmt.Errorf("%w: you may not comment in this channel", ErrForbidden)
	ErrSlowMode       = fmt.Errorf("%w: slow mode", ErrRateLimited)
	SlowModeIntervals = []int{0, 10, 30, 60, 300, 900, 3600}
)

type SlowModeGate interface {
	Allow(ctx context.Context, chatID, userID int64, every time.Duration) (bool, error)
}

type commentPlace struct {
	root    scylla.Message
	parent  *int64
	replied *scylla.Message
}

func (c commentPlace) counted() []int64 {
	out := []int64{c.root.ID}
	if c.parent != nil {
		out = append(out, *c.parent)
	}
	return out
}

func isCommentModerator(r postgres.Role) bool {
	return r == postgres.RoleOwner || r == postgres.RoleAdmin || r == postgres.RoleModerator
}

func (s *Service) prepareComment(ctx context.Context, chat postgres.Chat, r *SendRequest) (commentPlace, error) {
	if !chat.IsChannel() {
		return commentPlace{}, invalid("comments exist only in channels")
	}
	if chat.Suspended() {
		return commentPlace{}, ErrSuspended
	}
	if r.Poll != nil {
		return commentPlace{}, invalid("a comment cannot be a poll")
	}
	root, err := s.message(ctx, r.ChatID, *r.ThreadRootID)
	if errors.Is(err, ErrNotFound) || (err == nil && (root.ThreadRootID != nil || root.Type == scylla.TypeSystem || root.Deleted)) {
		return commentPlace{}, invalid("thread_root_id is not a post of this channel")
	}
	if err != nil {
		return commentPlace{}, err
	}
	p, err := s.d.Store.Chats().Participant(ctx, r.ChatID, r.SenderID)
	if errors.Is(err, postgres.ErrNotFound) {
		return commentPlace{}, ErrNotFound
	}
	if err != nil {
		return commentPlace{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	comments := s.d.Store.ChannelComments()
	off, err := comments.PostsWithoutComments(ctx, r.ChatID, []int64{root.ID})
	if err != nil {
		return commentPlace{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !chat.CommentsEnabled || off[root.ID] {
		return commentPlace{}, ErrCommentsOff
	}
	if !isCommentModerator(p.Role) {
		banned, err := comments.Banned(ctx, r.ChatID, r.SenderID)
		if err != nil {
			return commentPlace{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		if banned {
			return commentPlace{}, ErrCommentBanned
		}
		if chat.CommentSlowMode > 0 && s.d.SlowMode != nil {
			ok, err := s.d.SlowMode.Allow(ctx, r.ChatID, r.SenderID, time.Duration(chat.CommentSlowMode)*time.Second)
			if err != nil {
				return commentPlace{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
			}
			if !ok {
				return commentPlace{}, ErrSlowMode
			}
		}
	}
	place := commentPlace{root: root}
	if r.ReplyTo != nil && *r.ReplyTo == root.ID {
		r.ReplyTo = nil
	}
	if r.ReplyTo != nil {
		target, err := s.message(ctx, r.ChatID, *r.ReplyTo)
		if errors.Is(err, ErrNotFound) || (err == nil && (target.ThreadRootID == nil || *target.ThreadRootID != root.ID)) {
			return commentPlace{}, invalid("reply_to is not a comment of this post")
		}
		if err != nil {
			return commentPlace{}, err
		}
		parent := target.ID
		if target.ParentID != nil {
			parent = *target.ParentID
		}
		place.parent, place.replied = &parent, &target
	}
	return place, nil
}

func (s *Service) commentRecipients(ctx context.Context, m scylla.Message, c commentPlace) []int64 {
	sender := *m.SenderID
	var out []int64
	add := func(id int64) {
		if id != sender && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if c.replied != nil && c.replied.SenderID != nil {
		add(*c.replied.SenderID)
	}
	for _, id := range m.Mentions {
		add(id)
	}
	if author := c.root.SenderID; author != nil && *author != sender {
		p, err := s.d.Store.Chats().Participant(ctx, m.ChatID, *author)
		if err == nil && p.NotifyComments {
			add(*author)
		}
	}
	return out
}

func (s *Service) commented(ctx context.Context, m scylla.Message, c commentPlace, clientTempID string) {
	s.d.Accepted()
	s.count(m)
	if err := s.d.Store.ChannelComments().Added(context.WithoutCancel(ctx), m.ChatID, c.counted()); err != nil {
		s.d.Log.WarnContext(ctx, "comment counts", "error", err, "chat_id", m.ChatID)
	}
	s.d.Notifier.CommentCreated(ctx, m, clientTempID)
	s.d.Notifier.PostStatsChanged(ctx, m.ChatID, []int64{c.root.ID})
	if c.parent != nil {
		s.d.Notifier.CommentStatsChanged(ctx, m.ChatID, c.root.ID, []int64{*c.parent})
	}
	s.emit(ctx, events.Event{Type: events.MessageCreated, ChatID: m.ChatID, MessageID: m.ID, ActorID: *m.SenderID, At: m.CreatedAt})
}

func (s *Service) uncounted(ctx context.Context, m scylla.Message) {
	if m.ThreadRootID == nil {
		return
	}
	counted := []int64{*m.ThreadRootID}
	if m.ParentID != nil {
		counted = append(counted, *m.ParentID)
	}
	if err := s.d.Store.ChannelComments().Removed(context.WithoutCancel(ctx), m.ChatID, counted); err != nil {
		s.d.Log.WarnContext(ctx, "comment counts", "error", err, "chat_id", m.ChatID)
	}
	s.d.Notifier.PostStatsChanged(ctx, m.ChatID, []int64{*m.ThreadRootID})
	if m.ParentID != nil {
		s.d.Notifier.CommentStatsChanged(ctx, m.ChatID, *m.ThreadRootID, []int64{*m.ParentID})
	}
}

type CommentQuery struct {
	Before, After, Around int64
	Limit                 int
}

func (s *Service) Comments(ctx context.Context, viewer, chatID, messageID int64, q CommentQuery) (scylla.Page, scylla.Message, error) {
	if err := s.requireMember(ctx, chatID, viewer); err != nil {
		return scylla.Page{}, scylla.Message{}, err
	}
	channel, err := s.isChannel(ctx, chatID)
	if err != nil {
		return scylla.Page{}, scylla.Message{}, err
	}
	if !channel {
		return scylla.Page{}, scylla.Message{}, ErrNotFound
	}
	head, err := s.message(ctx, chatID, messageID)
	if err != nil {
		return scylla.Page{}, scylla.Message{}, err
	}
	if head.ParentID != nil || head.Type == scylla.TypeSystem {
		return scylla.Page{}, scylla.Message{}, invalid("only a post or a top-level comment has comments")
	}
	floor, err := s.floor(ctx, chatID, viewer)
	if err != nil {
		return scylla.Page{}, scylla.Message{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	page, err := s.d.Messages.Page(ctx, scylla.PageQuery{
		ChatID: chatID, Lane: messageID, Viewer: viewer, Before: q.Before, After: q.After, Around: q.Around, Limit: q.Limit, Floor: floor,
	})
	if errors.Is(err, scylla.ErrNotFound) {
		return scylla.Page{}, scylla.Message{}, ErrNotFound
	}
	if err != nil {
		return scylla.Page{}, scylla.Message{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return page, head, nil
}

func (s *Service) SetPostComments(ctx context.Context, userID, chatID, messageID int64, enabled bool) error {
	m, err := s.message(ctx, chatID, messageID)
	if err != nil {
		return err
	}
	if m.ThreadRootID != nil || m.Type == scylla.TypeSystem {
		return invalid("only a post has comments")
	}
	err = s.d.Store.ChannelComments().SetPostCommentsAs(ctx, chatID, userID, messageID, enabled)
	switch {
	case errors.Is(err, postgres.ErrForbidden):
		return ErrForbidden
	case errors.Is(err, postgres.ErrNotFound):
		return ErrNotFound
	case err != nil:
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	s.d.Notifier.PostStatsChanged(ctx, chatID, []int64{messageID})
	return nil
}

type ThreadWatcher interface {
	Open(ctx context.Context, chatID, rootID, userID int64) error
	Close(ctx context.Context, chatID, rootID, userID int64) error
}

func (s *Service) WatchThread(ctx context.Context, userID, chatID, rootID int64, open bool) error {
	if err := s.requireMember(ctx, chatID, userID); err != nil {
		return err
	}
	if s.d.Threads == nil {
		return nil
	}
	if !open {
		if err := s.d.Threads.Close(ctx, chatID, rootID, userID); err != nil {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return nil
	}
	channel, err := s.isChannel(ctx, chatID)
	if err != nil {
		return err
	}
	if !channel {
		return invalid("comments exist only in channels")
	}
	root, err := s.message(ctx, chatID, rootID)
	if err != nil {
		return err
	}
	if root.ThreadRootID != nil || root.Type == scylla.TypeSystem {
		return invalid("message_id is not a post")
	}
	if err := s.d.Threads.Open(ctx, chatID, rootID, userID); err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

type CommentInfo struct {
	Count   int64
	Enabled *bool
}

func (s *Service) commentInfo(ctx context.Context, chatID int64, msgs []scylla.Message) (map[int64]CommentInfo, error) {
	var posts, heads []int64
	for _, m := range msgs {
		switch {
		case m.Deleted || m.Type == scylla.TypeSystem || m.ParentID != nil:
		case m.ThreadRootID == nil:
			posts = append(posts, m.ID)
			heads = append(heads, m.ID)
		default:
			heads = append(heads, m.ID)
		}
	}
	out := map[int64]CommentInfo{}
	if len(heads) == 0 {
		return out, nil
	}
	comments := s.d.Store.ChannelComments()
	counts, err := comments.Counts(ctx, chatID, heads)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	off, err := comments.PostsWithoutComments(ctx, chatID, posts)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	chatOn := true
	if len(posts) > 0 {
		chat, err := s.d.Store.Chats().Get(ctx, chatID)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		chatOn = chat.CommentsEnabled
	}
	for _, id := range heads {
		out[id] = CommentInfo{Count: counts[id]}
	}
	for _, id := range posts {
		enabled := chatOn && !off[id]
		info := out[id]
		info.Enabled = &enabled
		out[id] = info
	}
	return out, nil
}

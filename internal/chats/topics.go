package chats

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

var ChannelCategories = []string{
	"news", "tech", "science", "education", "business", "finance", "gaming", "music", "movies_tv",
	"art_design", "books", "sports", "health_fitness", "food", "travel", "other",
}

const (
	MaxChannelTags = 5
	MaxTagLength   = 24
)

func NormalizeTag(raw string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.TrimPrefix(strings.TrimSpace(raw), "#") {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	tag := b.String()
	return tag, tag != "" && utf8.RuneCountInString(tag) <= MaxTagLength
}

func normalizeTags(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	for _, t := range raw {
		tag, ok := NormalizeTag(t)
		if !ok {
			return nil, fmt.Errorf("%w: a tag is 1 to %d letters or digits", ErrInvalid, MaxTagLength)
		}
		if !slices.Contains(out, tag) {
			out = append(out, tag)
		}
	}
	if len(out) > MaxChannelTags {
		return nil, fmt.Errorf("%w: at most %d tags", ErrInvalid, MaxChannelTags)
	}
	return out, nil
}

type TopicsChange struct {
	SetCategory bool
	Category    *string
	SetTags     bool
	Tags        []string
}

func (s *Service) SetChannelTopics(ctx context.Context, userID, chatID int64, c TopicsChange) (GroupView, error) {
	if err := s.allow(ctx, userID, moderation.ManageGroup, 0); err != nil {
		return GroupView{}, err
	}
	if c.SetCategory && c.Category != nil && !slices.Contains(ChannelCategories, *c.Category) {
		return GroupView{}, fmt.Errorf("%w: unknown category", ErrInvalid)
	}
	if err := s.requireGroupMember(ctx, userID, chatID); err != nil {
		return GroupView{}, err
	}
	chat, err := s.d.Store.Chats().Get(ctx, chatID)
	if err != nil {
		return GroupView{}, notFoundOr(err)
	}
	if !chat.IsChannel() {
		return GroupView{}, fmt.Errorf("%w: only channels have a category and tags", ErrInvalid)
	}
	category, tags := chat.Category, chat.Tags
	if c.SetCategory {
		category = c.Category
	}
	if c.SetTags {
		if tags, err = normalizeTags(c.Tags); err != nil {
			return GroupView{}, err
		}
	}
	if (category != nil || len(tags) > 0) && chat.PublicName == nil {
		return GroupView{}, fmt.Errorf("%w: only public channels have a category and tags", ErrInvalid)
	}
	blocked, err := s.d.Store.ChannelTopics().Blocked(ctx, tags)
	if err != nil {
		return GroupView{}, unavailable(err)
	}
	if len(blocked) > 0 {
		return GroupView{}, fmt.Errorf("%w: a tag is not allowed", ErrInvalid)
	}
	if _, err := s.d.Store.ChannelTopics().SetTopicsAs(ctx, chatID, userID, category, tags); err != nil {
		return GroupView{}, groupError(err)
	}
	s.changed(ctx, chatID)
	return s.group(ctx, userID, chatID)
}

type PublicSearch struct {
	Query    string
	Mode     *postgres.GroupMode
	Category *string
	Tag      *string
}

func (q PublicSearch) filter() (postgres.PublicGroupFilter, error) {
	f := postgres.PublicGroupFilter{Query: q.Query, Mode: q.Mode, Category: q.Category}
	if q.Category != nil && !slices.Contains(ChannelCategories, *q.Category) {
		return f, fmt.Errorf("%w: unknown category", ErrInvalid)
	}
	if q.Tag != nil {
		tag, ok := NormalizeTag(*q.Tag)
		if !ok {
			return f, fmt.Errorf("%w: a tag is 1 to %d letters or digits", ErrInvalid, MaxTagLength)
		}
		f.Tag = &tag
	}
	return f, nil
}

func (s *Service) SetChannelFlags(ctx context.Context, userID, chatID int64, sensitive, recommendable *bool) (GroupView, error) {
	if err := s.allow(ctx, userID, moderation.ManageGroup, 0); err != nil {
		return GroupView{}, err
	}
	if err := s.requireGroupMember(ctx, userID, chatID); err != nil {
		return GroupView{}, err
	}
	chat, err := s.d.Store.Chats().Get(ctx, chatID)
	if err != nil {
		return GroupView{}, notFoundOr(err)
	}
	if !chat.IsChannel() {
		return GroupView{}, fmt.Errorf("%w: only channels have these settings", ErrInvalid)
	}
	if _, err := s.d.Store.ChannelTopics().SetFlagsAs(ctx, chatID, userID, sensitive, recommendable); err != nil {
		if errors.Is(err, postgres.ErrForbidden) {
			return GroupView{}, fmt.Errorf("%w: only the owner changes sensitive and recommendable", ErrForbidden)
		}
		return GroupView{}, groupError(err)
	}
	s.changed(ctx, chatID)
	return s.group(ctx, userID, chatID)
}

func (s *Service) SetSignPosts(ctx context.Context, userID, chatID int64, sign bool) (GroupView, error) {
	if err := s.allow(ctx, userID, moderation.ManageGroup, 0); err != nil {
		return GroupView{}, err
	}
	if err := s.requireGroupMember(ctx, userID, chatID); err != nil {
		return GroupView{}, err
	}
	chat, err := s.d.Store.Chats().Get(ctx, chatID)
	if err != nil {
		return GroupView{}, notFoundOr(err)
	}
	if !chat.IsChannel() {
		return GroupView{}, fmt.Errorf("%w: only channels sign posts", ErrInvalid)
	}
	if _, err := s.d.Store.ChannelTopics().SetSignPostsAs(ctx, chatID, userID, sign); err != nil {
		return GroupView{}, groupError(err)
	}
	s.changed(ctx, chatID)
	return s.group(ctx, userID, chatID)
}

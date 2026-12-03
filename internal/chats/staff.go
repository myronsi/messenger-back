package chats

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/myronsi/messenger-back/internal/moderation"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

const (
	StaffRemovePublicName = "remove_public_name"
	StaffUnlockPublicName = "unlock_public_name"
	StaffSuspend          = "suspend"
	StaffUnsuspend        = "unsuspend"
	StaffMarkSensitive    = "mark_sensitive"
	StaffUnmarkSensitive  = "unmark_sensitive"
	StaffRemoveTopics     = "remove_topics"
)

type StaffRequest struct {
	Action     string
	ReasonCode string
	ReasonText string
	StaffRef   *string
	Category   bool
	Tags       []string
}

type StaffResult struct {
	Chat    postgres.Chat
	Changed bool
}

func (s *Service) StaffChannel(ctx context.Context, chatID int64, r StaffRequest) (StaffResult, error) {
	c, err := staffChange(r)
	if err != nil {
		return StaffResult{}, err
	}
	before, after, err := s.d.Store.ChannelStaff().Apply(ctx, chatID, c)
	if err != nil {
		return StaffResult{}, notFoundOr(err)
	}
	changed := staffView(before) != staffView(after)
	if changed {
		s.changed(ctx, chatID)
	}
	return StaffResult{Chat: after, Changed: changed}, nil
}

func (s *Service) StaffActions(ctx context.Context, chatID int64) (postgres.Chat, []postgres.ChannelStaffAction, error) {
	chat, err := s.d.Store.Chats().Get(ctx, chatID)
	if err != nil {
		return postgres.Chat{}, nil, notFoundOr(err)
	}
	if !chat.IsChannel() {
		return postgres.Chat{}, nil, ErrNotFound
	}
	list, err := s.d.Store.ChannelStaff().Actions(ctx, chatID)
	if err != nil {
		return postgres.Chat{}, nil, unavailable(err)
	}
	return chat, list, nil
}

type staffFields struct {
	publicName       string
	publicNameLocked bool
	suspended        bool
	staffSensitive   bool
	category         string
	tags             string
}

func staffView(c postgres.Chat) staffFields {
	f := staffFields{publicNameLocked: c.PublicNameLocked, suspended: c.Suspended(), staffSensitive: c.StaffSensitive, tags: strings.Join(c.Tags, ",")}
	if c.PublicName != nil {
		f.publicName = *c.PublicName
	}
	if c.Category != nil {
		f.category = *c.Category
	}
	return f
}

func staffChange(r StaffRequest) (postgres.ChannelStaffChange, error) {
	if !moderation.DecisionReasons[r.ReasonCode] {
		return postgres.ChannelStaffChange{}, &moderation.FieldError{Field: "reason_code", Message: "unknown reason"}
	}
	if utf8.RuneCountInString(r.ReasonText) > 1000 {
		return postgres.ChannelStaffChange{}, &moderation.FieldError{Field: "reason_text", Message: "at most 1000 characters"}
	}
	if r.StaffRef != nil && utf8.RuneCountInString(*r.StaffRef) > 64 {
		return postgres.ChannelStaffChange{}, &moderation.FieldError{Field: "staff_ref", Message: "at most 64 characters"}
	}
	on, off := true, false
	c := postgres.ChannelStaffChange{Action: r.Action, ReasonCode: r.ReasonCode, ReasonText: r.ReasonText, StaffRef: r.StaffRef}
	switch r.Action {
	case StaffRemovePublicName:
		c.ClearPublicName, c.PublicNameLocked = true, &on
	case StaffUnlockPublicName:
		c.PublicNameLocked = &off
	case StaffSuspend:
		c.Suspend = &on
	case StaffUnsuspend:
		c.Suspend = &off
	case StaffMarkSensitive:
		c.StaffSensitive = &on
	case StaffUnmarkSensitive:
		c.StaffSensitive = &off
	case StaffRemoveTopics:
		return topicsChange(c, r)
	default:
		return postgres.ChannelStaffChange{}, &moderation.FieldError{Field: "action", Message: "unknown action"}
	}
	return c, nil
}

func topicsChange(c postgres.ChannelStaffChange, r StaffRequest) (postgres.ChannelStaffChange, error) {
	if !r.Category && len(r.Tags) == 0 {
		return postgres.ChannelStaffChange{}, &moderation.FieldError{Field: "tags", Message: "send category: true, tags or both"}
	}
	if len(r.Tags) > 5 {
		return postgres.ChannelStaffChange{}, &moderation.FieldError{Field: "tags", Message: "at most 5"}
	}
	var detail []string
	if r.Category {
		c.ClearCategory = true
		detail = append(detail, "category")
	}
	for _, t := range r.Tags {
		tag, ok := NormalizeTag(t)
		if !ok {
			return postgres.ChannelStaffChange{}, &moderation.FieldError{Field: "tags", Message: "1 to 24 letters or digits each"}
		}
		c.RemoveTags = append(c.RemoveTags, tag)
		detail = append(detail, "#"+tag)
	}
	c.Detail = strings.Join(detail, " ")
	return c, nil
}

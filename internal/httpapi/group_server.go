package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/myronsi/messenger-back/internal/chats"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/redis"
)

// Group rates: new groups, and changes of a group (each one renders the group for its members).
var (
	RateCreateGroup = redis.Rate{Name: "create_group", Rate: 20, Period: time.Hour, Burst: 10}
	RateGroupChange = redis.Rate{Name: "group_change", Rate: 60, Period: time.Minute, Burst: 30}
)

// changeAllowed applies RateGroupChange.
func (c *ChatServer) changeAllowed(w http.ResponseWriter, r *http.Request, userID int64) bool {
	return allow(w, r, c.o.Limiter, RateGroupChange, strconv.FormatInt(userID, 10), c.o.Log)
}

// PresentGroup renders a group as one member sees it.
func PresentGroup(g chats.GroupView, basePath string) Group {
	out := Group{
		Id: FormatID(g.Chat.ID), OwnerId: FormatID(g.OwnerID), MyRole: PresentRole(g.MyRole),
		CreatedAt: utc(g.Chat.CreatedAt), Members: make([]GroupMember, len(g.Members)),
		GroupMode: presentGroupMode(g.Chat), MemberCount: g.MemberCount,
	}
	if g.Chat.IsChannel() {
		on, slow, notify := g.Chat.CommentsEnabled, CommentSlowMode(g.Chat.CommentSlowMode), g.NotifyComments
		out.CommentsEnabled, out.CommentSlowMode, out.NotifyComments = &on, &slow, &notify
		out.Category, out.Tags = presentTopics(g.Chat)
		sensitive, recommendable := g.Chat.Sensitive, g.Chat.Recommendable
		out.Sensitive, out.Recommendable = &sensitive, &recommendable
		signs := g.Chat.SignPosts
		out.SignPosts = &signs
		staff, suspended, locked := g.Chat.StaffSensitive, g.Chat.Suspended(), g.Chat.PublicNameLocked
		out.SensitiveByStaff, out.Suspended, out.PublicNameLocked = &staff, &suspended, &locked
	}
	out.PublicName = g.Chat.PublicName
	if !g.Chat.IsChannel() {
		encrypted, pending, history := g.Chat.Encrypted(), g.HistoryPending, g.Chat.HistoryForLinkJoins
		out.Encrypted, out.MyHistoryPending, out.HistoryForLinkJoins = &encrypted, &pending, &history
		if g.Chat.EncryptedSince != nil {
			since := utc(*g.Chat.EncryptedSince)
			out.EncryptedSince = &since
		}
		if g.Chat.EncryptedUntil != nil {
			until := utc(*g.Chat.EncryptedUntil)
			out.EncryptedUntil = &until
		}
	}
	if g.Chat.Name != nil {
		out.Name = *g.Chat.Name
	}
	if g.Chat.Description != "" {
		d := g.Chat.Description
		out.Description = &d
	}
	if g.Chat.AvatarAttachmentID != nil {
		url := basePath + "/attachments/" + g.Chat.AvatarAttachmentID.String() + "/content"
		out.AvatarUrl = &url
	}
	out.Background = presentBackground(g.Background, basePath)
	for i, m := range g.Members {
		out.Members[i] = GroupMember{User: PresentUser(m.User), Role: PresentRole(m.Role), JoinedAt: utc(m.JoinedAt)}
	}
	return out
}

func presentTopics(c postgres.Chat) (*ChannelCategory, *[]string) {
	if !c.IsChannel() {
		return nil, nil
	}
	tags := c.Tags
	if tags == nil {
		tags = []string{}
	}
	var cat *ChannelCategory
	if c.Category != nil {
		v := ChannelCategory(*c.Category)
		cat = &v
	}
	return cat, &tags
}

func presentGroupMode(c postgres.Chat) GroupMode {
	if c.IsChannel() {
		return GroupModeChannel
	}
	return GroupModeGroup
}

func (c *ChatServer) writeGroup(w http.ResponseWriter, r *http.Request, status int, g chats.GroupView, err error, what string) {
	if err != nil {
		serviceError(w, r, c.o.Log, what, err)
		return
	}
	noStore(w)
	writeJSONStatus(w, status, PresentGroup(g, c.o.BasePath))
}

// ListGroups implements GET /groups.
func (c *ChatServer) ListGroups(w http.ResponseWriter, r *http.Request, params ListGroupsParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	views, next, err := c.o.Service.ListGroups(r.Context(), p.UserID, cursorParam(params.After), pageLimit(params.Limit))
	if err != nil {
		serviceError(w, r, c.o.Log, "list groups", err)
		return
	}
	page := ChatPage{Items: make([]Chat, len(views))}
	for i, v := range views {
		page.Items[i] = PresentChat(v, c.o.BasePath)
	}
	if next != "" {
		page.NextCursor = &next
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, page)
}

// CreateGroup implements POST /groups.
func (c *ChatServer) CreateGroup(w http.ResponseWriter, r *http.Request, _ CreateGroupParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	var body CreateGroupRequest
	if !decode(w, r, &body) {
		return
	}
	members := make([]int64, len(body.MemberIds))
	for i, s := range body.MemberIds {
		if members[i], ok = parseID(w, "member_ids", s); !ok {
			return
		}
	}
	if body.Mode != nil && !body.Mode.Valid() {
		WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "mode", Message: "unknown value"})
		return
	}
	if !allow(w, r, c.o.Limiter, RateCreateGroup, strconv.FormatInt(p.UserID, 10), c.o.Log) {
		return
	}
	create := c.o.Service.CreateGroup
	if body.Mode != nil && *body.Mode == GroupModeChannel {
		create = c.o.Service.CreateChannel
	}
	g, err := create(r.Context(), p.UserID, body.Name, body.Description, members, body.Encrypted != nil && *body.Encrypted)
	c.writeGroup(w, r, http.StatusCreated, g, err, "create group")
}

// GetGroup implements GET /groups/{id}.
func (c *ChatServer) GetGroup(w http.ResponseWriter, r *http.Request, chatID ChatId, _ GetGroupParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	g, err := c.o.Service.Group(r.Context(), p.UserID, id)
	if err != nil {
		serviceError(w, r, c.o.Log, "get group", err)
		return
	}
	writeJSONCached(w, r, PresentGroup(g, c.o.BasePath))
}

// UpdateGroup implements PATCH /groups/{id}: only the sent fields change; "description": null clears it.
func (c *ChatServer) UpdateGroup(w http.ResponseWriter, r *http.Request, chatID ChatId, _ UpdateGroupParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	var raw map[string]json.RawMessage
	if !decode(w, r, &raw) || !c.changeAllowed(w, r, p.UserID) {
		return
	}
	var (
		name     *string
		setDesc  bool
		desc     *string
		comments *bool
		slow     *int
		topics   chats.TopicsChange
		flags    [2]*bool
		sign     *bool
		history  *bool
	)
	for k, v := range raw {
		switch k {
		case "history_for_link_joins":
			var on bool
			if json.Unmarshal(v, &on) != nil {
				WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: k, Message: "a boolean"})
				return
			}
			history = &on
		case "sign_posts":
			var on bool
			if json.Unmarshal(v, &on) != nil {
				WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: k, Message: "a boolean"})
				return
			}
			sign = &on
		case "sensitive", "recommendable":
			var on bool
			if json.Unmarshal(v, &on) != nil {
				WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: k, Message: "a boolean"})
				return
			}
			if k == "sensitive" {
				flags[0] = &on
			} else {
				flags[1] = &on
			}
		case "category":
			if json.Unmarshal(v, &topics.Category) != nil || (topics.Category != nil && !ChannelCategory(*topics.Category).Valid()) {
				WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "category", Message: "a category or null"})
				return
			}
			topics.SetCategory = true
		case "tags":
			if json.Unmarshal(v, &topics.Tags) != nil || topics.Tags == nil {
				WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "tags", Message: "an array of strings"})
				return
			}
			topics.SetTags = true
		case "comments_enabled":
			var on bool
			if json.Unmarshal(v, &on) != nil {
				WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "comments_enabled", Message: "a boolean"})
				return
			}
			comments = &on
		case "comment_slow_mode":
			var n int
			if json.Unmarshal(v, &n) != nil {
				WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "comment_slow_mode", Message: "an integer"})
				return
			}
			slow = &n
		case "name":
			var n string
			if json.Unmarshal(v, &n) != nil {
				WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "name", Message: "a string"})
				return
			}
			name = &n
		case "description":
			if json.Unmarshal(v, &desc) != nil {
				WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "description", Message: "a string or null"})
				return
			}
			setDesc = true
		default:
			WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: k, Message: "unknown field"})
			return
		}
	}
	var (
		g   chats.GroupView
		err error
	)
	if name != nil || setDesc {
		g, err = c.o.Service.UpdateGroup(r.Context(), p.UserID, id, name, setDesc, desc)
	}
	if err == nil && (comments != nil || slow != nil) {
		g, err = c.o.Service.SetCommentSettings(r.Context(), p.UserID, id, comments, slow)
	}
	if err == nil && (topics.SetCategory || topics.SetTags) {
		g, err = c.o.Service.SetChannelTopics(r.Context(), p.UserID, id, topics)
	}
	if err == nil && sign != nil {
		g, err = c.o.Service.SetSignPosts(r.Context(), p.UserID, id, *sign)
	}
	if err == nil && (flags[0] != nil || flags[1] != nil) {
		g, err = c.o.Service.SetChannelFlags(r.Context(), p.UserID, id, flags[0], flags[1])
	}
	if err == nil && history != nil {
		g, err = c.o.Service.SetHistoryForLinkJoins(r.Context(), p.UserID, id, *history)
	}
	if err == nil && name == nil && !setDesc && comments == nil && slow == nil && !topics.SetCategory && !topics.SetTags && flags[0] == nil && flags[1] == nil && sign == nil && history == nil {
		g, err = c.o.Service.UpdateGroup(r.Context(), p.UserID, id, nil, false, nil)
	}
	c.writeGroup(w, r, http.StatusOK, g, err, "update group")
}

// DeleteGroup implements DELETE /groups/{id}.
func (c *ChatServer) DeleteGroup(w http.ResponseWriter, r *http.Request, chatID ChatId, _ DeleteGroupParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	if err := c.o.Service.DeleteGroup(r.Context(), p.UserID, id); err != nil {
		serviceError(w, r, c.o.Log, "delete group", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// SetGroupAvatar implements PUT /groups/{id}/avatar.
func (c *ChatServer) SetGroupAvatar(w http.ResponseWriter, r *http.Request, chatID ChatId, _ SetGroupAvatarParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	var body SetAvatarRequest
	if !decode(w, r, &body) || !c.changeAllowed(w, r, p.UserID) {
		return
	}
	g, err := c.o.Service.SetGroupAvatar(r.Context(), p.UserID, id, body.AttachmentId)
	c.writeGroup(w, r, http.StatusOK, g, err, "set group avatar")
}

func (c *ChatServer) DeleteGroupAvatar(w http.ResponseWriter, r *http.Request, chatID ChatId, _ DeleteGroupAvatarParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok || !c.changeAllowed(w, r, p.UserID) {
		return
	}
	g, err := c.o.Service.RemoveGroupAvatar(r.Context(), p.UserID, id)
	c.writeGroup(w, r, http.StatusOK, g, err, "remove group avatar")
}

// AddGroupParticipant implements POST /groups/{id}/participants.
func (c *ChatServer) AddGroupParticipant(w http.ResponseWriter, r *http.Request, chatID ChatId, _ AddGroupParticipantParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	var body AddParticipantRequest
	if !decode(w, r, &body) || !c.changeAllowed(w, r, p.UserID) {
		return
	}
	target, ok := parseID(w, "user_id", body.UserId)
	if !ok {
		return
	}
	g, err := c.o.Service.AddMember(r.Context(), p.UserID, id, target)
	c.writeGroup(w, r, http.StatusOK, g, err, "add participant")
}

// RemoveGroupParticipant implements DELETE /groups/{id}/participants/{user_id}.
func (c *ChatServer) RemoveGroupParticipant(w http.ResponseWriter, r *http.Request, chatID ChatId, userID UserId, _ RemoveGroupParticipantParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	target, ok := parseID(w, "user_id", userID)
	if !ok || !c.changeAllowed(w, r, p.UserID) {
		return
	}
	if err := c.o.Service.RemoveMember(r.Context(), p.UserID, id, target); err != nil {
		serviceError(w, r, c.o.Log, "remove participant", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// UpdateGroupParticipantRole implements PATCH /groups/{id}/participants/{user_id}.
func (c *ChatServer) UpdateGroupParticipantRole(w http.ResponseWriter, r *http.Request, chatID ChatId, userID UserId, _ UpdateGroupParticipantRoleParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	target, ok := parseID(w, "user_id", userID)
	if !ok {
		return
	}
	var body UpdateRoleRequest
	if !decode(w, r, &body) || !c.changeAllowed(w, r, p.UserID) {
		return
	}
	if !body.Role.Valid() {
		WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "role", Message: "admin, moderator or member"})
		return
	}
	g, err := c.o.Service.SetRole(r.Context(), p.UserID, id, target, postgres.Role(body.Role))
	c.writeGroup(w, r, http.StatusOK, g, err, "set role")
}

// TransferGroupOwnership implements POST /groups/{id}/transfer-owner.
func (c *ChatServer) TransferGroupOwnership(w http.ResponseWriter, r *http.Request, chatID ChatId, _ TransferGroupOwnershipParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	var body TransferOwnerRequest
	if !decode(w, r, &body) || !c.changeAllowed(w, r, p.UserID) {
		return
	}
	target, ok := parseID(w, "user_id", body.UserId)
	if !ok {
		return
	}
	g, err := c.o.Service.TransferOwnership(r.Context(), p.UserID, id, target)
	c.writeGroup(w, r, http.StatusOK, g, err, "transfer ownership")
}

func (c *ChatServer) GetGroupRoleLog(w http.ResponseWriter, r *http.Request, chatID ChatId, _ GetGroupRoleLogParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	entries, err := c.o.Service.RoleLog(r.Context(), p.UserID, id)
	if err != nil {
		serviceError(w, r, c.o.Log, "group role log", err)
		return
	}
	out := GroupRoleLog{Items: make([]GroupRoleEvent, len(entries))}
	for i, e := range entries {
		out.Items[i] = GroupRoleEvent{Id: FormatID(e.Event.ID), Target: PresentUser(e.Target), Role: PresentRole(e.Event.Role), CreatedAt: utc(e.Event.CreatedAt)}
		if e.Actor != nil {
			actor := PresentUser(*e.Actor)
			out.Items[i].Actor = &actor
		}
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, out)
}

// LeaveGroup implements POST /groups/{id}/leave.
func (c *ChatServer) LeaveGroup(w http.ResponseWriter, r *http.Request, chatID ChatId, _ LeaveGroupParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	if err := c.o.Service.Leave(r.Context(), p.UserID, id); err != nil {
		serviceError(w, r, c.o.Log, "leave group", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

package httpapi

import (
	"net/http"

	"github.com/myronsi/messenger-back/internal/messages"
)

func (m *MessageServer) ListComments(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, params ListCommentsParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	head, ok := parseID(w, "message_id", messageID)
	if !ok {
		return
	}
	before, ok1 := optionalID(w, "before", params.Before)
	after, ok2 := optionalID(w, "after", params.After)
	around, ok3 := optionalID(w, "around", params.Around)
	if !ok1 || !ok2 || !ok3 {
		return
	}
	page, _, err := m.o.Service.Comments(r.Context(), p.UserID, id, head, messages.CommentQuery{Before: before, After: after, Around: around, Limit: pageLimit(params.Limit)})
	if err != nil {
		serviceError(w, r, m.o.Log, "comments", err)
		return
	}
	items, err := m.render(r.Context(), p.UserID, id, page.Messages, "")
	if err != nil {
		serviceError(w, r, m.o.Log, "render comments", err)
		return
	}
	out := MessagePage{Items: items}
	if n := len(page.Messages); n > 0 {
		oldest, newest := FormatID(page.Messages[0].ID), FormatID(page.Messages[n-1].ID)
		older, newer := &oldest, &newest
		if !page.HasOlder {
			older = nil
		}
		if !page.HasNewer {
			newer = nil
		}
		if after != 0 {
			out.NextCursor, out.PrevCursor = newer, older
		} else {
			out.NextCursor, out.PrevCursor = older, newer
		}
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, out)
}

func (m *MessageServer) SetPostComments(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, _ SetPostCommentsParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	msg, ok := parseID(w, "message_id", messageID)
	if !ok {
		return
	}
	var body CommentsEnabledRequest
	if !decode(w, r, &body) {
		return
	}
	if err := m.o.Service.SetPostComments(r.Context(), p.UserID, id, msg, body.Enabled); err != nil {
		serviceError(w, r, m.o.Log, "post comments", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *ChatServer) ListCommentBans(w http.ResponseWriter, r *http.Request, chatID ChatId, params ListCommentBansParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	bans, next, err := c.o.Service.CommentBans(r.Context(), p.UserID, id, cursorParam(params.After), pageLimit(params.Limit))
	if err != nil {
		serviceError(w, r, c.o.Log, "comment bans", err)
		return
	}
	out := GroupBanPage{Items: make([]GroupBan, len(bans))}
	for i, b := range bans {
		out.Items[i] = GroupBan{User: PresentUser(b.User), CreatedAt: utc(b.Ban.CreatedAt)}
		if b.Ban.BannedBy != nil {
			by := FormatID(*b.Ban.BannedBy)
			out.Items[i].BannedBy = &by
		}
	}
	if next != "" {
		out.NextCursor = &next
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, out)
}

func (c *ChatServer) commentBan(w http.ResponseWriter, r *http.Request, chatID ChatId, userID UserId, ban bool) {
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
	var err error
	if ban {
		err = c.o.Service.BanCommenter(r.Context(), p.UserID, id, target)
	} else {
		err = c.o.Service.UnbanCommenter(r.Context(), p.UserID, id, target)
	}
	if err != nil {
		serviceError(w, r, c.o.Log, "comment ban", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *ChatServer) BanCommenter(w http.ResponseWriter, r *http.Request, chatID ChatId, userID UserId, _ BanCommenterParams) {
	c.commentBan(w, r, chatID, userID, true)
}

func (c *ChatServer) UnbanCommenter(w http.ResponseWriter, r *http.Request, chatID ChatId, userID UserId, _ UnbanCommenterParams) {
	c.commentBan(w, r, chatID, userID, false)
}

func (c *ChatServer) SetCommentNotifications(w http.ResponseWriter, r *http.Request, chatID ChatId, _ SetCommentNotificationsParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	var body CommentsEnabledRequest
	if !decode(w, r, &body) {
		return
	}
	if err := c.o.Service.SetCommentNotifications(r.Context(), p.UserID, id, body.Enabled); err != nil {
		serviceError(w, r, c.o.Log, "comment notifications", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) ListComments(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, params ListCommentsParams) {
	if s.messages == nil {
		s.AuthServer.ListComments(w, r, chatID, messageID, params)
		return
	}
	s.messages.ListComments(w, r, chatID, messageID, params)
}

func (s *Server) SetPostComments(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, params SetPostCommentsParams) {
	if s.messages == nil {
		s.AuthServer.SetPostComments(w, r, chatID, messageID, params)
		return
	}
	s.messages.SetPostComments(w, r, chatID, messageID, params)
}

func (s *Server) ListCommentBans(w http.ResponseWriter, r *http.Request, chatID ChatId, params ListCommentBansParams) {
	if s.chats == nil {
		s.AuthServer.ListCommentBans(w, r, chatID, params)
		return
	}
	s.chats.ListCommentBans(w, r, chatID, params)
}

func (s *Server) BanCommenter(w http.ResponseWriter, r *http.Request, chatID ChatId, userID UserId, params BanCommenterParams) {
	if s.chats == nil {
		s.AuthServer.BanCommenter(w, r, chatID, userID, params)
		return
	}
	s.chats.BanCommenter(w, r, chatID, userID, params)
}

func (s *Server) UnbanCommenter(w http.ResponseWriter, r *http.Request, chatID ChatId, userID UserId, params UnbanCommenterParams) {
	if s.chats == nil {
		s.AuthServer.UnbanCommenter(w, r, chatID, userID, params)
		return
	}
	s.chats.UnbanCommenter(w, r, chatID, userID, params)
}

func (s *Server) SetCommentNotifications(w http.ResponseWriter, r *http.Request, chatID ChatId, params SetCommentNotificationsParams) {
	if s.chats == nil {
		s.AuthServer.SetCommentNotifications(w, r, chatID, params)
		return
	}
	s.chats.SetCommentNotifications(w, r, chatID, params)
}

func (Unimplemented) ListComments(w http.ResponseWriter, r *http.Request, _ ChatId, _ MessageId, _ ListCommentsParams) {
	notImplemented(w, r)
}

func (Unimplemented) SetPostComments(w http.ResponseWriter, r *http.Request, _ ChatId, _ MessageId, _ SetPostCommentsParams) {
	notImplemented(w, r)
}

func (Unimplemented) ListCommentBans(w http.ResponseWriter, r *http.Request, _ ChatId, _ ListCommentBansParams) {
	notImplemented(w, r)
}

func (Unimplemented) BanCommenter(w http.ResponseWriter, r *http.Request, _ ChatId, _ UserId, _ BanCommenterParams) {
	notImplemented(w, r)
}

func (Unimplemented) UnbanCommenter(w http.ResponseWriter, r *http.Request, _ ChatId, _ UserId, _ UnbanCommenterParams) {
	notImplemented(w, r)
}

func (Unimplemented) SetCommentNotifications(w http.ResponseWriter, r *http.Request, _ ChatId, _ SetCommentNotificationsParams) {
	notImplemented(w, r)
}

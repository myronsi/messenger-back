package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/myronsi/messenger-back/internal/store/redis"
)

var RateEncryptChat = redis.Rate{Name: "encrypt_chat", Rate: 60, Period: time.Hour, Burst: 10}

func (s *Server) EncryptChat(w http.ResponseWriter, r *http.Request, chatID ChatId, params EncryptChatParams) {
	if s.chats == nil {
		s.AuthServer.EncryptChat(w, r, chatID, params)
		return
	}
	s.chats.EncryptChat(w, r, chatID, params)
}

func (c *ChatServer) EncryptChat(w http.ResponseWriter, r *http.Request, chatID ChatId, _ EncryptChatParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	if !allow(w, r, c.o.Limiter, RateEncryptChat, strconv.FormatInt(p.UserID, 10), c.o.Log) {
		return
	}
	v, err := c.o.Service.Encrypt(r.Context(), p.UserID, id)
	if err != nil {
		serviceError(w, r, c.o.Log, "encrypt chat", err)
		return
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, PresentChat(v, c.o.BasePath))
}

func (s *Server) PreviewChatEncryption(w http.ResponseWriter, r *http.Request, chatID ChatId, params PreviewChatEncryptionParams) {
	if s.chats == nil {
		s.AuthServer.PreviewChatEncryption(w, r, chatID, params)
		return
	}
	s.chats.PreviewChatEncryption(w, r, chatID, params)
}

func (s *Server) DisableGroupEncryption(w http.ResponseWriter, r *http.Request, chatID ChatId, params DisableGroupEncryptionParams) {
	if s.chats == nil {
		s.AuthServer.DisableGroupEncryption(w, r, chatID, params)
		return
	}
	s.chats.DisableGroupEncryption(w, r, chatID, params)
}

func (s *Server) ListGroupHistoryRequests(w http.ResponseWriter, r *http.Request, chatID ChatId, params ListGroupHistoryRequestsParams) {
	if s.chats == nil {
		s.AuthServer.ListGroupHistoryRequests(w, r, chatID, params)
		return
	}
	s.chats.ListGroupHistoryRequests(w, r, chatID, params)
}

func (s *Server) CompleteGroupHistoryRequest(w http.ResponseWriter, r *http.Request, chatID ChatId, userID UserId, params CompleteGroupHistoryRequestParams) {
	if s.chats == nil {
		s.AuthServer.CompleteGroupHistoryRequest(w, r, chatID, userID, params)
		return
	}
	s.chats.CompleteGroupHistoryRequest(w, r, chatID, userID, params)
}

func (s *Server) ListGroupMemberIds(w http.ResponseWriter, r *http.Request, chatID ChatId, params ListGroupMemberIdsParams) {
	if s.chats == nil {
		s.AuthServer.ListGroupMemberIds(w, r, chatID, params)
		return
	}
	s.chats.ListGroupMemberIds(w, r, chatID, params)
}

func (c *ChatServer) caller(w http.ResponseWriter, r *http.Request, chatID ChatId) (int64, int64, bool) {
	p, ok := principalOr401(w, r)
	if !ok {
		return 0, 0, false
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return 0, 0, false
	}
	return p.UserID, id, true
}

func (c *ChatServer) PreviewChatEncryption(w http.ResponseWriter, r *http.Request, chatID ChatId, _ PreviewChatEncryptionParams) {
	userID, id, ok := c.caller(w, r, chatID)
	if !ok {
		return
	}
	pv, err := c.o.Service.EncryptionPreview(r.Context(), userID, id)
	if err != nil {
		serviceError(w, r, c.o.Log, "preview encryption", err)
		return
	}
	out := EncryptionPreview{MemberCount: pv.Members, NotReadyCount: pv.NotReady, Allowed: pv.Allowed}
	if pv.Reason != "" {
		reason := EncryptionPreviewReason(pv.Reason)
		out.Reason = &reason
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, out)
}

func (c *ChatServer) DisableGroupEncryption(w http.ResponseWriter, r *http.Request, chatID ChatId, _ DisableGroupEncryptionParams) {
	userID, id, ok := c.caller(w, r, chatID)
	if !ok || !c.changeAllowed(w, r, userID) {
		return
	}
	g, err := c.o.Service.DisableEncryption(r.Context(), userID, id)
	c.writeGroup(w, r, http.StatusOK, g, err, "disable encryption")
}

func (c *ChatServer) ListGroupHistoryRequests(w http.ResponseWriter, r *http.Request, chatID ChatId, _ ListGroupHistoryRequestsParams) {
	userID, id, ok := c.caller(w, r, chatID)
	if !ok {
		return
	}
	ids, err := c.o.Service.HistoryRequests(r.Context(), userID, id)
	if err != nil {
		serviceError(w, r, c.o.Log, "history requests", err)
		return
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, presentUserIDs(ids))
}

func (c *ChatServer) CompleteGroupHistoryRequest(w http.ResponseWriter, r *http.Request, chatID ChatId, userID UserId, _ CompleteGroupHistoryRequestParams) {
	caller, id, ok := c.caller(w, r, chatID)
	if !ok {
		return
	}
	target, ok := parseID(w, "user_id", userID)
	if !ok || !c.changeAllowed(w, r, caller) {
		return
	}
	if err := c.o.Service.HistoryDone(r.Context(), caller, id, target); err != nil {
		serviceError(w, r, c.o.Log, "history request done", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *ChatServer) ListGroupMemberIds(w http.ResponseWriter, r *http.Request, chatID ChatId, _ ListGroupMemberIdsParams) {
	userID, id, ok := c.caller(w, r, chatID)
	if !ok {
		return
	}
	ids, err := c.o.Service.MemberIDs(r.Context(), userID, id)
	if err != nil {
		serviceError(w, r, c.o.Log, "member ids", err)
		return
	}
	writeJSONCached(w, r, presentUserIDs(ids))
}

func presentUserIDs(ids []int64) UserIdList {
	out := UserIdList{UserIds: make([]Id, len(ids))}
	for i, id := range ids {
		out.UserIds[i] = FormatID(id)
	}
	return out
}

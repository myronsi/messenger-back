package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/myronsi/messenger-back/internal/chats"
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
	switch {
	case errors.Is(err, chats.ErrE2EEDisabled):
		notImplemented(w, r)
		return
	case errors.Is(err, chats.ErrE2EENotReady):
		WriteProblem(w, http.StatusConflict, ErrorCodeE2eeNotReady, ProblemError{Message: "both members must finish end-to-end encryption setup first"})
		return
	case err != nil:
		serviceError(w, r, c.o.Log, "encrypt chat", err)
		return
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, PresentChat(v, c.o.BasePath))
}

package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/myronsi/messenger-back/internal/chats"
	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
	"github.com/myronsi/messenger-back/internal/store/redis"
)

// ChatOptions configures the chat list, direct chat and request endpoints.
type ChatOptions struct {
	Service  *chats.Service
	Personal *Personal
	Limiter  RateAllower
	BasePath string
	Log      *slog.Logger
}

// ChatServer implements the chat list, direct chats, pins, read markers and approval requests.
type ChatServer struct{ o ChatOptions }

// NewChatServer returns the endpoints.
func NewChatServer(o ChatOptions) *ChatServer {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return &ChatServer{o: o}
}

// RateCreateChat limits new direct chats and requests per user.
var RateCreateChat = redis.Rate{Name: "create_chat", Rate: 60, Period: time.Hour, Burst: 20}

// PresentRole renders a group role. The contract knows no moderators: v1 moderators may only delete other
// members' messages, so they show as members (showing them as admins would offer controls that fail).
func PresentRole(r postgres.Role) GroupRole {
	switch r {
	case postgres.RoleOwner:
		return GroupRoleOwner
	case postgres.RoleAdmin:
		return GroupRoleAdmin
	case postgres.RoleModerator:
		return GroupRoleModerator
	}
	return GroupRoleMember
}

// PresentChat renders a chat as its viewer sees it.
func PresentChat(v chats.View, basePath string) Chat {
	c := v.Entry.Chat
	out := Chat{
		Id: FormatID(c.ID), Type: ChatType(c.Type), IsPinned: v.Entry.PinnedAt != nil,
		IsArchived: v.Entry.ArchivedAt != nil, IsRequest: v.Entry.IsRequest, UnreadCount: int(v.Unread), UnreadMentionsCount: v.UnreadMentions, PinnedMessageCount: v.PinnedMessages, CreatedAt: utc(c.CreatedAt),
	}
	if c.EncryptedSince != nil {
		since := utc(*c.EncryptedSince)
		out.EncryptedSince = &since
	}
	if c.EncryptedUntil != nil {
		until := utc(*c.EncryptedUntil)
		out.EncryptedUntil = &until
	}
	if v.Entry.PinnedAt != nil && v.Entry.PinPosition != nil {
		position := int(*v.Entry.PinPosition)
		out.PinPosition = &position
	}
	if v.FirstUnread != nil {
		id := FormatID(*v.FirstUnread)
		out.FirstUnreadMessageId = &id
	}
	if r := v.Entry.LastReadMessageID; r != nil {
		id := FormatID(*r)
		out.LastReadMessageId = &id
	}
	if c.Type == postgres.ChatDirect {
		if v.Peer != nil {
			p := PresentUser(*v.Peer)
			accepts := v.PeerVoice
			p.CanSendVoiceVideo = &accepts
			out.Peer = &p
			out.Name = v.Peer.DisplayName
			if v.Peer.ContactName != nil {
				out.Name = *v.Peer.ContactName
			}
			out.AvatarUrl = v.Peer.AvatarURL
		}
	} else {
		if c.Name != nil {
			out.Name = *c.Name
		}
		if c.AvatarAttachmentID != nil {
			url := basePath + "/attachments/" + c.AvatarAttachmentID.String() + "/content"
			out.AvatarUrl = &url
		}
		role := PresentRole(v.Entry.Role)
		out.MyRole = &role
		mode := presentGroupMode(c)
		out.GroupMode = &mode
	}
	if l := v.Last; l != nil {
		parts := MessageParts{Sender: l.Sender, Attachment: l.Attachment, Sticker: l.Sticker, BasePath: basePath, ForwardLink: l.ForwardLink}
		for _, m := range l.ReadBy {
			parts.ReadBy = append(parts.ReadBy, ReadReceipt{UserId: FormatID(m.UserID), ReadAt: utc(*m.At)})
		}
		msg := PresentMessage(l.Message, parts)
		if l.Message.Envelope != nil && len(*l.Message.Envelope) > MaxPreviewEnvelope && msg.Encrypted != nil {
			truncated := true
			msg.Encrypted, msg.Franking, msg.EncryptedTruncated = nil, nil, &truncated
		}
		out.LastMessage = &msg
	}
	return out
}

const MaxPreviewEnvelope = 3 << 10

// PresentRequest renders an approval request for its recipient.
func PresentRequest(r chats.RequestView) ApprovalRequest {
	out := ApprovalRequest{
		Id: FormatID(r.Request.ID), Type: ApprovalRequestType(r.Request.Type), Status: ApprovalRequestStatus(r.Request.Status),
		Requester: PresentUser(r.Requester), GroupName: r.GroupName, CreatedAt: utc(r.Request.CreatedAt),
	}
	if r.Request.Type == postgres.RequestDirectMessage {
		out.Preview = r.Request.MessageText
		if r.Request.ReservedChatID != nil {
			id := FormatID(*r.Request.ReservedChatID)
			out.ChatId = &id
		}
		if env, commitment, ok := chats.RequestEnvelope(r.Request); ok {
			out.PreviewEncrypted = &E2EEEnvelope{
				Algorithm: E2EEEnvelopeAlgorithm(env.Algorithm), Ciphertext: env.Ciphertext, SessionId: env.SessionID, SenderKey: env.SenderKey, DeviceId: env.DeviceID,
			}
			if commitment != "" {
				out.PreviewFranking = &E2EERequestFranking{Commitment: commitment}
			}
		}
	}
	return out
}

// serviceError answers a failure of the chat or message service.
func serviceError(w http.ResponseWriter, r *http.Request, log *slog.Logger, what string, err error) {
	// The text after the sentinel ("invalid request: initial_message is too long") is safe to show.
	details := func() []ProblemError {
		_, msg, ok := strings.Cut(err.Error(), ": ")
		if !ok || msg == "" {
			return nil
		}
		return []ProblemError{{Message: msg}}
	}
	if writeIfRestricted(w, err) {
		return
	}
	switch {
	case errors.Is(err, chats.ErrE2EEDisabled):
		notImplemented(w, r)
	case errors.Is(err, chats.ErrE2EENotReady):
		WriteProblem(w, http.StatusConflict, ErrorCodeE2eeNotReady, details()...)
	case errors.Is(err, chats.ErrOnboardingClosed):
		WriteProblem(w, http.StatusForbidden, ErrorCodeE2eeOnboardingClosed, details()...)
	case errors.Is(err, chats.ErrChatPublic):
		WriteProblem(w, http.StatusConflict, ErrorCodeChatPublic, details()...)
	case errors.Is(err, chats.ErrClearNotEncrypted):
		WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeChatNotEncrypted, details()...)
	case errors.Is(err, chats.ErrChatEncrypted):
		WriteProblem(w, http.StatusConflict, ErrorCodeChatEncrypted, details()...)
	case errors.Is(err, chats.ErrBadCursor):
		WriteProblem(w, http.StatusBadRequest, ErrorCodeInvalidRequest, ProblemError{Field: "after", Message: "unknown cursor"})
	case errors.Is(err, messages.ErrNotFound):
		WriteProblem(w, http.StatusNotFound, ErrorCodeNotFound)
	case errors.Is(err, messages.ErrBlocked):
		WriteProblem(w, http.StatusForbidden, ErrorCodeBlockedByUser)
	case errors.Is(err, messages.ErrPollClosed):
		WriteProblem(w, http.StatusConflict, ErrorCodePollClosed)
	case errors.Is(err, messages.ErrQuizAnswered):
		WriteProblem(w, http.StatusConflict, ErrorCodeQuizAnswered)
	case errors.Is(err, messages.ErrForbidden):
		var field *messages.FieldForbiddenError
		if errors.As(err, &field) {
			WriteProblem(w, http.StatusForbidden, ErrorCodeForbidden, ProblemError{Field: field.Field, Message: field.Message})
			return
		}
		WriteProblem(w, http.StatusForbidden, ErrorCodeForbidden)
	case errors.Is(err, chats.ErrNameTaken):
		WriteProblem(w, http.StatusConflict, ErrorCodeAlreadyExists, details()...)
	case errors.Is(err, chats.ErrLimit), errors.Is(err, messages.ErrLimit):
		WriteProblem(w, http.StatusConflict, ErrorCodeLimitReached, details()...)
	case errors.Is(err, messages.ErrChatEncrypted):
		WriteProblem(w, http.StatusConflict, ErrorCodeChatEncrypted, details()...)
	case errors.Is(err, messages.ErrChatNotEncrypted):
		WriteProblem(w, http.StatusConflict, ErrorCodeChatNotEncrypted, details()...)
	case errors.Is(err, chats.ErrConflict), errors.Is(err, messages.ErrConflict):
		WriteProblem(w, http.StatusConflict, ErrorCodeConflict, details()...)
	case errors.Is(err, messages.ErrInvalid):
		WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, details()...)
	case errors.Is(err, messages.ErrTooLarge):
		WriteProblem(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, details()...)
	case errors.Is(err, messages.ErrRateLimited):
		WriteProblem(w, http.StatusTooManyRequests, ErrorCodeRateLimited, details()...)
	case errors.Is(err, messages.ErrUnavailable):
		log.WarnContext(r.Context(), what, "error", err)
		w.Header().Set("Retry-After", "2")
		WriteProblem(w, http.StatusServiceUnavailable, ErrorCodeInternalError)
	default:
		log.ErrorContext(r.Context(), what, "error", err)
		WriteProblem(w, http.StatusInternalServerError, ErrorCodeInternalError)
	}
}

// parseID reads a path or body id; a malformed one is answered with 400.
func parseID(w http.ResponseWriter, field, s string) (int64, bool) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		WriteProblem(w, http.StatusBadRequest, ErrorCodeInvalidRequest, ProblemError{Field: field, Message: "not an id"})
		return 0, false
	}
	return id, true
}

func cursorParam(after *After) string {
	if after == nil {
		return ""
	}
	return *after
}

// ListChats implements GET /chats.
func (c *ChatServer) ListChats(w http.ResponseWriter, r *http.Request, params ListChatsParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	requests := new(bool)
	if params.Folder != nil {
		if !params.Folder.Valid() {
			WriteProblem(w, http.StatusBadRequest, ErrorCodeInvalidRequest, ProblemError{Field: "folder", Message: "must be main, requests or all"})
			return
		}
		switch *params.Folder {
		case ListChatsParamsFolderRequests:
			*requests = true
		case ListChatsParamsFolderAll:
			requests = nil
		}
	}
	views, next, err := c.o.Service.List(r.Context(), p.UserID, params.Archived, requests, cursorParam(params.After), pageLimit(params.Limit))
	if err != nil {
		serviceError(w, r, c.o.Log, "list chats", err)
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

// GetChat implements GET /chats/{id}.
func (c *ChatServer) GetChat(w http.ResponseWriter, r *http.Request, chatID ChatId, _ GetChatParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	v, err := c.o.Service.Get(r.Context(), p.UserID, id)
	if err != nil {
		serviceError(w, r, c.o.Log, "get chat", err)
		return
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, PresentChat(v, c.o.BasePath))
}

// CreateChat implements POST /chats: 201 for a new chat, 200 for an existing one, 202 when the other user
// approves first.
func (c *ChatServer) CreateChat(w http.ResponseWriter, r *http.Request, _ CreateChatParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	var body CreateChatRequest
	if !decode(w, r, &body) {
		return
	}
	other, ok := parseID(w, "user_id", body.UserId)
	if !ok {
		return
	}
	if !allow(w, r, c.o.Limiter, RateCreateChat, strconv.FormatInt(p.UserID, 10), c.o.Log) {
		return
	}
	var enc *chats.InitialEncrypted
	if body.InitialEncrypted != nil {
		enc = &chats.InitialEncrypted{
			Envelope: envelopeFrom(body.InitialEncrypted.Encrypted), FrankingCommitment: body.InitialEncrypted.FrankingCommitment, SessionID: p.SessionID,
		}
	}
	res, err := c.o.Service.CreateDirectWith(r.Context(), p.UserID, other, body.InitialMessage, enc)
	if err != nil {
		serviceError(w, r, c.o.Log, "create chat", err)
		return
	}
	noStore(w)
	switch {
	case res.Request != nil:
		writeJSONStatus(w, http.StatusAccepted, PresentRequest(*res.Request))
	case res.New:
		writeJSONStatus(w, http.StatusCreated, PresentChat(*res.Chat, c.o.BasePath))
	default:
		writeJSONStatus(w, http.StatusOK, PresentChat(*res.Chat, c.o.BasePath))
	}
}

// DeleteChat implements DELETE /chats/{id}.
func (c *ChatServer) DeleteChat(w http.ResponseWriter, r *http.Request, chatID ChatId, params DeleteChatParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	if params.Scope != nil && !params.Scope.Valid() {
		WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "scope", Message: "must be me or everyone"})
		return
	}
	del := c.o.Service.Delete
	if params.Scope != nil && *params.Scope == DeleteChatParamsScopeMe {
		del = c.o.Service.DeleteForMe
	}
	if err := del(r.Context(), p.UserID, id); err != nil {
		serviceError(w, r, c.o.Log, "delete chat", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *ChatServer) ClearChatHistory(w http.ResponseWriter, r *http.Request, chatID ChatId, _ ClearChatHistoryParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	var body ClearHistoryRequest
	if !decode(w, r, &body) {
		return
	}
	if !body.Scope.Valid() {
		WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "scope", Message: "must be me or everyone"})
		return
	}
	upTo := chats.ClearUpToNewest
	if body.UpTo != nil {
		if !body.UpTo.Valid() {
			WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "up_to", Message: "must be newest or encryption"})
			return
		}
		upTo = string(*body.UpTo)
	}
	if err := c.o.Service.ClearHistoryUpTo(r.Context(), p.UserID, id, string(body.Scope), upTo); err != nil {
		serviceError(w, r, c.o.Log, "clear chat history", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PinChat implements PUT /chats/{id}/pin.
func (c *ChatServer) PinChat(w http.ResponseWriter, r *http.Request, chatID ChatId, _ PinChatParams) {
	c.pin(w, r, chatID, true)
}

// UnpinChat implements DELETE /chats/{id}/pin.
func (c *ChatServer) UnpinChat(w http.ResponseWriter, r *http.Request, chatID ChatId, _ UnpinChatParams) {
	c.pin(w, r, chatID, false)
}

func (c *ChatServer) pin(w http.ResponseWriter, r *http.Request, chatID string, on bool) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	var err error
	if on {
		err = c.o.Service.Pin(r.Context(), p.UserID, id)
	} else {
		err = c.o.Service.Unpin(r.Context(), p.UserID, id)
	}
	if err != nil {
		serviceError(w, r, c.o.Log, "pin chat", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ArchiveChat implements PUT /chats/{id}/archive.
func (c *ChatServer) ArchiveChat(w http.ResponseWriter, r *http.Request, chatID ChatId, _ ArchiveChatParams) {
	c.archive(w, r, chatID, true)
}

// UnarchiveChat implements DELETE /chats/{id}/archive.
func (c *ChatServer) UnarchiveChat(w http.ResponseWriter, r *http.Request, chatID ChatId, _ UnarchiveChatParams) {
	c.archive(w, r, chatID, false)
}

func (c *ChatServer) archive(w http.ResponseWriter, r *http.Request, chatID string, on bool) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	if err := c.o.Service.SetArchived(r.Context(), p.UserID, id, on); err != nil {
		serviceError(w, r, c.o.Log, "archive chat", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ReorderPinnedChats implements PUT /chats/pins/order.
func (c *ChatServer) ReorderPinnedChats(w http.ResponseWriter, r *http.Request, _ ReorderPinnedChatsParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	var body PinOrderRequest
	if !decode(w, r, &body) {
		return
	}
	if len(body.ChatIds) > 10 {
		WriteProblem(w, http.StatusUnprocessableEntity, ErrorCodeValidationFailed, ProblemError{Field: "chat_ids", Message: "at most 10"})
		return
	}
	ids := make([]int64, 0, len(body.ChatIds))
	for _, raw := range body.ChatIds {
		id, ok := parseID(w, "chat_ids", raw)
		if !ok {
			return
		}
		ids = append(ids, id)
	}
	if err := c.o.Service.ReorderPins(r.Context(), p.UserID, ids); err != nil {
		serviceError(w, r, c.o.Log, "reorder pinned chats", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// MarkChatRead implements POST /chats/{id}/read.
func (c *ChatServer) MarkChatRead(w http.ResponseWriter, r *http.Request, chatID ChatId, _ MarkChatReadParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	var body MarkReadRequest
	if !decode(w, r, &body) {
		return
	}
	msg, ok := parseID(w, "message_id", body.MessageId)
	if !ok {
		return
	}
	n, err := c.o.Service.MarkRead(r.Context(), p.UserID, id, msg)
	if err != nil {
		serviceError(w, r, c.o.Log, "mark read", err)
		return
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, map[string]int{"unread_count": n})
}

// ListApprovalRequests implements GET /requests.
func (c *ChatServer) ListApprovalRequests(w http.ResponseWriter, r *http.Request, params ListApprovalRequestsParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	reqs, next, err := c.o.Service.Requests(r.Context(), p.UserID, cursorParam(params.After), pageLimit(params.Limit))
	if err != nil {
		serviceError(w, r, c.o.Log, "list requests", err)
		return
	}
	items := make([]ApprovalRequest, len(reqs))
	for i, rv := range reqs {
		items[i] = PresentRequest(rv)
	}
	var cursor *Cursor
	if next != "" {
		cursor = &next
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, map[string]any{"items": items, "next_cursor": cursor})
}

// ApproveRequest implements POST /requests/{id}/approve.
func (c *ChatServer) ApproveRequest(w http.ResponseWriter, r *http.Request, requestID RequestId, _ ApproveRequestParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "request_id", requestID)
	if !ok {
		return
	}
	v, err := c.o.Service.Approve(r.Context(), p.UserID, id)
	if err != nil {
		serviceError(w, r, c.o.Log, "approve request", err)
		return
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, PresentChat(v, c.o.BasePath))
}

// RejectRequest implements POST /requests/{id}/reject.
func (c *ChatServer) RejectRequest(w http.ResponseWriter, r *http.Request, requestID RequestId, _ RejectRequestParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "request_id", requestID)
	if !ok {
		return
	}
	if err := c.o.Service.Reject(r.Context(), p.UserID, id); err != nil {
		serviceError(w, r, c.o.Log, "reject request", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *ChatServer) AcceptChatRequest(w http.ResponseWriter, r *http.Request, chatID ChatId, _ AcceptChatRequestParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	id, ok := parseID(w, "chat_id", chatID)
	if !ok {
		return
	}
	if err := c.o.Service.Accept(r.Context(), p.UserID, id); err != nil {
		serviceError(w, r, c.o.Log, "accept chat request", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *ChatServer) CountChatRequests(w http.ResponseWriter, r *http.Request, _ CountChatRequestsParams) {
	p, ok := principalOr401(w, r)
	if !ok {
		return
	}
	n, err := c.o.Service.RequestCount(r.Context(), p.UserID)
	if err != nil {
		serviceError(w, r, c.o.Log, "count chat requests", err)
		return
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, ChatRequestCount{RequestsCount: int(n)})
}

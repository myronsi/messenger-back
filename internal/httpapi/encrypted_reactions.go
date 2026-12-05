package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/myronsi/messenger-back/internal/store/scylla"
)

func PresentEncryptedReaction(r scylla.EnvelopeReaction) EncryptedReaction {
	out := EncryptedReaction{ReactionId: FormatID(r.ReactionID), UserId: FormatID(r.UserID), CreatedAt: r.CreatedAt.UTC(), Franking: presentFranking(&r.Envelope)}
	if e := presentEnvelope(&r.Envelope); e != nil {
		out.Encrypted = *e
	}
	return out
}

func presentEncryptedReactions(rows []scylla.EnvelopeReaction) []EncryptedReaction {
	out := make([]EncryptedReaction, len(rows))
	for i, r := range rows {
		out[i] = PresentEncryptedReaction(r)
	}
	return out
}

func parseReactionCursor(s string) (*scylla.ReactionCursor, bool) {
	u, rx, found := strings.Cut(s, "_")
	user, err1 := strconv.ParseInt(u, 10, 64)
	reaction, err2 := strconv.ParseInt(rx, 10, 64)
	if !found || err1 != nil || err2 != nil {
		return nil, false
	}
	return &scylla.ReactionCursor{UserID: user, ReactionID: reaction}, true
}

func (m *MessageServer) ListEncryptedReactions(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, params ListEncryptedReactionsParams) {
	user, chat, msg, ok := m.pollTarget(w, r, chatID, messageID)
	if !ok {
		return
	}
	var after *scylla.ReactionCursor
	if params.After != nil {
		if after, ok = parseReactionCursor(*params.After); !ok {
			WriteProblem(w, http.StatusBadRequest, ErrorCodeInvalidRequest, ProblemError{Field: "after", Message: "unknown cursor"})
			return
		}
	}
	limit := 50
	if params.Limit != nil {
		limit = *params.Limit
	}
	page, err := m.o.Service.ListEncryptedReactions(r.Context(), user, chat, msg, after, limit)
	if err != nil {
		serviceError(w, r, m.o.Log, "encrypted reactions", err)
		return
	}
	out := EncryptedReactionPage{Items: presentEncryptedReactions(page.Items)}
	if page.Next != nil {
		c := strconv.FormatInt(page.Next.UserID, 10) + "_" + strconv.FormatInt(page.Next.ReactionID, 10)
		out.NextCursor = &c
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, out)
}

func (s *Server) ListEncryptedReactions(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, params ListEncryptedReactionsParams) {
	if s.messages == nil {
		s.AuthServer.ListEncryptedReactions(w, r, chatID, messageID, params)
		return
	}
	s.messages.ListEncryptedReactions(w, r, chatID, messageID, params)
}

func (Unimplemented) ListEncryptedReactions(w http.ResponseWriter, r *http.Request, _ ChatId, _ MessageId, _ ListEncryptedReactionsParams) {
	notImplemented(w, r)
}

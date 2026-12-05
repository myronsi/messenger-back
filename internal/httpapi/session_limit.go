package httpapi

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/auth"
)

func writeSessionLimit(w http.ResponseWriter, e *auth.SessionLimitError) {
	sessions := make([]Session, 0, len(e.Sessions))
	for _, s := range e.Sessions {
		exp := s.ExpiresAt
		sessions = append(sessions, Session{
			Id:         s.ID,
			Device:     s.UserAgent,
			CreatedAt:  s.CreatedAt,
			LastUsedAt: s.LastActiveAt,
			ExpiresAt:  &exp,
			Location:   apiLocation(s.Location),
		})
	}
	noStore(w)
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(struct {
		Type         string    `json:"type"`
		Title        string    `json:"title"`
		Status       int       `json:"status"`
		Code         ErrorCode `json:"code"`
		PendingLogin string    `json:"pending_login"`
		ExpiresIn    int       `json:"expires_in"`
		Sessions     []Session `json:"sessions"`
	}{
		Type: "about:blank", Title: http.StatusText(http.StatusConflict), Status: http.StatusConflict,
		Code: ErrorCodeSessionLimitReached, PendingLogin: e.PendingLogin,
		ExpiresIn: max(int(e.ExpiresIn/time.Second), 1), Sessions: sessions,
	})
}

func (a *AuthServer) ResolveSessionLimit(w http.ResponseWriter, r *http.Request, _ ResolveSessionLimitParams) {
	var body struct {
		PendingLogin    string    `json:"pending_login"`
		RevokeSessionID uuid.UUID `json:"revoke_session_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	ts, err := a.svc.ResolveSessionLimit(r.Context(), a.clientOf(r), body.PendingLogin, body.RevokeSessionID)
	if err != nil {
		a.fail(w, r, err, false)
		return
	}
	a.writeTokens(w, http.StatusOK, ts)
}

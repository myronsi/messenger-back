package httpapi

import (
	"net/http"
	"strconv"

	"github.com/myronsi/messenger-back/internal/auth"
)

func (a *AuthServer) GetRecoveryKey(w http.ResponseWriter, r *http.Request, _ GetRecoveryKeyParams) {
	p, ok := a.principal(w, r)
	if !ok {
		return
	}
	status, err := a.svc.RecoveryKeyStatus(r.Context(), p)
	if err != nil {
		a.fail(w, r, err, true)
		return
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, status)
}

func (a *AuthServer) ReplaceRecoveryKey(w http.ResponseWriter, r *http.Request, _ ReplaceRecoveryKeyParams) {
	p, ok := a.principal(w, r)
	if !ok {
		return
	}
	var body struct {
		Password         string `json:"password"`
		Code             string `json:"code"`
		RecoveryVerifier string `json:"recovery_verifier"`
	}
	if !decode(w, r, &body) {
		return
	}
	key, err := a.svc.ReplaceRecoveryKey(r.Context(), a.clientOf(r), p, body.Password, body.Code, body.RecoveryVerifier)
	if err != nil {
		a.fail(w, r, err, true)
		return
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, RecoveryKeyResult{RecoveryKey: shownRecoveryKey(key)})
}

func (a *AuthServer) RecoverWithKey(w http.ResponseWriter, r *http.Request, _ RecoverWithKeyParams) {
	var body struct {
		Username            string `json:"username"`
		RecoveryKey         string `json:"recovery_key"`
		RecoveryVerifier    string `json:"recovery_verifier"`
		NewPassword         string `json:"new_password"`
		Code                string `json:"code"`
		NewRecoveryVerifier string `json:"new_recovery_verifier"`
	}
	if !decode(w, r, &body) {
		return
	}
	proof := body.RecoveryKey
	if body.RecoveryVerifier != "" {
		if proof != "" {
			a.fail(w, r, auth.ErrRecoveryKey, false)
			return
		}
		proof = body.RecoveryVerifier
	}
	tokens, err := a.svc.RecoverWithKey(r.Context(), a.clientOf(r), body.Username, proof, body.NewPassword, body.Code, body.NewRecoveryVerifier)
	if err != nil {
		a.fail(w, r, err, false)
		return
	}
	a.setRefreshCookie(w, tokens)
	noStore(w)
	writeJSONStatus(w, http.StatusOK, recoveryTokens(tokens, false))
}

func (a *AuthServer) ListSecurityEvents(w http.ResponseWriter, r *http.Request, _ ListSecurityEventsParams) {
	p, ok := a.principal(w, r)
	if !ok {
		return
	}
	events, err := a.svc.SecurityEvents(r.Context(), p)
	if err != nil {
		a.fail(w, r, err, true)
		return
	}
	items := make([]map[string]any, 0, len(events))
	for _, e := range events {
		items = append(items, map[string]any{"id": strconv.FormatInt(e.ID, 10), "type": e.Type, "created_at": e.CreatedAt, "user_agent": e.UserAgent, "location": apiLocation(e.Location)})
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, map[string]any{"items": items})
}

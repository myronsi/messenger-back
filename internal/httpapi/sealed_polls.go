package httpapi

import (
	"encoding/base64"
	"net/http"
	"strconv"

	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

func PresentSealedPoll(v messages.PollView) SealedPoll {
	p := v.Poll
	out := SealedPoll{
		Anonymous: p.Anonymous, Quiz: p.RevealKey != nil, CloseAt: utcPtr(p.CloseAt), ClosedAt: utcPtr(p.ClosedAt),
		CanClose: v.CanClose, Version: p.Version, MyVote: v.MyVote, VotesVisible: v.ResultsVisible,
	}
	if v.ResultsVisible {
		n := p.Voters
		out.TotalVoters, out.RevealKey = &n, p.RevealKey
	}
	return out
}

func presentSealedVotes(p postgres.Poll, votes []postgres.SealedVote) []SealedVote {
	out := make([]SealedVote, len(votes))
	for i, v := range votes {
		item := SealedVote{Ciphertext: v.Ciphertext, Version: v.Version}
		if p.Anonymous {
			slot := base64.RawURLEncoding.EncodeToString(v.Slot)
			item.Slot = &slot
		} else {
			id := FormatID(v.VoterID)
			item.VoterId = &id
		}
		out[i] = item
	}
	return out
}

func (m *MessageServer) VoteSealedPoll(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, _ VoteSealedPollParams) {
	user, chat, msg, ok := m.pollTarget(w, r, chatID, messageID)
	if !ok {
		return
	}
	var body SealedVoteRequest
	if !decode(w, r, &body) {
		return
	}
	if !allow(w, r, m.o.Limiter, RateVote, strconv.FormatInt(user, 10), m.o.Log) {
		return
	}
	view, err := m.o.Service.VoteSealed(r.Context(), user, chat, msg, body.Ciphertext)
	if err != nil {
		serviceError(w, r, m.o.Log, "sealed vote", err)
		return
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, PresentSealedPoll(view))
}

func (m *MessageServer) ListSealedVotes(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, params ListSealedVotesParams) {
	user, chat, msg, ok := m.pollTarget(w, r, chatID, messageID)
	if !ok {
		return
	}
	after := 0
	if params.After != nil {
		after = *params.After
	}
	page, err := m.o.Service.SealedVotes(r.Context(), user, chat, msg, after)
	if err != nil {
		serviceError(w, r, m.o.Log, "sealed votes", err)
		return
	}
	view := PresentSealedPoll(page.View)
	out := SealedVotesPage{Visible: page.Visible, Version: view.Version, TotalVoters: view.TotalVoters, RevealKey: view.RevealKey, Votes: []SealedVote{}}
	if page.Visible {
		out.Votes = presentSealedVotes(page.View.Poll, page.Votes)
	}
	noStore(w)
	writeJSONStatus(w, http.StatusOK, out)
}

func (s *Server) VoteSealedPoll(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, params VoteSealedPollParams) {
	if s.messages == nil {
		s.AuthServer.VoteSealedPoll(w, r, chatID, messageID, params)
		return
	}
	s.messages.VoteSealedPoll(w, r, chatID, messageID, params)
}

func (s *Server) ListSealedVotes(w http.ResponseWriter, r *http.Request, chatID ChatId, messageID MessageId, params ListSealedVotesParams) {
	if s.messages == nil {
		s.AuthServer.ListSealedVotes(w, r, chatID, messageID, params)
		return
	}
	s.messages.ListSealedVotes(w, r, chatID, messageID, params)
}

func (Unimplemented) VoteSealedPoll(w http.ResponseWriter, r *http.Request, _ ChatId, _ MessageId, _ VoteSealedPollParams) {
	notImplemented(w, r)
}

func (Unimplemented) ListSealedVotes(w http.ResponseWriter, r *http.Request, _ ChatId, _ MessageId, _ ListSealedVotesParams) {
	notImplemented(w, r)
}

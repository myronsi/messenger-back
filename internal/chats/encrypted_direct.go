package chats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/myronsi/messenger-back/internal/messages"
	"github.com/myronsi/messenger-back/internal/store/postgres"
)

type InitialEncrypted struct {
	Envelope           messages.Envelope
	FrankingCommitment string
	SessionID          uuid.UUID
}

type requestEnvelope struct {
	messages.Envelope
	FrankingCommitment string `json:"franking_commitment"`
}

func (e InitialEncrypted) stored() *string {
	b, _ := json.Marshal(requestEnvelope{Envelope: e.Envelope, FrankingCommitment: e.FrankingCommitment})
	s := string(b)
	return &s
}

func RequestEnvelope(r postgres.ApprovalRequest) (*messages.Envelope, string, bool) {
	if r.Envelope == nil {
		return nil, "", false
	}
	var e requestEnvelope
	if err := json.Unmarshal([]byte(*r.Envelope), &e); err != nil {
		return nil, "", false
	}
	return &e.Envelope, e.FrankingCommitment, true
}

func (s *Service) pairReady(ctx context.Context, a, b int64) (bool, error) {
	if s.d.E2EE == nil || s.onboardingStopped() {
		return false, nil
	}
	ready, err := s.d.E2EE.Ready(ctx, []int64{a, b})
	if err != nil {
		return false, unavailable(err)
	}
	return ready, nil
}

func (s *Service) startsEncrypted(ctx context.Context, a, b int64, ready bool) (bool, error) {
	if a == b {
		return ready, nil
	}
	reqs, err := s.d.Store.Approvals().PendingBetween(ctx, a, b)
	if err != nil {
		return false, unavailable(err)
	}
	_, encrypted := postgres.DirectStartsEncrypted(reqs, ready)
	return encrypted, nil
}

var (
	errStartsPlain     = fmt.Errorf("%w: the chat starts plain (a person has no setup, or a plain request of the pair is waiting); send initial_message", messages.ErrChatNotEncrypted)
	errStartsEncrypted = fmt.Errorf("%w: the chat starts encrypted; send the first message as initial_encrypted", messages.ErrChatEncrypted)
)

func checkFirstMessage(encrypted bool, initial *string, enc *InitialEncrypted) (*bool, error) {
	switch {
	case enc != nil && initial != nil:
		return nil, fmt.Errorf("%w: send initial_message or initial_encrypted, not both", ErrInvalid)
	case enc != nil && !encrypted:
		return nil, errStartsPlain
	case initial != nil && encrypted:
		return nil, errStartsEncrypted
	case enc != nil:
		want := true
		return &want, nil
	case initial != nil:
		want := false
		return &want, nil
	}
	return nil, nil
}

func startModeError(err error, want *bool) error {
	if !errors.Is(err, postgres.ErrStartMode) || want == nil {
		return err
	}
	if *want {
		return errStartsPlain
	}
	return errStartsEncrypted
}

func firstAttached(req postgres.ApprovalRequest, d postgres.DirectRequest) bool {
	sameText := d.MessageText != nil && req.MessageText != nil && *req.MessageText == *d.MessageText
	sameEnvelope := d.Envelope != nil && req.Envelope != nil && *req.Envelope == *d.Envelope
	return sameText || sameEnvelope
}

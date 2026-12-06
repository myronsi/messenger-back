package chats

import (
	"context"
	"encoding/json"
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
	if s.d.E2EE == nil {
		return false, nil
	}
	ready, err := s.d.E2EE.Ready(ctx, []int64{a, b})
	if err != nil {
		return false, unavailable(err)
	}
	return ready, nil
}

func checkFirstMessage(ready bool, initial *string, enc *InitialEncrypted) error {
	switch {
	case enc != nil && initial != nil:
		return fmt.Errorf("%w: send initial_message or initial_encrypted, not both", ErrInvalid)
	case enc != nil && !ready:
		return fmt.Errorf("%w: an encrypted first message needs both people to have finished setup", messages.ErrChatNotEncrypted)
	case initial != nil && ready:
		return fmt.Errorf("%w: the chat starts encrypted; send the first message as initial_encrypted", messages.ErrChatEncrypted)
	}
	return nil
}

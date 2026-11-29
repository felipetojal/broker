package auth

import (
	"time"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
)

// State é a mensagem enviada ao investidor ao conectar ou reconectar.
type State struct {
	Type      string    `json:"type"`
	ExpiresAt time.Time `json:"session_expires_at"`
	user.Snapshot
}

// State monta o retrato atual da conta dona da sessão.
func (s *Service) State(session Session) (State, error) {
	snapshot, err := s.users.Snapshot(session.UserID)
	if err != nil {
		return State{}, err
	}
	return State{Type: "session", ExpiresAt: session.ExpiresAt, Snapshot: snapshot}, nil
}

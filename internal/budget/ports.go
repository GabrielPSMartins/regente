package budget

import (
	"context"
	"time"
)

// UsageRepository persiste o consumo e os limites.
type UsageRepository interface {
	AddUsage(ctx context.Context, r Record) error
	// UsageByAgent soma o consumo por agente em [from, to).
	UsageByAgent(ctx context.Context, owner string, from, to time.Time) ([]AgentTotals, error)
	// Spent soma o custo da pessoa e, dentro dele, o do agente em [from, to).
	Spent(ctx context.Context, owner, agentID string, from, to time.Time) (total, agent float64, err error)

	Limits(ctx context.Context, owner string) ([]Limit, error)
	SetLimit(ctx context.Context, owner string, l Limit) error
	DeleteLimit(ctx context.Context, owner, agentID string) error // ErrNotFound
}

// AgentOwners diz quem é dono de um agente (port para o módulo agents).
type AgentOwners interface {
	OwnerOf(ctx context.Context, agentID string) (string, error) // ErrAgentNotFound
}

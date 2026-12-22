package policy

import (
	"context"
	"time"
)

// RuleRepository persiste a política dos agentes.
type RuleRepository interface {
	// Policy devolve nível e regras; agente sem política gravada usa LevelAsk.
	Policy(ctx context.Context, agentID string) (Policy, error)
	SetLevel(ctx context.Context, agentID string, l Level, at time.Time) error
	AddRule(ctx context.Context, r Rule) error // ErrRuleConflict, ErrTooManyRules
	DeleteRule(ctx context.Context, agentID, ruleID string) error
}

// AgentOwners diz quem é dono de um agente (port para o módulo agents).
type AgentOwners interface {
	OwnerOf(ctx context.Context, agentID string) (string, error) // ErrAgentNotFound
}

// Workspaces resolve caminhos dentro do workspace de um agente.
type Workspaces interface {
	Resolve(agentID, p string) (rel string, err error)
	// Root é o caminho real do workspace.
	Root(agentID string) (string, error)
}

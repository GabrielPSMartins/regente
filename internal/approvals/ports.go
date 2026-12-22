package approvals

import (
	"context"
	"time"
)

// Repository persiste os pedidos.
type Repository interface {
	// Insert grava um pedido pendente; ErrTooManyPending se a pessoa já tem MaxPending.
	Insert(ctx context.Context, a Approval) error
	Get(ctx context.Context, id string) (Approval, error) // ErrNotFound
	// List devolve os mais novos primeiro, sem Input.
	List(ctx context.Context, ownerID string, onlyPending bool, limit int) ([]Approval, error)
	// Finish tira o pedido de pendente uma única vez; ErrNotPending se outro
	// já o fez ou se, para Approved e Denied, o prazo passou.
	Finish(ctx context.Context, id string, s Status, at time.Time) error
	// ExpireAll encerra o que ficou pendente de um processo anterior.
	ExpireAll(ctx context.Context, at time.Time) (int64, error)
}

// Rules cria regras permanentes (port para o módulo policy).
type Rules interface {
	Allow(ctx context.Context, userID, agentID, tool, scope string) (ruleID string, err error)
}

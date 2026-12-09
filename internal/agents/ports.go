package agents

import "context"

// Repository persiste agentes.
type Repository interface {
	Insert(ctx context.Context, a Agent) error // ErrNameConflict
	Update(ctx context.Context, a Agent) error // ErrNotFound, ErrNameConflict
	Get(ctx context.Context, id string) (Agent, error)
	ListByOwner(ctx context.Context, owner string) ([]Agent, error)
	Delete(ctx context.Context, id string) error // ErrNotFound
}

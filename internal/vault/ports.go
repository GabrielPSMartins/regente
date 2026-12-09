package vault

import "context"

// Repository persiste segredos cifrados.
type Repository interface {
	Insert(ctx context.Context, r Record) error         // ErrNameConflict se (owner, name) já existe
	Update(ctx context.Context, r Record) error         // substitui ciphertext e versão; ErrNotFound
	Get(ctx context.Context, id string) (Record, error) // ErrNotFound
	List(ctx context.Context, owner string) ([]Meta, error)
	Delete(ctx context.Context, id string) error // ErrNotFound
}

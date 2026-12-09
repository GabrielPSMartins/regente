package audit

import "context"

// Store persiste a cadeia. A implementação garante exclusividade entre a
// leitura do último elo e a gravação do novo.
type Store interface {
	// Append chama build com o último elo, dentro de uma transação exclusiva,
	// e persiste o evento devolvido.
	Append(ctx context.Context, build func(head Head) (Event, error)) (Event, error)
	// List devolve até limit eventos com seq > afterSeq, em ordem crescente.
	List(ctx context.Context, afterSeq int64, limit int) ([]Event, error)
	// Scan percorre todos os eventos em ordem crescente; para se fn errar.
	Scan(ctx context.Context, fn func(Event) error) error
}

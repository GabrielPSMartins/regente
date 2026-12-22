package approvals

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/db"
)

// SQLiteRepository implementa Repository.
type SQLiteRepository struct{ db *db.DB }

var _ Repository = (*SQLiteRepository)(nil)

// NewSQLiteRepository cria o adapter.
func NewSQLiteRepository(d *db.DB) *SQLiteRepository { return &SQLiteRepository{db: d} }

// Largura fixa em UTC: a ordem do texto é a ordem do tempo.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

func ts(t time.Time) string { return t.UTC().Format(timeLayout) }

// Insert grava o pedido; o limite é conferido no mesmo comando.
func (r *SQLiteRepository) Insert(ctx context.Context, a Approval) error {
	res, err := r.db.Write.ExecContext(ctx, `INSERT INTO approvals
		(id, owner, agent_id, run_id, tool, input, reason, remember_scope, status, created_at, expires_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?
		WHERE (SELECT COUNT(*) FROM approvals WHERE owner = ? AND status = 'pending' AND expires_at > ?) < ?`,
		a.ID, a.OwnerID, a.AgentID, a.RunID, a.Tool, string(a.Input), a.Reason, a.RememberScope, ts(a.CreatedAt), ts(a.ExpiresAt),
		a.OwnerID, ts(a.CreatedAt), MaxPending) // vencido que não foi encerrado não ocupa vaga
	if err != nil {
		return err
	}
	return affected(res, ErrTooManyPending)
}

// Get lê um pedido completo.
func (r *SQLiteRepository) Get(ctx context.Context, id string) (Approval, error) {
	rows, err := r.db.Read.QueryContext(ctx, `SELECT id, owner, agent_id, run_id, tool, input, reason, remember_scope, status,
		created_at, expires_at, decided_at FROM approvals WHERE id = ?`, id)
	if err != nil {
		return Approval{}, err
	}
	as, err := scan(rows)
	if err != nil {
		return Approval{}, err
	}
	if len(as) == 0 {
		return Approval{}, ErrNotFound
	}
	return as[0], nil
}

// List devolve os mais novos primeiro, sem a entrada.
func (r *SQLiteRepository) List(ctx context.Context, ownerID string, onlyPending bool, limit int) ([]Approval, error) {
	// Duas consultas: um "OR" no WHERE impediria o índice parcial dos pendentes.
	const cols = `SELECT id, owner, agent_id, run_id, tool, '', reason, remember_scope, status, created_at, expires_at, decided_at FROM approvals `
	q, args := cols+`WHERE owner = ? ORDER BY created_at DESC, id LIMIT ?`, []any{ownerID, limit}
	if onlyPending {
		q, args = cols+`INDEXED BY approvals_pending WHERE owner = ? AND status = 'pending' AND expires_at > ? ORDER BY created_at DESC, id LIMIT ?`,
			[]any{ownerID, ts(time.Now()), limit}
	}
	rows, err := r.db.Read.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return scan(rows)
}

// Finish é a única transição: o WHERE garante que acontece uma vez.
func (r *SQLiteRepository) Finish(ctx context.Context, id string, s Status, at time.Time) error {
	byPerson := s == Approved || s == Denied
	res, err := r.db.Write.ExecContext(ctx, `UPDATE approvals SET status = ?, decided_at = ?
		WHERE id = ? AND status = 'pending' AND (NOT ? OR expires_at > ?)`, string(s), ts(at), id, byPerson, ts(at))
	if err != nil {
		return err
	}
	return affected(res, ErrNotPending)
}

// ExpireAll encerra tudo que está pendente.
func (r *SQLiteRepository) ExpireAll(ctx context.Context, at time.Time) (int64, error) {
	res, err := r.db.Write.ExecContext(ctx, `UPDATE approvals SET status = 'expired', decided_at = ? WHERE status = 'pending'`, ts(at))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scan(rows *sql.Rows) ([]Approval, error) {
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		var (
			a                 Approval
			input, cat, exp   string
			scope, decidedStr sql.NullString
		)
		if err := rows.Scan(&a.ID, &a.OwnerID, &a.AgentID, &a.RunID, &a.Tool, &input, &a.Reason, &scope, &a.Status,
			&cat, &exp, &decidedStr); err != nil {
			return nil, err
		}
		if input != "" {
			a.Input = []byte(input)
		}
		if scope.Valid {
			a.RememberScope = &scope.String
		}
		var err1, err2, err3 error
		a.CreatedAt, err1 = time.Parse(timeLayout, cat)
		a.ExpiresAt, err2 = time.Parse(timeLayout, exp)
		if decidedStr.Valid {
			var t time.Time
			t, err3 = time.Parse(timeLayout, decidedStr.String)
			a.DecidedAt = &t
		}
		if err := errors.Join(err1, err2, err3); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func affected(res sql.Result, none error) error {
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return none
	}
	return err
}

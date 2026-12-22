package agents

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/db"
)

// SQLiteRepository implementa Repository sobre a tabela agents.
type SQLiteRepository struct{ db *db.DB }

var _ Repository = (*SQLiteRepository)(nil)

// NewSQLiteRepository cria o adapter.
func NewSQLiteRepository(d *db.DB) *SQLiteRepository { return &SQLiteRepository{db: d} }

const (
	timeLayout = "2006-01-02T15:04:05.000000000Z"
	cols       = `id, owner, name, description, model, effort, instructions, tools, max_turns, max_duration_s, created_at, updated_at`
)

func args(a Agent) []any {
	return []any{
		a.ID, a.Owner, a.Name, a.Description, a.Model, a.Effort, a.Instructions, strings.Join(a.Tools, ","), a.MaxTurns,
		int64(a.MaxDuration / time.Second), a.CreatedAt.UTC().Format(timeLayout), a.UpdatedAt.UTC().Format(timeLayout),
	}
}

func conflict(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return ErrNameConflict
	}
	return err
}

// Insert grava um agente novo.
func (r *SQLiteRepository) Insert(ctx context.Context, a Agent) error {
	_, err := r.db.Write.ExecContext(ctx, `INSERT INTO agents (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, args(a)...)
	return conflict(err)
}

// Update substitui os campos editáveis.
func (r *SQLiteRepository) Update(ctx context.Context, a Agent) error {
	res, err := r.db.Write.ExecContext(ctx, `UPDATE agents SET name = ?, description = ?, model = ?, effort = ?,
		instructions = ?, tools = ?, max_turns = ?, max_duration_s = ?, updated_at = ? WHERE id = ?`,
		a.Name, a.Description, a.Model, a.Effort, a.Instructions, strings.Join(a.Tools, ","), a.MaxTurns, int64(a.MaxDuration/time.Second),
		a.UpdatedAt.UTC().Format(timeLayout), a.ID)
	if err = conflict(err); err != nil {
		return err
	}
	return affectedOne(res)
}

// Get busca pelo id.
func (r *SQLiteRepository) Get(ctx context.Context, id string) (Agent, error) {
	rows, err := r.db.Read.QueryContext(ctx, `SELECT `+cols+` FROM agents WHERE id = ?`, id)
	if err != nil {
		return Agent{}, err
	}
	as, err := scanAll(rows)
	if err != nil {
		return Agent{}, err
	}
	if len(as) == 0 {
		return Agent{}, ErrNotFound
	}
	return as[0], nil
}

// ListByOwner lista os agentes de um dono por nome.
func (r *SQLiteRepository) ListByOwner(ctx context.Context, owner string) ([]Agent, error) {
	rows, err := r.db.Read.QueryContext(ctx, `SELECT `+cols+` FROM agents WHERE owner = ? ORDER BY name`, owner)
	if err != nil {
		return nil, err
	}
	return scanAll(rows)
}

// Delete apaga pelo id.
func (r *SQLiteRepository) Delete(ctx context.Context, id string) error {
	res, err := r.db.Write.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return affectedOne(res)
}

func scanAll(rows *sql.Rows) ([]Agent, error) {
	defer rows.Close()
	out := []Agent{}
	for rows.Next() {
		var (
			a        Agent
			dur      int64
			cat, uat string
			tools    string
		)
		if err := rows.Scan(&a.ID, &a.Owner, &a.Name, &a.Description, &a.Model, &a.Effort, &a.Instructions, &tools,
			&a.MaxTurns, &dur, &cat, &uat); err != nil {
			return nil, err
		}
		a.Tools = strings.FieldsFunc(tools, func(r rune) bool { return r == ',' }) // vazio vira lista vazia
		a.MaxDuration = time.Duration(dur) * time.Second
		var err1, err2 error
		a.CreatedAt, err1 = time.Parse(timeLayout, cat)
		a.UpdatedAt, err2 = time.Parse(timeLayout, uat)
		if err := errors.Join(err1, err2); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func affectedOne(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

package vault

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/db"
)

// SQLiteRepository implementa Repository sobre a tabela secrets.
type SQLiteRepository struct{ db *db.DB }

var _ Repository = (*SQLiteRepository)(nil)

// NewSQLiteRepository cria o adapter.
func NewSQLiteRepository(d *db.DB) *SQLiteRepository { return &SQLiteRepository{db: d} }

const timeLayout = time.RFC3339Nano

// Insert grava um segredo novo.
func (r *SQLiteRepository) Insert(ctx context.Context, rec Record) error {
	_, err := r.db.Write.ExecContext(ctx, `INSERT INTO secrets (id, owner, name, version, nonce, ciphertext, hint, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.Owner, rec.Name, rec.Version, rec.Nonce, rec.Ciphertext, rec.Hint,
		rec.CreatedAt.Format(timeLayout), rec.UpdatedAt.Format(timeLayout))
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return ErrNameConflict
	}
	return err
}

// Update substitui versão, ciphertext e hint.
func (r *SQLiteRepository) Update(ctx context.Context, rec Record) error {
	res, err := r.db.Write.ExecContext(ctx, `UPDATE secrets SET version = ?, nonce = ?, ciphertext = ?, hint = ?, updated_at = ? WHERE id = ?`,
		rec.Version, rec.Nonce, rec.Ciphertext, rec.Hint, rec.UpdatedAt.Format(timeLayout), rec.ID)
	return affectedOne(res, err)
}

// Get busca pelo id.
func (r *SQLiteRepository) Get(ctx context.Context, id string) (Record, error) {
	var (
		rec      Record
		cat, uat string
	)
	err := r.db.Read.QueryRowContext(ctx, `SELECT id, owner, name, version, nonce, ciphertext, hint, created_at, updated_at
		FROM secrets WHERE id = ?`, id).Scan(&rec.ID, &rec.Owner, &rec.Name, &rec.Version, &rec.Nonce, &rec.Ciphertext, &rec.Hint, &cat, &uat)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, err
	}
	rec.CreatedAt, rec.UpdatedAt, err = parseTimes(cat, uat)
	return rec, err
}

// List devolve só metadados (o ciphertext nem sai do banco).
func (r *SQLiteRepository) List(ctx context.Context, owner string) ([]Meta, error) {
	rows, err := r.db.Read.QueryContext(ctx, `SELECT id, owner, name, version, hint, created_at, updated_at
		FROM secrets WHERE owner = ? ORDER BY name`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Meta{}
	for rows.Next() {
		var (
			m        Meta
			cat, uat string
		)
		if err := rows.Scan(&m.ID, &m.Owner, &m.Name, &m.Version, &m.Hint, &cat, &uat); err != nil {
			return nil, err
		}
		if m.CreatedAt, m.UpdatedAt, err = parseTimes(cat, uat); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Delete apaga pelo id.
func (r *SQLiteRepository) Delete(ctx context.Context, id string) error {
	res, err := r.db.Write.ExecContext(ctx, `DELETE FROM secrets WHERE id = ?`, id)
	return affectedOne(res, err)
}

func affectedOne(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func parseTimes(a, b string) (time.Time, time.Time, error) {
	ta, err1 := time.Parse(timeLayout, a)
	tb, err2 := time.Parse(timeLayout, b)
	return ta, tb, errors.Join(err1, err2)
}

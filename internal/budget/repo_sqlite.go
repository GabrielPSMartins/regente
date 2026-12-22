package budget

import (
	"context"
	"database/sql"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/db"
)

// SQLiteRepository implementa UsageRepository.
type SQLiteRepository struct{ db *db.DB }

var _ UsageRepository = (*SQLiteRepository)(nil)

// NewSQLiteRepository cria o adapter.
func NewSQLiteRepository(d *db.DB) *SQLiteRepository { return &SQLiteRepository{db: d} }

// Largura fixa: a ordem do texto é a ordem do tempo.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

func ft(t time.Time) string { return t.UTC().Format(timeLayout) }

// AddUsage grava o consumo de uma execução.
func (r *SQLiteRepository) AddUsage(ctx context.Context, x Record) error {
	_, err := r.db.Write.ExecContext(ctx, `INSERT INTO usage_records (run_id, owner, agent_id, model, status, input_tokens,
		output_tokens, cache_read_tokens, cache_creation_tokens, cost_usd, finished_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		x.RunID, x.Owner, x.AgentID, x.Model, x.Status, x.Usage.InputTokens, x.Usage.OutputTokens,
		x.Usage.CacheReadTokens, x.Usage.CacheCreationTokens, x.CostUSD, ft(x.FinishedAt))
	return err
}

// UsageByAgent soma o consumo por agente, do mais caro ao mais barato.
func (r *SQLiteRepository) UsageByAgent(ctx context.Context, owner string, from, to time.Time) ([]AgentTotals, error) {
	rows, err := r.db.Read.QueryContext(ctx, `SELECT agent_id, COUNT(*),
			SUM(input_tokens + output_tokens + cache_read_tokens + cache_creation_tokens = 0 AND cost_usd = 0),
			SUM(input_tokens), SUM(output_tokens), SUM(cache_read_tokens), SUM(cache_creation_tokens), SUM(cost_usd)
		FROM usage_records WHERE owner = ? AND finished_at >= ? AND finished_at < ?
		GROUP BY agent_id ORDER BY SUM(cost_usd) DESC, agent_id`, owner, ft(from), ft(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentTotals{}
	for rows.Next() {
		var a AgentTotals
		if err := rows.Scan(&a.AgentID, &a.Runs, &a.UnmeteredRuns, &a.InputTokens, &a.OutputTokens,
			&a.CacheReadTokens, &a.CacheCreationTokens, &a.CostUSD); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Spent soma o custo da pessoa e o do agente no período.
func (r *SQLiteRepository) Spent(ctx context.Context, owner, agentID string, from, to time.Time) (total, agent float64, err error) {
	err = r.db.Read.QueryRowContext(ctx, `SELECT COALESCE(SUM(cost_usd), 0.0),
			COALESCE(SUM(CASE WHEN agent_id = ? THEN cost_usd END), 0.0)
		FROM usage_records WHERE owner = ? AND finished_at >= ? AND finished_at < ?`,
		agentID, owner, ft(from), ft(to)).Scan(&total, &agent)
	return total, agent, err
}

// Limits lista os limites da pessoa (o total primeiro).
func (r *SQLiteRepository) Limits(ctx context.Context, owner string) ([]Limit, error) {
	rows, err := r.db.Read.QueryContext(ctx, `SELECT COALESCE(agent_id, ''), monthly_usd, updated_at FROM budgets
		WHERE owner = ? ORDER BY COALESCE(agent_id, '')`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Limit
	for rows.Next() {
		var (
			l  Limit
			at string
		)
		if err := rows.Scan(&l.AgentID, &l.MonthlyUSD, &at); err != nil {
			return nil, err
		}
		if l.UpdatedAt, err = time.Parse(timeLayout, at); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// SetLimit cria ou troca o limite.
func (r *SQLiteRepository) SetLimit(ctx context.Context, owner string, l Limit) error {
	_, err := r.db.Write.ExecContext(ctx, `INSERT INTO budgets (owner, agent_id, monthly_usd, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (owner, COALESCE(agent_id, '')) DO UPDATE SET monthly_usd = excluded.monthly_usd, updated_at = excluded.updated_at`,
		owner, sql.NullString{String: l.AgentID, Valid: l.AgentID != ""}, l.MonthlyUSD, ft(l.UpdatedAt))
	return err
}

// DeleteLimit remove o limite.
func (r *SQLiteRepository) DeleteLimit(ctx context.Context, owner, agentID string) error {
	res, err := r.db.Write.ExecContext(ctx, `DELETE FROM budgets WHERE owner = ? AND COALESCE(agent_id, '') = ?`, owner, agentID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

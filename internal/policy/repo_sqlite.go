package policy

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/db"
)

// SQLiteRepository implementa RuleRepository.
type SQLiteRepository struct{ db *db.DB }

var _ RuleRepository = (*SQLiteRepository)(nil)

// NewSQLiteRepository cria o adapter.
func NewSQLiteRepository(d *db.DB) *SQLiteRepository { return &SQLiteRepository{db: d} }

const timeLayout = "2006-01-02T15:04:05.000000000Z"

// Policy lê o nível e as regras.
func (r *SQLiteRepository) Policy(ctx context.Context, agentID string) (Policy, error) {
	p := Policy{Level: LevelAsk, Rules: []Rule{}}
	err := r.db.Read.QueryRowContext(ctx, `SELECT level FROM agent_policies WHERE agent_id = ?`, agentID).Scan(&p.Level)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Policy{}, err
	}
	rows, err := r.db.Read.QueryContext(ctx, `SELECT id, agent_id, tool, scope, decision, created_at FROM policy_rules
		WHERE agent_id = ? ORDER BY tool, scope`, agentID)
	if err != nil {
		return Policy{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			x  Rule
			at string
		)
		if err := rows.Scan(&x.ID, &x.AgentID, &x.Tool, &x.Scope, &x.Decision, &at); err != nil {
			return Policy{}, err
		}
		if x.CreatedAt, err = time.Parse(timeLayout, at); err != nil {
			return Policy{}, err
		}
		p.Rules = append(p.Rules, x)
	}
	return p, rows.Err()
}

// SetLevel grava o nível.
func (r *SQLiteRepository) SetLevel(ctx context.Context, agentID string, l Level, at time.Time) error {
	_, err := r.db.Write.ExecContext(ctx, `INSERT INTO agent_policies (agent_id, level, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (agent_id) DO UPDATE SET level = excluded.level, updated_at = excluded.updated_at`,
		agentID, string(l), at.UTC().Format(timeLayout))
	return err
}

// AddRule insere a regra; o limite é conferido no mesmo comando.
func (r *SQLiteRepository) AddRule(ctx context.Context, x Rule) error {
	res, err := r.db.Write.ExecContext(ctx, `INSERT INTO policy_rules (id, agent_id, tool, scope, decision, created_at)
		SELECT ?, ?, ?, ?, ?, ? WHERE (SELECT COUNT(*) FROM policy_rules WHERE agent_id = ?) < ?`,
		x.ID, x.AgentID, x.Tool, x.Scope, string(x.Decision), x.CreatedAt.UTC().Format(timeLayout), x.AgentID, MaxRules)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return ErrRuleConflict
		}
		return err
	}
	return affected(res, ErrTooManyRules)
}

// DeleteRule remove a regra do agente.
func (r *SQLiteRepository) DeleteRule(ctx context.Context, agentID, ruleID string) error {
	res, err := r.db.Write.ExecContext(ctx, `DELETE FROM policy_rules WHERE agent_id = ? AND id = ?`, agentID, ruleID)
	if err != nil {
		return err
	}
	return affected(res, ErrRuleNotFound)
}

func affected(res sql.Result, none error) error {
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return none
	}
	return err
}

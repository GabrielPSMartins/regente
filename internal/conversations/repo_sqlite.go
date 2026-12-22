package conversations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/db"
)

// SQLiteRepository implementa Repository.
type SQLiteRepository struct{ db *db.DB }

var _ Repository = (*SQLiteRepository)(nil)

// NewSQLiteRepository cria o adapter.
func NewSQLiteRepository(d *db.DB) *SQLiteRepository { return &SQLiteRepository{db: d} }

const timeLayout = "2006-01-02T15:04:05.000000000Z"

func ft(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(timeLayout)
}

func pt(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(timeLayout, s)
}

// CreateConversation grava uma conversa nova.
func (r *SQLiteRepository) CreateConversation(ctx context.Context, c Conversation) error {
	_, err := r.db.Write.ExecContext(ctx, `INSERT INTO conversations (id, owner, agent_id, title, session_id, session_executor, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, c.ID, c.Owner, c.AgentID, c.Title, c.SessionID, c.SessionExecutor, ft(c.CreatedAt), ft(c.UpdatedAt))
	return err
}

const convCols = `id, owner, agent_id, title, session_id, session_executor, created_at, updated_at`

func scanConv(sc interface{ Scan(...any) error }) (Conversation, error) {
	var (
		c        Conversation
		cat, uat string
	)
	if err := sc.Scan(&c.ID, &c.Owner, &c.AgentID, &c.Title, &c.SessionID, &c.SessionExecutor, &cat, &uat); err != nil {
		return Conversation{}, err
	}
	var err1, err2 error
	c.CreatedAt, err1 = pt(cat)
	c.UpdatedAt, err2 = pt(uat)
	return c, errors.Join(err1, err2)
}

// Conversation busca pelo id.
func (r *SQLiteRepository) Conversation(ctx context.Context, id string) (Conversation, error) {
	c, err := scanConv(r.db.Read.QueryRowContext(ctx, `SELECT `+convCols+` FROM conversations WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, ErrNotFound
	}
	return c, err
}

// ListConversations lista as conversas do dono, mais recentes primeiro.
func (r *SQLiteRepository) ListConversations(ctx context.Context, owner string, limit int) ([]Conversation, error) {
	rows, err := r.db.Read.QueryContext(ctx, `SELECT `+convCols+` FROM conversations WHERE owner = ?
		ORDER BY updated_at DESC LIMIT ?`, owner, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Conversation{}
	for rows.Next() {
		c, err := scanConv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpdateConversation troca título, sessão e updated_at.
func (r *SQLiteRepository) UpdateConversation(ctx context.Context, c Conversation) error {
	res, err := r.db.Write.ExecContext(ctx, `UPDATE conversations SET title = ?, session_id = ?, session_executor = ?, updated_at = ?
		WHERE id = ?`, c.Title, c.SessionID, c.SessionExecutor, ft(c.UpdatedAt), c.ID)
	return affectedOne(res, err)
}

// DeleteConversation apaga a conversa (mensagens e execuções em cascata).
func (r *SQLiteRepository) DeleteConversation(ctx context.Context, id string) error {
	res, err := r.db.Write.ExecContext(ctx, `DELETE FROM conversations WHERE id = ?`, id)
	return affectedOne(res, err)
}

// AppendMessage calcula o próximo seq e insere na mesma transação (o pool de
// escrita tem uma conexão e transações IMMEDIATE, então não há corrida).
func (r *SQLiteRepository) AppendMessage(ctx context.Context, m Message) (msg Message, err error) {
	tx, err := r.db.Write.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM messages WHERE conversation_id = ?`,
		m.ConversationID).Scan(&m.Seq); err != nil {
		return Message{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO messages (id, conversation_id, seq, role, content, run_id, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, m.ID, m.ConversationID, m.Seq, string(m.Role), m.Content, m.RunID, string(m.Status),
		ft(m.CreatedAt)); err != nil {
		return Message{}, fmt.Errorf("inserir mensagem: %w", err)
	}
	return m, tx.Commit()
}

// Messages devolve mensagens com seq > afterSeq, em ordem.
func (r *SQLiteRepository) Messages(ctx context.Context, conversationID string, afterSeq, limit int) ([]Message, error) {
	rows, err := r.db.Read.QueryContext(ctx, `SELECT id, conversation_id, seq, role, content, run_id, status, created_at
		FROM messages WHERE conversation_id = ? AND seq > ? ORDER BY seq LIMIT ?`, conversationID, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var (
			m            Message
			role, st, at string
		)
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.Seq, &role, &m.Content, &m.RunID, &st, &at); err != nil {
			return nil, err
		}
		m.Role, m.Status = Role(role), MessageStatus(st)
		if m.CreatedAt, err = pt(at); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CreateRun grava o início de uma execução.
func (r *SQLiteRepository) CreateRun(ctx context.Context, x RunRecord) error {
	_, err := r.db.Write.ExecContext(ctx, `INSERT INTO runs (id, conversation_id, agent_id, owner, status, started_at)
		VALUES (?, ?, ?, ?, ?, ?)`, x.ID, x.ConversationID, x.AgentID, x.Owner, x.Status, ft(x.StartedAt))
	return err
}

// FinishRun grava o resumo do fim.
func (r *SQLiteRepository) FinishRun(ctx context.Context, x RunRecord) error {
	res, err := r.db.Write.ExecContext(ctx, `UPDATE runs SET status = ?, error = ?, session_id = ?, model = ?, cli_version = ?,
		input_tokens = ?, output_tokens = ?, cache_read_tokens = ?, cache_creation_tokens = ?, cost_usd = ?,
		num_turns = ?, duration_ms = ?, finished_at = ? WHERE id = ?`,
		x.Status, x.Error, x.SessionID, x.Model, x.CLIVersion, x.Usage.InputTokens, x.Usage.OutputTokens,
		x.Usage.CacheReadTokens, x.Usage.CacheCreationTokens, x.CostUSD, x.NumTurns, x.DurationMS, ft(x.FinishedAt), x.ID)
	return affectedOne(res, err)
}

// InterruptRunning fecha execuções órfãs de uma queda anterior.
func (r *SQLiteRepository) InterruptRunning(ctx context.Context, at time.Time) (int64, error) {
	res, err := r.db.Write.ExecContext(ctx, `UPDATE runs SET status = 'interrupted', finished_at = ? WHERE status = 'running'`, ft(at))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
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

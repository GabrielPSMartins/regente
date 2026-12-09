package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/db"
)

// SQLiteStore implementa Store sobre a tabela audit_events.
type SQLiteStore struct{ db *db.DB }

var _ Store = (*SQLiteStore)(nil)

// NewSQLiteStore cria o adapter.
func NewSQLiteStore(d *db.DB) *SQLiteStore { return &SQLiteStore{db: d} }

const selectCols = `seq, ts, actor, action, target, outcome, request_id, details, chain_version, prev_hash, hash`

// Append usa o pool de escrita (uma conexão, transações IMMEDIATE): ninguém
// grava entre a leitura do último elo e o INSERT.
func (s *SQLiteStore) Append(ctx context.Context, build func(Head) (Event, error)) (ev Event, err error) {
	tx, err := s.db.Write.BeginTx(ctx, nil)
	if err != nil {
		return Event{}, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()

	head := Head{Hash: GenesisHash()}
	err = tx.QueryRowContext(ctx, `SELECT seq, hash FROM audit_events ORDER BY seq DESC LIMIT 1`).Scan(&head.Seq, &head.Hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Event{}, fmt.Errorf("ler último elo: %w", err)
	}

	if ev, err = build(head); err != nil {
		return Event{}, err
	}
	details, err := json.Marshal(ev.Details)
	if err != nil {
		return Event{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_events (`+selectCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.Seq, ev.Time.UTC().Format(TimeLayout), ev.Actor, ev.Action, ev.Target, string(ev.Outcome),
		ev.RequestID, string(details), ev.Version, ev.PrevHash, ev.Hash)
	if err != nil {
		return Event{}, fmt.Errorf("inserir evento: %w", err)
	}
	return ev, tx.Commit()
}

// List usa o pool de leitura.
func (s *SQLiteStore) List(ctx context.Context, afterSeq int64, limit int) ([]Event, error) {
	rows, err := s.db.Read.QueryContext(ctx, `SELECT `+selectCols+` FROM audit_events WHERE seq > ? ORDER BY seq LIMIT ?`, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// Scan lê tudo numa única consulta (um snapshot consistente no WAL).
func (s *SQLiteStore) Scan(ctx context.Context, fn func(Event) error) error {
	rows, err := s.db.Read.QueryContext(ctx, `SELECT `+selectCols+` FROM audit_events ORDER BY seq`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return err
		}
		if err := fn(ev); err != nil {
			return err
		}
	}
	return rows.Err()
}

func scanEvent(rows *sql.Rows) (Event, error) {
	var (
		ev      Event
		ts      string
		outcome string
		details string
	)
	if err := rows.Scan(&ev.Seq, &ts, &ev.Actor, &ev.Action, &ev.Target, &outcome, &ev.RequestID,
		&details, &ev.Version, &ev.PrevHash, &ev.Hash); err != nil {
		return Event{}, err
	}
	t, err := time.Parse(TimeLayout, ts)
	if err != nil {
		return Event{}, fmt.Errorf("evento %d: timestamp inválido: %w", ev.Seq, err)
	}
	ev.Time = t
	ev.Outcome = auditlog.Outcome(outcome)
	if err := json.Unmarshal([]byte(details), &ev.Details); err != nil {
		return Event{}, fmt.Errorf("evento %d: details inválido: %w", ev.Seq, err)
	}
	return ev, nil
}

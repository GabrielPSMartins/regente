package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/db"
)

// timeLayout tem largura fixa, então comparar strings no SQL equivale a
// comparar instantes.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

func fmtTime(t time.Time) string { return t.UTC().Format(timeLayout) }

// SQLiteRepository implementa UserRepository e SessionStore.
type SQLiteRepository struct{ db *db.DB }

var (
	_ UserRepository = (*SQLiteRepository)(nil)
	_ SessionStore   = (*SQLiteRepository)(nil)
)

// NewSQLiteRepository cria o adapter.
func NewSQLiteRepository(d *db.DB) *SQLiteRepository { return &SQLiteRepository{db: d} }

const userCols = `id, username, password_hash, role, totp_nonce, totp_secret, totp_last_step, disabled, created_at, updated_at`

// CreateUser insere um usuário.
func (r *SQLiteRepository) CreateUser(ctx context.Context, u User) error {
	_, err := r.db.Write.ExecContext(ctx, `INSERT INTO users (`+userCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Username, u.PasswordHash, string(u.Role), u.TOTPNonce, u.TOTPSecret, u.TOTPLastStep, u.Disabled,
		fmtTime(u.CreatedAt), fmtTime(u.UpdatedAt))
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return ErrUserExists
	}
	return err
}

// UserByUsername busca sem diferenciar maiúsculas.
func (r *SQLiteRepository) UserByUsername(ctx context.Context, username string) (User, error) {
	return r.user(ctx, `username = ?`, username)
}

// UserByID busca pelo id.
func (r *SQLiteRepository) UserByID(ctx context.Context, id string) (User, error) {
	return r.user(ctx, `id = ?`, id)
}

func (r *SQLiteRepository) user(ctx context.Context, where string, arg any) (User, error) {
	var (
		u        User
		role     string
		cat, uat string
	)
	err := r.db.Read.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE `+where, arg).Scan(
		&u.ID, &u.Username, &u.PasswordHash, &role, &u.TOTPNonce, &u.TOTPSecret, &u.TOTPLastStep, &u.Disabled, &cat, &uat)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	u.Role = Role(role)
	u.CreatedAt, u.UpdatedAt, err = parseTimes(cat, uat)
	return u, err
}

// UpdatePasswordHash troca o hash (rehash com parâmetros novos).
func (r *SQLiteRepository) UpdatePasswordHash(ctx context.Context, id, hash string) error {
	res, err := r.db.Write.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		hash, fmtTime(time.Now()), id)
	return affectedOne(res, err)
}

// AdvanceTOTPStep é atômico: o WHERE garante que dois logins com o mesmo
// código não passam os dois.
func (r *SQLiteRepository) AdvanceTOTPStep(ctx context.Context, id string, step int64) (bool, error) {
	res, err := r.db.Write.ExecContext(ctx, `UPDATE users SET totp_last_step = ? WHERE id = ? AND totp_last_step < ?`, step, id, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// CreateSession grava a sessão.
func (r *SQLiteRepository) CreateSession(ctx context.Context, s Session) error {
	_, err := r.db.Write.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, csrf_token, created_at, last_seen, expires_at, ip, user_agent)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		s.TokenHash, s.UserID, s.CSRFToken, fmtTime(s.CreatedAt), fmtTime(s.LastSeen), fmtTime(s.ExpiresAt), s.IP, s.UserAgent)
	return err
}

// SessionByHash busca pelo hash do token.
func (r *SQLiteRepository) SessionByHash(ctx context.Context, h []byte) (Session, error) {
	var (
		s           Session
		cat, ls, ex string
	)
	err := r.db.Read.QueryRowContext(ctx, `SELECT token_hash, user_id, csrf_token, created_at, last_seen, expires_at, ip, user_agent
		FROM sessions WHERE token_hash = ?`, h).Scan(&s.TokenHash, &s.UserID, &s.CSRFToken, &cat, &ls, &ex, &s.IP, &s.UserAgent)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}
	var err1, err2, err3 error
	s.CreatedAt, err1 = time.Parse(timeLayout, cat)
	s.LastSeen, err2 = time.Parse(timeLayout, ls)
	s.ExpiresAt, err3 = time.Parse(timeLayout, ex)
	return s, errors.Join(err1, err2, err3)
}

// TouchSession atualiza last_seen (expiração deslizante).
func (r *SQLiteRepository) TouchSession(ctx context.Context, h []byte, at time.Time) error {
	_, err := r.db.Write.ExecContext(ctx, `UPDATE sessions SET last_seen = ? WHERE token_hash = ?`, fmtTime(at), h)
	return err
}

// DeleteSession revoga uma sessão.
func (r *SQLiteRepository) DeleteSession(ctx context.Context, h []byte) error {
	res, err := r.db.Write.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, h)
	return affectedOne(res, err)
}

// DeleteExpiredSessions remove sessões vencidas pelas duas regras.
func (r *SQLiteRepository) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	res, err := r.db.Write.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ? OR last_seen <= ?`,
		fmtTime(now), fmtTime(now.Add(-SessionIdle)))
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

func parseTimes(a, b string) (time.Time, time.Time, error) {
	ta, err1 := time.Parse(timeLayout, a)
	tb, err2 := time.Parse(timeLayout, b)
	return ta, tb, errors.Join(err1, err2)
}

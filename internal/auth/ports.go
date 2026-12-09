package auth

import (
	"context"
	"time"
)

// UserRepository persiste usuários.
type UserRepository interface {
	CreateUser(ctx context.Context, u User) error // ErrUserExists
	UserByUsername(ctx context.Context, username string) (User, error)
	UserByID(ctx context.Context, id string) (User, error)
	UpdatePasswordHash(ctx context.Context, id, hash string) error
	// AdvanceTOTPStep grava step só se for maior que o atual. Devolve false
	// se outro login já usou esse passo (anti-replay atômico).
	AdvanceTOTPStep(ctx context.Context, id string, step int64) (bool, error)
}

// SessionStore persiste sessões (só o hash do token).
type SessionStore interface {
	CreateSession(ctx context.Context, s Session) error
	SessionByHash(ctx context.Context, tokenHash []byte) (Session, error) // ErrNotFound
	TouchSession(ctx context.Context, tokenHash []byte, at time.Time) error
	DeleteSession(ctx context.Context, tokenHash []byte) error
	DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error)
}

// Cipher cifra o segredo do TOTP (implementado por vault.Sealer com a
// subchave keys.PurposeTOTPAES).
type Cipher interface {
	Seal(plaintext, aad []byte) (nonce, ciphertext []byte)
	Open(nonce, ciphertext, aad []byte) ([]byte, error)
}

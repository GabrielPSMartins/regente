package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"time"
)

// Role é o papel do usuário.
type Role string

// Papéis.
const (
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

// Valid informa se o papel existe.
func (r Role) Valid() bool { return r == RoleAdmin || r == RoleMember }

// Política de sessão (ADR-011).
const (
	SessionIdle     = 12 * time.Hour     // expira após esse tempo sem uso
	SessionMaxAge   = 7 * 24 * time.Hour // expira de qualquer forma após esse tempo
	touchEvery      = time.Minute        // grava last_seen no máximo uma vez por minuto
	CookieName      = "__Host-regente_session"
	CSRFHeader      = "X-CSRF-Token"
	totpIssuer      = "Regente"
	maxUserAgentLen = 200
)

// Erros de domínio. ErrInvalidCredentials é a única resposta de falha de
// login: não revela se o erro foi no usuário, na senha ou no TOTP.
var (
	ErrInvalidCredentials = errors.New("credenciais inválidas")
	ErrRateLimited        = errors.New("muitas tentativas; aguarde")
	ErrUnauthenticated    = errors.New("não autenticado")
	ErrInvalidUsername    = errors.New("usuário inválido: use 3 a 32 caracteres entre a-z, 0-9, ponto, hífen e _")
	ErrInvalidRole        = errors.New("papel inválido: use admin ou member")
	ErrUserExists         = errors.New("usuário já existe")
	ErrNotFound           = errors.New("não encontrado")
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)

func validateUsername(u string) error {
	if !usernamePattern.MatchString(u) {
		return ErrInvalidUsername
	}
	return nil
}

// User é um usuário com credenciais (nunca sai pela API; veja Identity).
type User struct {
	ID           string
	Username     string
	Role         Role
	PasswordHash string
	TOTPNonce    []byte
	TOTPSecret   []byte // cifrado
	TOTPLastStep int64
	Disabled     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Identity é o que os outros módulos sabem do usuário autenticado.
type Identity struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     Role   `json:"role"`
}

// Identity devolve a parte pública do usuário.
func (u User) Identity() Identity { return Identity{ID: u.ID, Username: u.Username, Role: u.Role} }

// Session é uma sessão ativa. O token em claro só existe no cookie.
type Session struct {
	TokenHash []byte
	UserID    string
	CSRFToken string
	CreatedAt time.Time
	LastSeen  time.Time
	ExpiresAt time.Time
	IP        string
	UserAgent string
}

// expired aplica as duas regras de expiração.
func (s Session) expired(now time.Time) bool {
	return !now.Before(s.ExpiresAt) || now.Sub(s.LastSeen) >= SessionIdle
}

// randomToken devolve n bytes aleatórios em base64url (sem padding).
func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read nunca falha (Go 1.24+)
	return base64.RawURLEncoding.EncodeToString(b)
}

func newUserID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// hashToken é o que fica no banco no lugar do token da sessão.
func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// totpAAD amarra o segredo cifrado ao usuário.
func totpAAD(userID string) []byte { return []byte("regente-totp|v1|" + userID) }

func truncateUA(ua string) string {
	if len(ua) <= maxUserAgentLen {
		return ua
	}
	return ua[:maxUserAgentLen]
}

package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/secret"
)

// maxConcurrentHashes limita quantos argon2id (64 MiB cada) rodam ao mesmo
// tempo: sem isso, uma rajada de logins esgota a memória.
const maxConcurrentHashes = 2

// RateLimitError informa quanto esperar antes de tentar de novo.
type RateLimitError struct{ Wait time.Duration }

func (e *RateLimitError) Error() string { return ErrRateLimited.Error() }

// Is faz errors.Is(err, ErrRateLimited) funcionar.
func (e *RateLimitError) Is(target error) bool { return target == ErrRateLimited }

// Service implementa os casos de uso de autenticação.
type Service struct {
	users    UserRepository
	sessions SessionStore
	cipher   Cipher
	audit    auditlog.Logger
	log      *slog.Logger
	limiter  *limiter
	argon    argonParams
	dummy    string        // hash usado quando o usuário não existe (tempo constante)
	hashSem  chan struct{} // semáforo do argon2id
	now      func() time.Time
}

// NewService cria o serviço. Calcula um hash de referência na criação, o que
// custa alguns décimos de segundo.
func NewService(users UserRepository, sessions SessionStore, cipher Cipher, audit auditlog.Logger, log *slog.Logger) *Service {
	return newService(users, sessions, cipher, audit, log, defaultArgon(), time.Now)
}

func newService(users UserRepository, sessions SessionStore, cipher Cipher, audit auditlog.Logger, log *slog.Logger,
	argon argonParams, now func() time.Time,
) *Service {
	return &Service{
		users: users, sessions: sessions, cipher: cipher, audit: audit, log: log,
		limiter: newLimiter(now), argon: argon, dummy: hashPassword(randomToken(16), argon),
		hashSem: make(chan struct{}, maxConcurrentHashes), now: now,
	}
}

// Enrollment é um segredo TOTP gerado e ainda não confirmado.
type Enrollment struct {
	Username string
	Secret   []byte
	URI      string // otpauth://..., contém o segredo: mostre só a quem cadastra
}

// NewEnrollment gera o segredo TOTP de um usuário novo.
func (s *Service) NewEnrollment(username string) (Enrollment, error) {
	if err := validateUsername(username); err != nil {
		return Enrollment{}, err
	}
	sec := newTOTPSecret()
	return Enrollment{Username: username, Secret: sec, URI: totpURI(totpIssuer, username, sec)}, nil
}

// CreateUser cria o usuário depois de confirmar que o app autenticador
// gera códigos válidos (code). Só é chamado pelo CLI de administração.
func (s *Service) CreateUser(ctx context.Context, enr Enrollment, password secret.Secret, role Role, code string) (Identity, error) {
	id, err := s.createUser(ctx, enr, password, role, code)
	out := auditlog.Success
	if err != nil {
		out = auditlog.Failure
	}
	aerr := s.audit.Record(ctx, auditlog.Entry{Actor: "system:cli", Action: "auth.user.create", Target: "user:" + id.ID,
		Outcome: out, Details: map[string]string{"username": enr.Username, "role": string(role)}})
	return id, errors.Join(err, aerr)
}

func (s *Service) createUser(ctx context.Context, enr Enrollment, password secret.Secret, role Role, code string) (Identity, error) {
	if err := validateUsername(enr.Username); err != nil {
		return Identity{}, err
	}
	if !role.Valid() {
		return Identity{}, ErrInvalidRole
	}
	if err := checkPasswordPolicy(password.Reveal()); err != nil {
		return Identity{}, err
	}
	step, ok := verifyTOTP(enr.Secret, code, s.now(), 0)
	if !ok {
		return Identity{}, errors.New("código TOTP não confere: verifique o relógio e o app autenticador")
	}
	now := s.now().UTC()
	u := User{ID: newUserID(), Username: enr.Username, Role: role, TOTPLastStep: step, CreatedAt: now, UpdatedAt: now}
	u.PasswordHash = s.hash(password.Reveal())
	u.TOTPNonce, u.TOTPSecret = s.cipher.Seal(enr.Secret, totpAAD(u.ID))
	if err := s.users.CreateUser(ctx, u); err != nil {
		return Identity{}, err
	}
	return u.Identity(), nil
}

// LoginRequest são os dados de uma tentativa de login.
type LoginRequest struct {
	Username  string
	Password  secret.Secret
	TOTP      string
	IP        string
	UserAgent string
}

// LoginResult é uma sessão nova. Token vai só para o cookie.
type LoginResult struct {
	Identity  Identity
	Token     secret.Secret
	CSRFToken string
	ExpiresAt time.Time
}

// Login confere senha e TOTP e abre uma sessão. Qualquer falha devolve
// ErrInvalidCredentials (ou *RateLimitError) e é auditada com o motivo real.
func (s *Service) Login(ctx context.Context, req LoginRequest) (LoginResult, error) {
	username := strings.ToLower(strings.TrimSpace(req.Username))
	keys := []string{"ip:" + req.IP, "user:" + username}
	details := map[string]string{"username": username, "ip": req.IP}

	if ok, wait := s.limiter.allow(keys...); !ok {
		details["reason"] = "rate_limited"
		return LoginResult{}, errors.Join(&RateLimitError{Wait: wait},
			s.recordLogin(ctx, "", auditlog.Denied, details))
	}

	u, reason, err := s.checkCredentials(ctx, username, req)
	if err != nil {
		return LoginResult{}, err // erro de infraestrutura, não de credencial
	}
	if reason != "" {
		s.limiter.fail(keys...)
		details["reason"] = reason
		return LoginResult{}, errors.Join(ErrInvalidCredentials, s.recordLogin(ctx, u.ID, auditlog.Failure, details))
	}
	s.limiter.success(keys...)

	res, err := s.openSession(ctx, u, req)
	if err != nil {
		return LoginResult{}, err
	}
	return res, s.recordLogin(ctx, u.ID, auditlog.Success, details)
}

// checkCredentials devolve um motivo de falha (só para a auditoria) ou "".
func (s *Service) checkCredentials(ctx context.Context, username string, req LoginRequest) (User, string, error) {
	u, err := s.users.UserByUsername(ctx, username)
	switch {
	case errors.Is(err, ErrNotFound):
		s.verify(req.Password.Reveal(), s.dummy) // mesmo custo de um usuário real
		return User{}, "unknown_user", nil
	case err != nil:
		return User{}, "", err
	}
	ok, rehash := s.verify(req.Password.Reveal(), u.PasswordHash)
	if !ok {
		return u, "bad_password", nil
	}
	if u.Disabled {
		return u, "disabled", nil
	}
	sec, err := s.cipher.Open(u.TOTPNonce, u.TOTPSecret, totpAAD(u.ID))
	if err != nil {
		return u, "", fmt.Errorf("decifrar TOTP de %s: %w", u.ID, err)
	}
	step, ok := verifyTOTP(sec, req.TOTP, s.now(), u.TOTPLastStep)
	clear(sec)
	if !ok {
		return u, "bad_totp", nil
	}
	advanced, err := s.users.AdvanceTOTPStep(ctx, u.ID, step)
	if err != nil {
		return u, "", err
	}
	if !advanced {
		return u, "totp_replay", nil
	}
	if rehash {
		if err := s.users.UpdatePasswordHash(ctx, u.ID, s.hash(req.Password.Reveal())); err != nil {
			s.log.WarnContext(ctx, "rehash de senha falhou", "user", u.ID, "err", err)
		}
	}
	return u, "", nil
}

func (s *Service) openSession(ctx context.Context, u User, req LoginRequest) (LoginResult, error) {
	now := s.now().UTC()
	token := randomToken(32)
	sess := Session{
		TokenHash: hashToken(token), UserID: u.ID, CSRFToken: randomToken(32),
		CreatedAt: now, LastSeen: now, ExpiresAt: now.Add(SessionMaxAge),
		IP: req.IP, UserAgent: truncateUA(req.UserAgent),
	}
	if err := s.sessions.CreateSession(ctx, sess); err != nil {
		return LoginResult{}, err
	}
	return LoginResult{Identity: u.Identity(), Token: secret.New(token), CSRFToken: sess.CSRFToken, ExpiresAt: sess.ExpiresAt}, nil
}

func (s *Service) recordLogin(ctx context.Context, userID string, out auditlog.Outcome, details map[string]string) error {
	actor := "anonymous"
	if userID != "" {
		actor = "user:" + userID
	}
	return s.audit.Record(ctx, auditlog.Entry{Actor: actor, Action: "auth.login", Outcome: out, Details: details})
}

// LookupUser devolve a identidade de um usuário ativo pelo username (usado
// na inicialização para resolver REGENTE_RUNNER_USER).
func (s *Service) LookupUser(ctx context.Context, username string) (Identity, error) {
	u, err := s.users.UserByUsername(ctx, strings.ToLower(strings.TrimSpace(username)))
	if err != nil {
		return Identity{}, err
	}
	if u.Disabled {
		return Identity{}, ErrNotFound
	}
	return u.Identity(), nil
}

// Authenticate valida o token do cookie e devolve a identidade e a sessão.
func (s *Service) Authenticate(ctx context.Context, token string) (Identity, Session, error) {
	if token == "" {
		return Identity{}, Session{}, ErrUnauthenticated
	}
	h := hashToken(token)
	sess, err := s.sessions.SessionByHash(ctx, h)
	if errors.Is(err, ErrNotFound) {
		return Identity{}, Session{}, ErrUnauthenticated
	}
	if err != nil {
		return Identity{}, Session{}, err
	}
	now := s.now().UTC()
	if sess.expired(now) {
		if err := s.sessions.DeleteSession(ctx, h); err != nil {
			s.log.WarnContext(ctx, "apagar sessão expirada", "err", err)
		}
		return Identity{}, Session{}, ErrUnauthenticated
	}
	u, err := s.users.UserByID(ctx, sess.UserID)
	if errors.Is(err, ErrNotFound) || (err == nil && u.Disabled) {
		return Identity{}, Session{}, ErrUnauthenticated
	}
	if err != nil {
		return Identity{}, Session{}, err
	}
	if now.Sub(sess.LastSeen) >= touchEvery {
		if err := s.sessions.TouchSession(ctx, h, now); err != nil {
			return Identity{}, Session{}, err
		}
		sess.LastSeen = now
	}
	return u.Identity(), sess, nil
}

// SessionValid informa se a sessão do token ainda vale, sem renová-la:
// conexões longas (WebSocket) conferem de tempos em tempos e não podem, só
// por estarem abertas, adiar a expiração por inatividade.
func (s *Service) SessionValid(ctx context.Context, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	sess, err := s.sessions.SessionByHash(ctx, hashToken(token))
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if sess.expired(s.now().UTC()) {
		return false, nil
	}
	u, err := s.users.UserByID(ctx, sess.UserID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil && !u.Disabled, err
}

// Logout revoga a sessão do token.
func (s *Service) Logout(ctx context.Context, id Identity, token string) error {
	err := s.sessions.DeleteSession(ctx, hashToken(token))
	if errors.Is(err, ErrNotFound) {
		err = nil
	}
	out := auditlog.Success
	if err != nil {
		out = auditlog.Failure
	}
	return errors.Join(err, s.audit.Record(ctx, auditlog.Entry{Actor: "user:" + id.ID, Action: "auth.logout", Outcome: out}))
}

// RunJanitor apaga sessões expiradas a cada interval, até ctx terminar.
func (s *Service) RunJanitor(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := s.sessions.DeleteExpiredSessions(ctx, s.now().UTC()); err != nil {
				s.log.ErrorContext(ctx, "limpar sessões", "err", err)
			} else if n > 0 {
				s.log.InfoContext(ctx, "sessões expiradas removidas", "count", n)
			}
		}
	}
}

func (s *Service) hash(pw string) string {
	s.hashSem <- struct{}{}
	defer func() { <-s.hashSem }()
	return hashPassword(pw, s.argon)
}

func (s *Service) verify(pw, encoded string) (ok, rehash bool) {
	s.hashSem <- struct{}{}
	defer func() { <-s.hashSem }()
	ok, rehash, err := verifyPassword(pw, encoded, s.argon)
	if err != nil {
		s.log.Error("hash de senha inválido no banco", "err", err)
		return false, false
	}
	return ok, rehash
}

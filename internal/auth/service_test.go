package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/db"
	"github.com/GabrielPSMartins/regente/internal/platform/secret"
	"github.com/GabrielPSMartins/regente/migrations"
)

const pw = "senha comprida e boa" //nolint:gosec // G101: senha fictícia de teste

var lightArgon = argonParams{Memory: 8 * 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

type gcm struct{ aead cipher.AEAD }

func newGCM(t *testing.T) gcm {
	b, _ := aes.NewCipher(make([]byte, 32))
	a, err := cipher.NewGCM(b)
	if err != nil {
		t.Fatal(err)
	}
	return gcm{a}
}

func (g gcm) Seal(pt, aad []byte) ([]byte, []byte) {
	n := make([]byte, 12)
	_, _ = rand.Read(n)
	return n, g.aead.Seal(nil, n, pt, aad)
}

func (g gcm) Open(n, ct, aad []byte) ([]byte, error) { return g.aead.Open(nil, n, ct, aad) }

type recorder struct {
	mu sync.Mutex
	es []auditlog.Entry
}

func (r *recorder) Record(_ context.Context, e auditlog.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.es = append(r.es, e)
	return nil
}

func (r *recorder) last() auditlog.Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.es[len(r.es)-1]
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type fixture struct {
	svc   *Service
	repo  *SQLiteRepository
	audit *recorder
	clk   *clock
	enr   Enrollment
	user  Identity
}

func setup(t *testing.T) *fixture {
	t.Helper()
	d, err := db.Open(context.Background(), db.Options{Path: filepath.Join(t.TempDir(), "r.db"), Migrations: migrations.FS})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	f := &fixture{repo: NewSQLiteRepository(d), audit: &recorder{}, clk: &clock{t: time.Unix(1_800_000_000, 0)}}
	f.svc = newService(f.repo, f.repo, newGCM(t), f.audit, slog.New(slog.DiscardHandler), lightArgon, f.clk.now)
	f.enr, _ = f.svc.NewEnrollment("gabriel")
	f.user, err = f.svc.CreateUser(context.Background(), f.enr, secret.New(pw), RoleAdmin, f.code())
	if err != nil {
		t.Fatal(err)
	}
	f.clk.add(30 * time.Second) // o código do cadastro já foi consumido
	return f
}

func (f *fixture) code() string { return hotp(f.enr.Secret, totpStep(f.clk.now()), totpDigits) }

// wrongCode devolve um código bem formado que não vale agora: o segredo é
// sorteado, e um valor fixo acertaria de vez em quando.
func wrongCode(secret []byte, now time.Time) string {
	for i := 0; ; i++ {
		c := fmt.Sprintf("%06d", i)
		if _, ok := verifyTOTP(secret, c, now, 0); !ok {
			return c
		}
	}
}

func (f *fixture) login(user, pass, code string) (LoginResult, error) {
	return f.svc.Login(context.Background(), LoginRequest{Username: user, Password: secret.New(pass), TOTP: code, IP: "10.0.0.1"})
}

func TestCreateUser(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if e := f.audit.last(); e.Action != "auth.user.create" || e.Outcome != auditlog.Success {
		t.Fatalf("auditoria do cadastro: %+v", e)
	}
	u, _ := f.repo.UserByUsername(ctx, "GABRIEL")
	if bytesContains(u.TOTPSecret, f.enr.Secret) || !strings.HasPrefix(u.PasswordHash, "$argon2id$") {
		t.Fatal("segredo TOTP ou senha em claro no banco")
	}
	enr, _ := f.svc.NewEnrollment("gabriel")
	if _, err := f.svc.CreateUser(ctx, enr, secret.New(pw), RoleMember, hotp(enr.Secret, totpStep(f.clk.now()), 6)); !errors.Is(err, ErrUserExists) {
		t.Fatalf("duplicado: %v", err)
	}
	enr, _ = f.svc.NewEnrollment("amigo")
	for _, tc := range []struct {
		pw, code string
		role     Role
	}{
		{"curta", hotp(enr.Secret, totpStep(f.clk.now()), 6), RoleMember},
		{pw, wrongCode(enr.Secret, f.clk.now()), RoleMember},
		{pw, hotp(enr.Secret, totpStep(f.clk.now()), 6), "root"},
	} {
		if _, err := f.svc.CreateUser(ctx, enr, secret.New(tc.pw), tc.role, tc.code); err == nil {
			t.Errorf("cadastro inválido aceito: %+v", tc)
		}
	}
	if _, err := f.svc.NewEnrollment("A B"); !errors.Is(err, ErrInvalidUsername) {
		t.Fatal("username inválido aceito")
	}
}

func bytesContains(a, b []byte) bool { return strings.Contains(string(a), string(b)) }

func TestLoginSuccessAndSession(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	res, err := f.login("Gabriel", pw, f.code())
	if err != nil {
		t.Fatal(err)
	}
	if e := f.audit.last(); e.Action != "auth.login" || e.Outcome != auditlog.Success || e.Actor != "user:"+f.user.ID {
		t.Fatalf("auditoria do login: %+v", e)
	}
	if _, err := f.repo.SessionByHash(ctx, []byte(res.Token.Reveal())); !errors.Is(err, ErrNotFound) {
		t.Fatal("token em claro encontrado no banco")
	}
	id, _, err := f.svc.Authenticate(ctx, res.Token.Reveal())
	if err != nil || id != f.user {
		t.Fatalf("Authenticate: %+v %v", id, err)
	}

	// Expiração por inatividade e deslizamento.
	f.clk.add(SessionIdle - time.Minute)
	if _, _, err := f.svc.Authenticate(ctx, res.Token.Reveal()); err != nil {
		t.Fatal("expirou antes do tempo")
	}
	f.clk.add(SessionIdle - time.Minute) // o acesso anterior deslizou a janela
	if _, _, err := f.svc.Authenticate(ctx, res.Token.Reveal()); err != nil {
		t.Fatal("expiração não deslizou")
	}
	f.clk.add(SessionIdle)
	if _, _, err := f.svc.Authenticate(ctx, res.Token.Reveal()); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("sessão ociosa deveria expirar: %v", err)
	}

	// Logout revoga.
	f.clk.add(time.Minute)
	res, _ = f.login("gabriel", pw, f.code())
	if err := f.svc.Logout(ctx, f.user, res.Token.Reveal()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Authenticate(ctx, res.Token.Reveal()); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("sessão continua válida após logout")
	}
	if _, _, err := f.svc.Authenticate(ctx, "inventado"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("token inventado aceito")
	}
}

func TestSessionValidDoesNotRenew(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	res, _ := f.login("gabriel", pw, f.code())
	token := res.Token.Reveal()
	valid := func(token string) bool {
		t.Helper()
		ok, err := f.svc.SessionValid(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !valid(token) || valid("") || valid("inventado") {
		t.Fatal("validade inicial errada")
	}
	// Conferir perto do limite não desliza a janela: a sessão expira na hora certa.
	f.clk.add(SessionIdle - time.Minute)
	if !valid(token) {
		t.Fatal("expirou antes do tempo")
	}
	f.clk.add(time.Minute)
	if valid(token) {
		t.Fatal("SessionValid renovou a sessão")
	}

	res, _ = f.login("gabriel", pw, f.code())
	token = res.Token.Reveal()
	if _, err := f.repo.db.Write.ExecContext(ctx, `UPDATE users SET disabled = 1`); err != nil {
		t.Fatal(err)
	}
	if valid(token) {
		t.Fatal("sessão de usuário desativado continua válida")
	}
	if _, err := f.repo.db.Write.ExecContext(ctx, `UPDATE users SET disabled = 0`); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Logout(ctx, f.user, token); err != nil {
		t.Fatal(err)
	}
	if valid(token) {
		t.Fatal("sessão continua válida após logout")
	}
}

func TestSessionMaxAge(t *testing.T) {
	f := setup(t)
	res, _ := f.login("gabriel", pw, f.code())
	for elapsed := time.Duration(0); elapsed < SessionMaxAge; elapsed += 6 * time.Hour {
		f.clk.add(6 * time.Hour)
		_, _, _ = f.svc.Authenticate(context.Background(), res.Token.Reveal())
	}
	if _, _, err := f.svc.Authenticate(context.Background(), res.Token.Reveal()); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("sessão passou do máximo absoluto")
	}
}

func TestLoginFailuresAreGenericAndAudited(t *testing.T) {
	f := setup(t)
	cases := []struct {
		user, pass, code, reason string
	}{
		{"ninguem", pw, f.code(), "unknown_user"},
		{"gabriel", "senha errada qualquer", f.code(), "bad_password"},
		{"gabriel", pw, wrongCode(f.enr.Secret, f.clk.now()), "bad_totp"},
	}
	for _, c := range cases {
		_, err := f.login(c.user, c.pass, c.code)
		if !errors.Is(err, ErrInvalidCredentials) || err.Error() != ErrInvalidCredentials.Error() {
			t.Errorf("%s: erro deveria ser genérico: %v", c.reason, err)
		}
		if e := f.audit.last(); e.Outcome != auditlog.Failure || e.Details["reason"] != c.reason {
			t.Errorf("%s: auditoria: %+v", c.reason, e)
		}
		for _, v := range f.audit.last().Details {
			if strings.Contains(v, c.pass) {
				t.Fatal("senha na auditoria")
			}
		}
	}
}

func TestTOTPReplayRejected(t *testing.T) {
	f := setup(t)
	code := f.code()
	if _, err := f.login("gabriel", pw, code); err != nil {
		t.Fatal(err)
	}
	if _, err := f.login("gabriel", pw, code); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("mesmo código TOTP aceito duas vezes")
	}
	if f.audit.last().Details["reason"] != "bad_totp" {
		t.Fatalf("motivo: %+v", f.audit.last())
	}
}

func TestConcurrentReplayOnlyOneWins(t *testing.T) {
	f := setup(t)
	code := f.code()
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.login("gabriel", pw, code); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d logins com o mesmo código", wins)
	}
}

func TestRateLimit(t *testing.T) {
	f := setup(t)
	for range freeFailures {
		_, _ = f.login("gabriel", "errada errada errada", "000000")
	}
	_, err := f.login("gabriel", pw, f.code())
	var rl *RateLimitError
	if !errors.As(err, &rl) || rl.Wait <= 0 {
		t.Fatalf("deveria bloquear mesmo com credenciais certas: %v", err)
	}
	if e := f.audit.last(); e.Outcome != auditlog.Denied {
		t.Fatalf("bloqueio não auditado: %+v", e)
	}
	f.clk.add(time.Minute)
	if _, err := f.login("gabriel", pw, f.code()); err != nil {
		t.Fatalf("não liberou depois da espera: %v", err)
	}
}

func TestDisabledUser(t *testing.T) {
	f := setup(t)
	res, _ := f.login("gabriel", pw, f.code())
	if _, err := f.repo.db.Write.ExecContext(context.Background(), `UPDATE users SET disabled = 1`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Authenticate(context.Background(), res.Token.Reveal()); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("sessão de usuário desativado continua válida")
	}
	f.clk.add(time.Minute)
	if _, err := f.login("gabriel", pw, f.code()); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal("usuário desativado entrou")
	}
}

func TestJanitorQuery(t *testing.T) {
	f := setup(t)
	_, _ = f.login("gabriel", pw, f.code())
	n, err := f.repo.DeleteExpiredSessions(context.Background(), f.clk.now().Add(SessionIdle+time.Second))
	if err != nil || n != 1 {
		t.Fatalf("limpeza: %d %v", n, err)
	}
}

func TestHTTPFlow(t *testing.T) {
	f := setup(t)
	h := NewHandler(f.svc, slog.New(slog.DiscardHandler))
	mux := http.NewServeMux()
	h.Register(mux)
	mux.Handle("POST /api/admin/x", h.ProtectAdmin(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))

	do := func(method, url, body string, hdr map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	if rec := do("GET", "/api/auth/me", "", nil); rec.Code != 401 {
		t.Fatalf("me sem sessão: %d", rec.Code)
	}
	if rec := do("POST", "/api/auth/login", `{"username":"gabriel","password":"x","totp":"1"}`, nil); rec.Code != 401 ||
		!strings.Contains(rec.Body.String(), "credenciais inválidas") {
		t.Fatalf("login errado: %d %s", rec.Code, rec.Body)
	}
	body, _ := json.Marshal(map[string]string{"username": "gabriel", "password": pw, "totp": f.code()})
	rec := do("POST", "/api/auth/login", string(body), nil)
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("cookie de sessão ausente")
	}
	c := cookies[0]
	if c.Name != CookieName || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" {
		t.Fatalf("atributos do cookie: %+v", c)
	}
	if strings.Contains(rec.Body.String(), c.Value) {
		t.Fatal("token da sessão no corpo da resposta")
	}
	var sr sessionResp
	_ = json.Unmarshal(rec.Body.Bytes(), &sr)
	if sr.CSRFToken == "" || sr.User.Username != "gabriel" {
		t.Fatalf("resposta do login: %s", rec.Body)
	}

	if rec := do("GET", "/api/auth/me", "", nil, c); rec.Code != 200 || !strings.Contains(rec.Body.String(), sr.CSRFToken) {
		t.Fatalf("me: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/admin/x", "", nil, c); rec.Code != 403 {
		t.Fatalf("POST sem CSRF: %d", rec.Code)
	}
	if rec := do("POST", "/api/admin/x", "", map[string]string{CSRFHeader: "errado"}, c); rec.Code != 403 {
		t.Fatalf("POST com CSRF errado: %d", rec.Code)
	}
	if rec := do("POST", "/api/admin/x", "", map[string]string{CSRFHeader: sr.CSRFToken}, c); rec.Code != 204 {
		t.Fatalf("POST admin com CSRF: %d", rec.Code)
	}
	if rec := do("POST", "/api/auth/logout", "", map[string]string{CSRFHeader: sr.CSRFToken}, c); rec.Code != 204 {
		t.Fatalf("logout: %d", rec.Code)
	}
	if rec := do("GET", "/api/auth/me", "", nil, c); rec.Code != 401 {
		t.Fatalf("me após logout: %d", rec.Code)
	}
	if rec := do("POST", "/api/auth/login", `{"username":"g","extra":1}`, nil); rec.Code != 400 {
		t.Fatalf("campo desconhecido: %d", rec.Code)
	}

	for range freeFailures + 1 {
		do("POST", "/api/auth/login", `{"username":"gabriel","password":"x","totp":"1"}`, nil)
	}
	if rec := do("POST", "/api/auth/login", `{"username":"gabriel","password":"x","totp":"1"}`, nil); rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("rate limit HTTP: %d %v", rec.Code, rec.Header())
	}
}

func TestRequireAdminBlocksMember(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxKey{}, authed{id: Identity{ID: "2", Role: RoleMember}})
	rec := httptest.NewRecorder()
	RequireAdmin(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("membro passou") })).
		ServeHTTP(rec, httptest.NewRequestWithContext(ctx, "GET", "/", nil))
	if rec.Code != 403 {
		t.Fatalf("membro: %d", rec.Code)
	}
}

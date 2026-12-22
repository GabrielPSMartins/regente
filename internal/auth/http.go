package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"

	"github.com/GabrielPSMartins/regente/internal/platform/secret"
)

const maxLoginBody = 4 << 10

type ctxKey struct{}

type authed struct {
	id    Identity
	sess  Session
	token string
}

// IdentityFrom devolve o usuário autenticado da requisição.
func IdentityFrom(ctx context.Context) (Identity, bool) {
	a, ok := ctx.Value(ctxKey{}).(authed)
	return a.id, ok
}

// Handler expõe login, logout e "quem sou eu", e fornece os middlewares
// usados pelas rotas dos outros módulos.
type Handler struct {
	svc *Service
	log *slog.Logger
}

// NewHandler cria o handler.
func NewHandler(svc *Service, log *slog.Logger) *Handler { return &Handler{svc: svc, log: log} }

// Register registra as rotas de autenticação.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/auth/login", h.login)
	mux.Handle("POST /api/auth/logout", h.Protect(http.HandlerFunc(h.logout)))
	mux.Handle("GET /api/auth/me", h.Protect(http.HandlerFunc(h.me)))
}

// Protect exige sessão válida e, em métodos que mudam estado, o token CSRF
// no cabeçalho X-CSRF-Token (a terceira camada; ADR-011).
func (h *Handler) Protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(CookieName)
		token := ""
		if err == nil {
			token = c.Value
		}
		id, sess, err := h.svc.Authenticate(r.Context(), token)
		if err != nil {
			if !errors.Is(err, ErrUnauthenticated) {
				h.log.ErrorContext(r.Context(), "autenticar sessão", "err", err)
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno"})
				return
			}
			if token != "" {
				clearCookie(w)
			}
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": ErrUnauthenticated.Error()})
			return
		}
		if !safeMethod(r.Method) {
			got := r.Header.Get(CSRFHeader)
			if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRFToken)) != 1 {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "token CSRF ausente ou inválido"})
				return
			}
		}
		ctx := context.WithValue(r.Context(), ctxKey{}, authed{id: id, sess: sess, token: token})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// StillValid confere de novo a sessão que Protect pôs no contexto. Serve a
// conexões que sobrevivem à requisição (WebSocket). Na dúvida (erro no
// banco), responde false: o cliente reconecta e passa por Protect.
func (h *Handler) StillValid(ctx context.Context) bool {
	a, ok := ctx.Value(ctxKey{}).(authed)
	if !ok {
		return false
	}
	valid, err := h.svc.SessionValid(ctx, a.token)
	if err != nil && ctx.Err() == nil {
		h.log.ErrorContext(ctx, "revalidar sessão", "err", err)
	}
	return valid && err == nil
}

// RequireAdmin deve vir depois de Protect.
func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFrom(r.Context())
		if !ok || id.Role != RoleAdmin {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "acesso restrito a administradores"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ProtectAdmin = Protect + RequireAdmin.
func (h *Handler) ProtectAdmin(next http.Handler) http.Handler { return h.Protect(RequireAdmin(next)) }

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	TOTP     string `json:"totp"`
}

type sessionResp struct {
	User      Identity `json:"user"`
	CSRFToken string   `json:"csrf_token"`
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLoginBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req loginReq
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON inválido"})
		return
	}
	res, err := h.svc.Login(r.Context(), LoginRequest{
		Username: req.Username, Password: secret.New(req.Password), TOTP: req.TOTP,
		IP: clientIP(r), UserAgent: r.UserAgent(),
	})
	var rl *RateLimitError
	switch {
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(rl.Wait.Seconds()))))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": ErrRateLimited.Error()})
		return
	case errors.Is(err, ErrInvalidCredentials):
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": ErrInvalidCredentials.Error()})
		return
	case err != nil:
		h.log.ErrorContext(r.Context(), "login", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: res.Token.Reveal(), Path: "/",
		Expires: res.ExpiresAt, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, sessionResp{User: res.Identity, CSRFToken: res.CSRFToken})
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	a, _ := r.Context().Value(ctxKey{}).(authed)
	if err := h.svc.Logout(r.Context(), a.id, a.token); err != nil {
		h.log.ErrorContext(r.Context(), "logout", "err", err)
	}
	clearCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	a, _ := r.Context().Value(ctxKey{}).(authed)
	writeJSON(w, http.StatusOK, sessionResp{User: a.id, CSRFToken: a.sess.CSRFToken})
}

func clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
	})
}

// clientIP usa só RemoteAddr: X-Forwarded-For é ignorado de propósito, pois
// qualquer cliente pode forjá-lo e escapar do rate limit.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

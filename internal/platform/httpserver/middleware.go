package httpserver

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/logging"
)

// Middleware envolve um handler.
type Middleware func(http.Handler) http.Handler

// Chain aplica os middlewares na ordem dada: o primeiro é o mais externo.
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// HeaderRequestID é o cabeçalho de resposta com o id da requisição.
const HeaderRequestID = "X-Request-Id"

// RequestID gera um id aleatório por requisição, coloca no context (para o
// log) e devolve no cabeçalho. Um id enviado pelo cliente é ignorado: é dado
// não confiável e poderia forjar correlação nos logs.
func RequestID() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := newID()
			w.Header().Set(HeaderRequestID, id)
			next.ServeHTTP(w, r.WithContext(logging.WithRequestID(r.Context(), id)))
		})
	}
}

func newID() string {
	var b [12]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read nunca falha (Go 1.24+)
	return hex.EncodeToString(b[:])
}

// Recover captura panics, registra a pilha no log e responde 500 genérico,
// sem vazar detalhes internos ao cliente.
func Recover(log *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer recoverPanic(w, r, log)
			next.ServeHTTP(w, r)
		})
	}
}

func recoverPanic(w http.ResponseWriter, r *http.Request, log *slog.Logger) {
	rec := recover()
	if rec == nil {
		return
	}
	if rec == http.ErrAbortHandler { //nolint:errorlint // sentinela comparada por identidade, como no net/http
		panic(rec) // deixa o net/http abortar a conexão, como esperado
	}
	log.ErrorContext(r.Context(), "panic no handler",
		"panic", slog.AnyValue(rec).String(), "stack", string(debug.Stack()))
	writeJSONError(w, http.StatusInternalServerError, "erro interno")
}

// AllowedHosts rejeita (421) requisições cujo cabeçalho Host não está na
// allowlist. Protege contra DNS rebinding.
func AllowedHosts(hosts []string, log *slog.Logger) Middleware {
	allowed := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		allowed[strings.ToLower(h)] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !allowed[hostOnly(r.Host)] {
				log.WarnContext(r.Context(), "host não permitido", "host", truncate(r.Host, 100))
				writeJSONError(w, http.StatusMisdirectedRequest, "host não permitido")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// hostOnly remove a porta e os colchetes de IPv6 e normaliza para minúsculas.
func hostOnly(hostport string) string {
	h := hostport
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		h = host
	}
	return strings.ToLower(strings.Trim(h, "[]"))
}

// SecurityHeaders aplica cabeçalhos defensivos. A CSP aqui é a da API (nada
// pode ser carregado); a UI terá a própria CSP na Fase 5.
func SecurityHeaders() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
			h.Set("Cache-Control", "no-store")
			next.ServeHTTP(w, r)
		})
	}
}

// AccessLog registra método, caminho (sem query string, que pode conter
// tokens), status, bytes e duração.
func AccessLog(log *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)
			log.InfoContext(r.Context(), "http",
				"method", r.Method,
				"path", truncate(r.URL.Path, 200),
				"status", rec.status,
				"bytes", rec.bytes,
				"duration_ms", time.Since(start).Milliseconds(),
				"remote", r.RemoteAddr,
			)
		})
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
	wrote  bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wrote {
		s.status, s.wrote = code, true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	s.wrote = true
	n, err := s.ResponseWriter.Write(b)
	s.bytes += n
	return n, err
}

// Unwrap permite que http.ResponseController alcance o writer original
// (necessário para Flush e deadlines no streaming).
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

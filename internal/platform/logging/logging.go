// Package logging monta o *slog.Logger do processo: JSON ou texto,
// enriquecido com request_id e run_id do context e com redação defensiva de
// atributos cujo nome sugere segredo. O logger é criado no composition root e
// injetado; não há logger global.
package logging

import (
	"context"
	"io"
	"log/slog"
	"regexp"

	"github.com/GabrielPSMartins/regente/internal/platform/secret"
)

// Chaves de atributo padronizadas.
const (
	KeyRequestID = "request_id"
	KeyRunID     = "run_id"
)

// sensitiveKey casa nomes de atributo que provavelmente carregam segredo.
// É defesa em profundidade: o mecanismo principal é o tipo secret.Secret.
var sensitiveKey = regexp.MustCompile(`(?i)(pass(word|wd)?|secret|token|api[_-]?key|authorization|cookie|credential|session[_-]?id|totp|otp)`)

// New cria o logger. format: "json" ou "text".
func New(w io.Writer, level slog.Leveler, format string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: level, ReplaceAttr: redact}
	var h slog.Handler
	if format == "text" {
		h = slog.NewTextHandler(w, opts)
	} else {
		h = slog.NewJSONHandler(w, opts)
	}
	return slog.New(contextHandler{h})
}

func redact(_ []string, a slog.Attr) slog.Attr {
	if a.Value.Kind() != slog.KindGroup && sensitiveKey.MatchString(a.Key) {
		return slog.String(a.Key, secret.Redacted)
	}
	return a
}

type ctxKey int

const (
	requestIDKey ctxKey = iota
	runIDKey
)

// WithRequestID devolve um context com o id da requisição HTTP.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, id)
}

// RequestID devolve o id da requisição, ou vazio.
func RequestID(ctx context.Context) string {
	v, _ := ctx.Value(requestIDKey).(string)
	return v
}

// WithRunID devolve um context com o id da execução de agente.
func WithRunID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, runIDKey, id)
}

// RunID devolve o id da execução, ou vazio.
func RunID(ctx context.Context) string {
	v, _ := ctx.Value(runIDKey).(string)
	return v
}

// contextHandler acrescenta request_id e run_id do context a cada registro.
// Para funcionar, use os métodos *Context do logger (InfoContext etc.).
type contextHandler struct{ slog.Handler }

func (h contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if id := RequestID(ctx); id != "" {
		r.AddAttrs(slog.String(KeyRequestID, id))
	}
	if id := RunID(ctx); id != "" {
		r.AddAttrs(slog.String(KeyRunID, id))
	}
	return h.Handler.Handle(ctx, r)
}

func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{h.Handler.WithAttrs(attrs)}
}

func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{h.Handler.WithGroup(name)}
}

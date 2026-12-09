package httpserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"
)

// Check verifica uma dependência para o /readyz (ex.: db.Ping).
type Check func(ctx context.Context) error

// readyTimeout limita o tempo total das verificações de prontidão.
const readyTimeout = 2 * time.Second

// RegisterHealth registra GET /healthz (vivo: o processo responde) e
// GET /readyz (pronto: todas as dependências respondem). Em falha, o corpo
// diz só qual verificação falhou; o erro detalhado vai para o log.
func RegisterHealth(mux *http.ServeMux, checks map[string]Check, log *slog.Logger) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
		defer cancel()
		results := make(map[string]string, len(checks))
		status, code := "ok", http.StatusOK
		for name, check := range checks {
			if err := check(ctx); err != nil {
				log.WarnContext(ctx, "verificação de prontidão falhou", "check", name, "err", err)
				results[name] = "fail"
				status, code = "unavailable", http.StatusServiceUnavailable
				continue
			}
			results[name] = "ok"
		}
		writeJSON(w, code, map[string]any{"status": status, "checks": results})
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

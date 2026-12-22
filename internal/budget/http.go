package budget

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
)

const maxBody = 1 << 10

// Identity devolve o id do usuário autenticado da requisição.
type Identity func(ctx context.Context) (userID string, ok bool)

// Handler expõe o consumo e os limites. Cada pessoa só vê os próprios.
type Handler struct {
	svc *Service
	who Identity
	log *slog.Logger
}

// NewHandler cria o handler.
func NewHandler(svc *Service, who Identity, log *slog.Logger) *Handler {
	return &Handler{svc: svc, who: who, log: log}
}

// Register registra as rotas. guard aplica sessão e CSRF; é obrigatório.
func (h *Handler) Register(mux *http.ServeMux, guard func(http.Handler) http.Handler) {
	mux.Handle("GET /api/usage", guard(http.HandlerFunc(h.usage)))
	mux.Handle("GET /api/budgets", guard(http.HandlerFunc(h.list)))
	mux.Handle("PUT /api/budgets", guard(http.HandlerFunc(h.set)))
	mux.Handle("DELETE /api/budgets", guard(http.HandlerFunc(h.delete)))
}

func (h *Handler) usage(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	rep, err := h.svc.Report(r.Context(), uid, r.URL.Query().Get("month"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	ls, err := h.svc.Limits(r.Context(), uid)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"budgets": ls})
}

func (h *Handler) set(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	var req struct {
		AgentID    string   `json:"agent_id"`
		MonthlyUSD *float64 `json:"monthly_usd"` // ponteiro: ausente é erro, 0 é "não executar"
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON inválido"})
		return
	}
	if req.MonthlyUSD == nil {
		h.fail(w, r, ErrInvalidLimit)
		return
	}
	if err := h.svc.SetLimit(r.Context(), uid, req.AgentID, *req.MonthlyUSD); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteLimit(r.Context(), uid, r.URL.Query().Get("agent_id")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) user(w http.ResponseWriter, r *http.Request) (string, bool) {
	uid, ok := h.who(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "não autenticado"})
	}
	return uid, ok
}

// fail traduz erros. Agente de outra pessoa responde como inexistente.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrAgentNotFound), errors.Is(err, ErrForbidden):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": ErrAgentNotFound.Error()})
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": ErrNotFound.Error()})
	case errors.Is(err, ErrInvalidLimit):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": ErrInvalidLimit.Error()})
	case errors.Is(err, ErrInvalidMonth):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": ErrInvalidMonth.Error()})
	default:
		h.log.ErrorContext(r.Context(), "orçamento", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno"})
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

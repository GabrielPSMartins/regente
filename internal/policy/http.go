package policy

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
)

const maxBody = 256 << 10 // o simulador recebe a entrada inteira da ferramenta

// Identity devolve o id do usuário autenticado da requisição.
type Identity func(ctx context.Context) (userID string, ok bool)

// Handler expõe a política dos agentes e o simulador.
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
	mux.Handle("GET /api/agents/{id}/policy", guard(h.handle(h.get)))
	mux.Handle("PUT /api/agents/{id}/policy", guard(h.handle(h.setLevel)))
	mux.Handle("POST /api/agents/{id}/policy/rules", guard(h.handle(h.addRule)))
	mux.Handle("DELETE /api/agents/{id}/policy/rules/{rule}", guard(h.handle(h.deleteRule)))
	mux.Handle("POST /api/agents/{id}/policy/simulate", guard(h.handle(h.simulate)))
}

var errBadJSON = errors.New("JSON inválido")

// handle resolve identidade e erros; corpo nil responde 204.
func (h *Handler) handle(fn func(w http.ResponseWriter, r *http.Request, uid string) (int, any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, ok := h.who(r.Context())
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "não autenticado"})
			return
		}
		code, body, err := fn(w, r, uid)
		switch {
		case err != nil:
			h.fail(w, r, err)
		case body == nil:
			w.WriteHeader(http.StatusNoContent)
		default:
			writeJSON(w, code, body)
		}
	})
}

func (h *Handler) get(_ http.ResponseWriter, r *http.Request, uid string) (int, any, error) {
	p, err := h.svc.Get(r.Context(), uid, r.PathValue("id"))
	return http.StatusOK, p, err
}

func (h *Handler) setLevel(w http.ResponseWriter, r *http.Request, uid string) (int, any, error) {
	var req struct {
		Level Level `json:"level"`
	}
	if err := decode(w, r, &req); err != nil {
		return 0, nil, err
	}
	return 0, nil, h.svc.SetLevel(r.Context(), uid, r.PathValue("id"), req.Level)
}

func (h *Handler) addRule(w http.ResponseWriter, r *http.Request, uid string) (int, any, error) {
	var req struct {
		Tool     string   `json:"tool"`
		Scope    string   `json:"scope"`
		Decision Decision `json:"decision"`
	}
	if err := decode(w, r, &req); err != nil {
		return 0, nil, err
	}
	rule, err := h.svc.AddRule(r.Context(), uid, r.PathValue("id"), req.Tool, req.Scope, req.Decision)
	return http.StatusCreated, rule, err
}

func (h *Handler) deleteRule(_ http.ResponseWriter, r *http.Request, uid string) (int, any, error) {
	return 0, nil, h.svc.DeleteRule(r.Context(), uid, r.PathValue("id"), r.PathValue("rule"))
}

func (h *Handler) simulate(w http.ResponseWriter, r *http.Request, uid string) (int, any, error) {
	var req struct {
		Tool  string          `json:"tool"`
		Input json.RawMessage `json:"input"`
	}
	if err := decode(w, r, &req); err != nil {
		return 0, nil, err
	}
	v, err := h.svc.Simulate(r.Context(), uid, r.PathValue("id"), req.Tool, req.Input)
	return http.StatusOK, v, err
}

// fail traduz erros. Agente de outra pessoa responde como inexistente.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	for _, e := range []struct {
		is, show error
		code     int
	}{
		{ErrForbidden, ErrAgentNotFound, http.StatusNotFound},
		{ErrAgentNotFound, ErrAgentNotFound, http.StatusNotFound},
		{ErrRuleNotFound, ErrRuleNotFound, http.StatusNotFound},
		{ErrRuleConflict, ErrRuleConflict, http.StatusConflict},
		{ErrTooManyRules, ErrTooManyRules, http.StatusConflict},
		{ErrInvalidRule, ErrInvalidRule, http.StatusBadRequest},
		{ErrInvalidLevel, ErrInvalidLevel, http.StatusBadRequest},
		{errBadJSON, errBadJSON, http.StatusBadRequest},
	} {
		if errors.Is(err, e.is) {
			writeJSON(w, e.code, map[string]string{"error": e.show.Error()})
			return
		}
	}
	h.log.ErrorContext(r.Context(), "política", "err", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno"})
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errBadJSON
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

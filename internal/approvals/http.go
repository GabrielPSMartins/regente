package approvals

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

// Handler expõe a fila de aprovações.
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
	mux.Handle("GET /api/approvals", guard(h.handle(h.list)))
	mux.Handle("GET /api/approvals/{id}", guard(h.handle(h.get)))
	mux.Handle("POST /api/approvals/{id}/decide", guard(h.handle(h.decide)))
}

var (
	errBadJSON     = errors.New("JSON inválido")
	errBadStatus   = errors.New("status inválido: use pending ou omita")
	errBadDecision = errors.New("decisão inválida: use approve ou deny")
)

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

func (h *Handler) list(_ http.ResponseWriter, r *http.Request, uid string) (int, any, error) {
	st := r.URL.Query().Get("status")
	if st != "" && st != string(Pending) {
		return 0, nil, errBadStatus
	}
	as, err := h.svc.List(r.Context(), uid, st != "")
	return http.StatusOK, map[string]any{"approvals": as}, err
}

func (h *Handler) get(_ http.ResponseWriter, r *http.Request, uid string) (int, any, error) {
	a, err := h.svc.Get(r.Context(), uid, r.PathValue("id"))
	return http.StatusOK, a, err
}

func (h *Handler) decide(w http.ResponseWriter, r *http.Request, uid string) (int, any, error) {
	var req struct {
		Decision string `json:"decision"`
		Remember bool   `json:"remember"`
	}
	if err := decode(w, r, &req); err != nil {
		return 0, nil, err
	}
	if req.Decision != "approve" && req.Decision != "deny" { // valor desconhecido não pode virar aprovação nem negação
		return 0, nil, errBadDecision
	}
	res, err := h.svc.Decide(r.Context(), uid, r.PathValue("id"), Decision{Approve: req.Decision == "approve", Remember: req.Remember})
	return http.StatusOK, res, err
}

// fail traduz erros. Pedido de outra pessoa responde como inexistente.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	for _, e := range []struct {
		is, show error
		code     int
	}{
		{ErrForbidden, ErrNotFound, http.StatusNotFound},
		{ErrNotFound, ErrNotFound, http.StatusNotFound},
		{ErrNotPending, ErrNotPending, http.StatusConflict},
		{ErrCannotRemember, ErrCannotRemember, http.StatusBadRequest},
		{errBadStatus, errBadStatus, http.StatusBadRequest},
		{errBadDecision, errBadDecision, http.StatusBadRequest},
		{errBadJSON, errBadJSON, http.StatusBadRequest},
	} {
		if errors.Is(err, e.is) {
			writeJSON(w, e.code, map[string]string{"error": e.show.Error()})
			return
		}
	}
	h.log.ErrorContext(r.Context(), "aprovações", "err", err)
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

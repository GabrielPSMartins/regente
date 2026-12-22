package agents

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

const maxBody = MaxInstructionsLen + 8<<10

// Identity devolve o id do usuário autenticado da requisição.
type Identity func(ctx context.Context) (userID string, ok bool)

// Handler expõe o CRUD de agentes.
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
	mux.Handle("GET /api/agents", guard(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/agents", guard(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/agents/{id}", guard(http.HandlerFunc(h.get)))
	mux.Handle("PUT /api/agents/{id}", guard(http.HandlerFunc(h.update)))
	mux.Handle("DELETE /api/agents/{id}", guard(http.HandlerFunc(h.delete)))
}

// dto acrescenta max_duration_s (Duration não serializa bem em JSON).
type dto struct {
	Agent
	MaxDurationS int64 `json:"max_duration_s"`
}

func toDTO(a Agent) dto { return dto{Agent: a, MaxDurationS: int64(a.MaxDuration / time.Second)} }

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	as, err := h.svc.List(r.Context(), uid)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]dto, 0, len(as))
	for _, a := range as {
		out = append(out, toDTO(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	var spec Spec
	if !decode(w, r, &spec) {
		return
	}
	a, err := h.svc.Create(r.Context(), uid, spec)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toDTO(a))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	a, err := h.svc.Get(r.Context(), uid, r.PathValue("id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toDTO(a))
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	var spec Spec
	if !decode(w, r, &spec) {
		return
	}
	a, err := h.svc.Update(r.Context(), uid, r.PathValue("id"), spec)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toDTO(a))
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	if err := h.svc.Delete(r.Context(), uid, r.PathValue("id")); err != nil {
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

// fail traduz erros. Agente de outra pessoa responde 404 (não revela o id).
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	var ve *ValidationError
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrForbidden):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": ErrNotFound.Error()})
	case errors.Is(err, ErrNameConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": ErrNameConflict.Error()})
	case errors.Is(err, ErrBusy):
		writeJSON(w, http.StatusConflict, map[string]string{"error": ErrBusy.Error()})
	case errors.As(err, &ve):
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "agente inválido", "problems": ve.Problems})
	default:
		h.log.ErrorContext(r.Context(), "agentes", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno"})
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON inválido"})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

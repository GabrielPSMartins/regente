package vault

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/GabrielPSMartins/regente/internal/platform/secret"
)

// maxBody limita o corpo das requisições (valor máximo + folga do JSON).
const maxBody = MaxValueSize + 4<<10

// Identity devolve o id do usuário autenticado da requisição.
type Identity func(ctx context.Context) (userID string, ok bool)

// Handler expõe o cofre via HTTP. NÃO existe rota que devolva o valor de
// um segredo: só criação, rotação, listagem de metadados e remoção.
type Handler struct {
	svc *Service
	who Identity
	log *slog.Logger
}

// NewHandler cria o handler.
func NewHandler(svc *Service, who Identity, log *slog.Logger) *Handler {
	return &Handler{svc: svc, who: who, log: log}
}

// Register registra as rotas. guard aplica autenticação e CSRF; é obrigatório.
func (h *Handler) Register(mux *http.ServeMux, guard func(http.Handler) http.Handler) {
	mux.Handle("GET /api/secrets", guard(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/secrets", guard(http.HandlerFunc(h.create)))
	mux.Handle("PUT /api/secrets/{id}", guard(http.HandlerFunc(h.rotate)))
	mux.Handle("DELETE /api/secrets/{id}", guard(http.HandlerFunc(h.delete)))
}

type createReq struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type rotateReq struct {
	Value string `json:"value"`
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	ms, err := h.svc.List(r.Context(), uid)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"secrets": ms})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	var req createReq
	if !decode(w, r, &req) {
		return
	}
	m, err := h.svc.Create(r.Context(), uid, req.Name, secret.New(req.Value))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, m)
}

func (h *Handler) rotate(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	var req rotateReq
	if !decode(w, r, &req) {
		return
	}
	m, err := h.svc.Rotate(r.Context(), uid, r.PathValue("id"), secret.New(req.Value))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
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

// fail traduz erros de domínio. Segredo de outra pessoa responde 404, para
// não revelar que o id existe.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrForbidden):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "segredo não encontrado"})
	case errors.Is(err, ErrNameConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": ErrNameConflict.Error()})
	case errors.Is(err, ErrInvalidName), errors.Is(err, ErrEmptyValue), errors.Is(err, ErrTooLarge):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		h.log.ErrorContext(r.Context(), "cofre", "err", err)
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

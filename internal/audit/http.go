package audit

import (
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// Handler expõe a auditoria via HTTP (tela 10). Só leitura: não existe rota
// que altere eventos.
type Handler struct {
	svc *Service
	log *slog.Logger
}

// NewHandler cria o handler.
func NewHandler(svc *Service, log *slog.Logger) *Handler { return &Handler{svc: svc, log: log} }

// Register registra as rotas. guard aplica autenticação/autorização (admin);
// é obrigatório, para nenhuma rota ficar aberta por engano.
func (h *Handler) Register(mux *http.ServeMux, guard func(http.Handler) http.Handler) {
	mux.Handle("GET /api/audit", guard(http.HandlerFunc(h.list)))
	mux.Handle("GET /api/audit/verify", guard(http.HandlerFunc(h.verify)))
}

type eventDTO struct {
	Seq       int64             `json:"seq"`
	Time      time.Time         `json:"ts"`
	Actor     string            `json:"actor"`
	Action    string            `json:"action"`
	Target    string            `json:"target,omitempty"`
	Outcome   string            `json:"outcome"`
	RequestID string            `json:"request_id,omitempty"`
	Details   map[string]string `json:"details,omitempty"`
	Hash      string            `json:"hash"`
}

type pageDTO struct {
	Events []eventDTO `json:"events"`
	Next   int64      `json:"next,omitempty"` // passe em ?after= para a próxima página
}

// list: GET /api/audit?after=<seq>&limit=<n>
func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	after, err1 := parseInt(q.Get("after"), 0)
	limit, err2 := parseInt(q.Get("limit"), DefaultPageSize)
	if err1 != nil || err2 != nil || after < 0 || limit < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "parâmetros after/limit inválidos"})
		return
	}
	evs, err := h.svc.List(r.Context(), after, int(min(limit, MaxPageSize)))
	if err != nil {
		h.log.ErrorContext(r.Context(), "listar auditoria", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno"})
		return
	}
	page := pageDTO{Events: make([]eventDTO, 0, len(evs))}
	for _, e := range evs {
		page.Events = append(page.Events, eventDTO{
			Seq: e.Seq, Time: e.Time, Actor: e.Actor, Action: e.Action, Target: e.Target,
			Outcome: string(e.Outcome), RequestID: e.RequestID, Details: e.Details, Hash: hex.EncodeToString(e.Hash),
		})
	}
	if len(evs) > 0 && int64(len(evs)) == min(limit, MaxPageSize) {
		page.Next = evs[len(evs)-1].Seq
	}
	writeJSON(w, http.StatusOK, page)
}

// verify: GET /api/audit/verify
func (h *Handler) verify(w http.ResponseWriter, r *http.Request) {
	res, err := h.svc.Verify(r.Context())
	if err != nil {
		h.log.ErrorContext(r.Context(), "verificar auditoria", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno"})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func parseInt(s string, def int64) (int64, error) {
	if s == "" {
		return def, nil
	}
	return strconv.ParseInt(s, 10, 64)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

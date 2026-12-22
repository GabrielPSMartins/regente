package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Limites do WebSocket (ADR-015).
const (
	maxBody         = 6*100<<10 + 4<<10 // 100 KiB de texto; escapes de JSON (\u00XX) multiplicam por até 6
	wsReadLimit     = 4 << 10           // o cliente só manda comandos pequenos
	wsMaxSubs       = 16
	wsMaxConns      = 20 // por usuário
	wsOutBuffer     = 256
	wsWriteTimeout  = 10 * time.Second
	wsPingInterval  = 30 * time.Second
	wsSessionCheck  = 15 * time.Second // atraso máximo entre o logout e a queda do WebSocket
	wsStatusTooSlow = websocket.StatusPolicyViolation
)

// Identity devolve o id do usuário autenticado da requisição.
type Identity func(ctx context.Context) (userID string, ok bool)

// SessionCheck informa se a sessão da requisição ainda vale (não foi
// encerrada, não expirou, usuário ativo).
type SessionCheck func(ctx context.Context) bool

// Handler expõe conversas por HTTP e os eventos por WebSocket.
type Handler struct {
	svc    *Service
	who    Identity
	valid  SessionCheck
	stream Stream
	log    *slog.Logger

	sessionCheck time.Duration // intervalo entre revalidações

	mu    sync.Mutex
	conns map[string]int // usuário → WebSockets abertos
}

// NewHandler cria o handler.
func NewHandler(svc *Service, who Identity, valid SessionCheck, stream Stream, log *slog.Logger) *Handler {
	return &Handler{svc: svc, who: who, valid: valid, stream: stream, log: log, sessionCheck: wsSessionCheck, conns: map[string]int{}}
}

// Register registra as rotas. guard aplica sessão e CSRF; é obrigatório. O
// /ws é um GET (sem token CSRF): a proteção é a sessão mais a checagem de
// Origin do Accept, que recusa páginas de outra origem.
func (h *Handler) Register(mux *http.ServeMux, guard func(http.Handler) http.Handler) {
	mux.Handle("GET /api/conversations", guard(http.HandlerFunc(h.list)))
	mux.Handle("POST /api/conversations", guard(http.HandlerFunc(h.create)))
	mux.Handle("GET /api/conversations/{id}", guard(http.HandlerFunc(h.get)))
	mux.Handle("DELETE /api/conversations/{id}", guard(http.HandlerFunc(h.delete)))
	mux.Handle("POST /api/conversations/{id}/messages", guard(http.HandlerFunc(h.send)))
	mux.Handle("POST /api/conversations/{id}/cancel", guard(http.HandlerFunc(h.cancel)))
	mux.Handle("GET /ws", guard(http.HandlerFunc(h.ws)))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	cs, err := h.svc.List(r.Context(), uid)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": cs})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	var req struct {
		AgentID string `json:"agent_id"`
		Title   string `json:"title"`
	}
	if !decode(w, r, &req) {
		return
	}
	c, err := h.svc.Create(r.Context(), uid, req.AgentID, req.Title)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	c, ms, err := h.svc.Get(r.Context(), uid, r.PathValue("id"), after, limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversation": c, "messages": ms})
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

func (h *Handler) send(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	var req struct {
		Content string `json:"content"`
	}
	if !decode(w, r, &req) {
		return
	}
	m, runID, err := h.svc.Send(r.Context(), uid, r.PathValue("id"), req.Content)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	// 202: a resposta chega pelo WebSocket e fica gravada ao terminar.
	writeJSON(w, http.StatusAccepted, map[string]any{"message": m, "run_id": runID})
}

func (h *Handler) cancel(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	if err := h.svc.Cancel(r.Context(), uid, r.PathValue("id")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// --- WebSocket ---

type wsIn struct {
	Type           string `json:"type"` // subscribe | unsubscribe
	ConversationID string `json:"conversation_id"`
}

type wsOut struct {
	Type           string          `json:"type"` // event | subscribed | unsubscribed | error
	ConversationID string          `json:"conversation_id,omitempty"`
	Event          json.RawMessage `json:"event,omitempty"`
	Error          string          `json:"error,omitempty"`
}

// ws: o cliente assina conversas suas e recebe os eventos delas.
func (h *Handler) ws(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.user(w, r)
	if !ok {
		return
	}
	if !h.acquireConn(uid) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "WebSockets demais abertos; feche outras abas"})
		return
	}
	defer h.releaseConn(uid)
	// Sem OriginPatterns: só aceita Origin igual ao Host (ou ausente, como
	// em clientes de terminal). Barra WebSocket cross-site (CSWSH).
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept já respondeu (ex.: 403 por Origin)
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(wsReadLimit)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	s := &wsSession{h: h, conn: conn, uid: uid, out: make(chan wsOut, wsOutBuffer), subs: map[string]func(){}, cancel: cancel}
	defer s.unsubscribeAll()
	go s.writer(ctx)
	s.reader(ctx)
}

func (h *Handler) acquireConn(uid string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns[uid] >= wsMaxConns {
		return false
	}
	h.conns[uid]++
	return true
}

func (h *Handler) releaseConn(uid string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns[uid]--; h.conns[uid] <= 0 {
		delete(h.conns, uid)
	}
}

type wsSession struct {
	h      *Handler
	conn   *websocket.Conn
	uid    string
	out    chan wsOut
	cancel context.CancelFunc

	mu   sync.Mutex
	subs map[string]func()
	wg   sync.WaitGroup
}

func (s *wsSession) reader(ctx context.Context) {
	for {
		_, data, err := s.conn.Read(ctx)
		if err != nil {
			return
		}
		var in wsIn
		if err := json.Unmarshal(data, &in); err != nil {
			s.send(wsOut{Type: "error", Error: "comando inválido"})
			continue
		}
		switch in.Type {
		case "subscribe":
			s.subscribe(ctx, in.ConversationID)
		case "unsubscribe":
			s.unsubscribe(in.ConversationID)
			s.send(wsOut{Type: "unsubscribed", ConversationID: in.ConversationID})
		default:
			s.send(wsOut{Type: "error", Error: "tipo desconhecido: use subscribe ou unsubscribe"})
		}
	}
}

func (s *wsSession) subscribe(ctx context.Context, convID string) {
	if err := s.h.svc.CanWatch(ctx, s.uid, convID); err != nil {
		// Conversa alheia e inexistente dão a mesma resposta.
		s.send(wsOut{Type: "error", ConversationID: convID, Error: ErrNotFound.Error()})
		return
	}
	s.mu.Lock()
	if _, dup := s.subs[convID]; dup || len(s.subs) >= wsMaxSubs {
		s.mu.Unlock()
		s.send(wsOut{Type: "error", ConversationID: convID, Error: "já assinada ou limite de assinaturas atingido"})
		return
	}
	events, stop, err := s.h.stream.Subscribe(Topic(convID))
	if err != nil {
		s.mu.Unlock()
		s.send(wsOut{Type: "error", ConversationID: convID, Error: "servidor encerrando"})
		return
	}
	// O cancelamento é marcado por assinatura, não por conversa: quem cancela
	// e reassina a mesma conversa já tem outra entrada em s.subs.
	stopped := &atomic.Bool{}
	s.subs[convID] = func() {
		stopped.Store(true)
		stop()
	}
	s.wg.Add(1)
	s.mu.Unlock()

	s.send(wsOut{Type: "subscribed", ConversationID: convID})
	go func() {
		defer s.wg.Done()
		for ev := range events {
			if stopped.Load() || !s.send(wsOut{Type: "event", ConversationID: convID, Event: ev}) {
				return
			}
		}
		// Canal fechado sem unsubscribe: o bus desconectou por lentidão.
		if !stopped.Load() {
			_ = s.conn.Close(wsStatusTooSlow, "cliente lento: reconecte e recarregue a conversa")
			s.cancel()
		}
	}()
}

func (s *wsSession) unsubscribe(convID string) {
	s.mu.Lock()
	stop, ok := s.subs[convID]
	delete(s.subs, convID)
	s.mu.Unlock()
	if ok {
		stop()
	}
}

func (s *wsSession) unsubscribeAll() {
	s.mu.Lock()
	subs := s.subs
	s.subs = map[string]func(){}
	s.mu.Unlock()
	for _, stop := range subs {
		stop()
	}
	s.wg.Wait()
}

// send enfileira sem bloquear. Fila cheia = cliente lento: derruba a
// conexão (nunca trava o runtime nem o bus, ADR-010).
func (s *wsSession) send(m wsOut) bool {
	select {
	case s.out <- m:
		return true
	default:
		_ = s.conn.Close(wsStatusTooSlow, "cliente lento")
		s.cancel()
		return false
	}
}

func (s *wsSession) writer(ctx context.Context) {
	ping := time.NewTicker(wsPingInterval)
	defer ping.Stop()
	check := time.NewTicker(s.h.sessionCheck)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-s.out:
			b, err := json.Marshal(m)
			if err != nil {
				continue
			}
			wctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
			err = s.conn.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				s.cancel()
				return
			}
		case <-check.C:
			// Logout, expiração ou usuário desativado derrubam o WebSocket.
			if !s.h.valid(ctx) {
				_ = s.conn.Close(websocket.StatusPolicyViolation, "sessão encerrada")
				s.cancel()
				return
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := s.conn.Ping(pctx)
			cancel()
			if err != nil {
				s.cancel()
				return
			}
		}
	}
}

// --- utilitários ---

func (h *Handler) user(w http.ResponseWriter, r *http.Request) (string, bool) {
	uid, ok := h.who(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "não autenticado"})
	}
	return uid, ok
}

// fail traduz erros. Conversa ou agente de outra pessoa respondem 404.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	// As respostas usam só o texto do erro de domínio: err pode trazer junto
	// a causa ou uma falha da auditoria, que ficam no log.
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrForbidden):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": ErrNotFound.Error()})
	case errors.Is(err, ErrAgentNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": ErrAgentNotFound.Error()})
	case errors.Is(err, ErrBusy):
		writeJSON(w, http.StatusConflict, map[string]string{"error": ErrBusy.Error()})
	case errors.Is(err, ErrNotRunning):
		writeJSON(w, http.StatusConflict, map[string]string{"error": ErrNotRunning.Error()})
	case errors.Is(err, ErrInvalidTitle):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": ErrInvalidTitle.Error()})
	case errors.Is(err, ErrBadMessage):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": ErrBadMessage.Error()})
	case errors.Is(err, ErrTooManyRuns):
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": ErrTooManyRuns.Error()})
	case errors.Is(err, ErrOverBudget):
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": ErrOverBudget.Error()})
	case errors.Is(err, ErrUsageWindow):
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": ErrUsageWindow.Error()})
	case errors.Is(err, ErrNoRunner):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": ErrNoRunner.Error()})
	case errors.Is(err, ErrShuttingDown):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": ErrShuttingDown.Error()})
	default:
		h.log.ErrorContext(r.Context(), "conversas", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno"})
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "requisição grande demais"})
			return false
		}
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

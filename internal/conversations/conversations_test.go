package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/db"
	"github.com/GabrielPSMartins/regente/migrations"
)

type recorder struct {
	mu sync.Mutex
	es []auditlog.Entry
}

func (r *recorder) Record(_ context.Context, e auditlog.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.es = append(r.es, e)
	return nil
}

func (r *recorder) has(action string, out auditlog.Outcome) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.es {
		if e.Action == action && e.Outcome == out {
			return true
		}
	}
	return false
}

// fakeRuns simula o runtime: cada execução termina quando o teste manda.
type fakeRuns struct {
	mu       sync.Mutex
	n        int
	reqs     []RunRequest
	pending  map[string]chan RunResult
	startErr error
}

func (f *fakeRuns) Start(_ context.Context, req RunRequest) (string, func() RunResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return "", nil, f.startErr
	}
	f.n++
	id := fmt.Sprintf("run-%d", f.n)
	ch := make(chan RunResult, 1)
	f.pending[id] = ch
	f.reqs = append(f.reqs, req)
	return id, func() RunResult { return <-ch }, nil
}

func (f *fakeRuns) Cancel(_ context.Context, _, runID string) error {
	return f.finish(runID, RunResult{Status: "cancelled", Result: "meia resp", Partial: true})
}

func (f *fakeRuns) finish(runID string, r RunResult) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch, ok := f.pending[runID]
	if !ok {
		return ErrNotRunning
	}
	delete(f.pending, runID)
	ch <- r
	return nil
}

func (f *fakeRuns) last() RunRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[len(f.reqs)-1]
}

type owners map[string]string

func (o owners) OwnerOf(_ context.Context, id string) (string, error) {
	if u, ok := o[id]; ok {
		return u, nil
	}
	return "", ErrAgentNotFound
}

type fixture struct {
	svc  *Service
	runs *fakeRuns
	rec  *recorder
	db   *db.DB
}

func setup(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, db.Options{Path: filepath.Join(t.TempDir(), "r.db"), Migrations: migrations.FS})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, u := range []string{"u1", "u2"} {
		if _, err := d.Write.ExecContext(ctx, `INSERT INTO users (id, username, password_hash, role, totp_nonce, totp_secret, created_at, updated_at)
			VALUES (?, ?, 'x', 'member', zeroblob(12), x'00', '', '')`, u, u); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Write.ExecContext(ctx, `INSERT INTO agents (id, owner, name, model, max_turns, max_duration_s, created_at, updated_at)
			VALUES (?, ?, 'a', 'haiku', 5, 60, '', '')`, "ag-"+u, u); err != nil {
			t.Fatal(err)
		}
	}
	runs := &fakeRuns{pending: map[string]chan RunResult{}}
	rec := &recorder{}
	svc := NewService(NewSQLiteRepository(d), owners{"ag-u1": "u1", "ag-u2": "u2"}, runs, rec, slog.New(slog.DiscardHandler))
	return fixture{svc: svc, runs: runs, rec: rec, db: d}
}

// idle espera a finalização gravar (a conversa deixa de estar ocupada).
func idle(t *testing.T, s *Service, convID string) {
	t.Helper()
	for range 200 {
		s.mu.Lock()
		_, busy := s.active[convID]
		s.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("finalização não terminou")
}

func TestConversationLifecycle(t *testing.T) {
	f := setup(t)
	ctx := context.Background()

	if _, err := f.svc.Create(ctx, "u2", "ag-u1", ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("conversa com agente alheio: %v", err)
	}
	if _, err := f.svc.Create(ctx, "u1", "nada", ""); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("agente inexistente: %v", err)
	}
	if _, err := f.svc.Create(ctx, "u1", "ag-u1", strings.Repeat("x", MaxTitleLen+1)); !errors.Is(err, ErrInvalidTitle) {
		t.Fatalf("título longo: %v", err)
	}
	c, err := f.svc.Create(ctx, "u1", "ag-u1", "")
	if err != nil {
		t.Fatal(err)
	}

	m, runID, err := f.svc.Send(ctx, "u1", c.ID, "  qual é   a capital da França?")
	if err != nil || m.Seq != 1 || m.Role != RoleUser {
		t.Fatalf("send: %+v %v", m, err)
	}
	if r := f.runs.last(); r.Topic != Topic(c.ID) || r.ResumeSessionID != "" || r.AgentID != "ag-u1" {
		t.Fatalf("pedido ao runtime: %+v", r)
	}
	if _, _, err := f.svc.Send(ctx, "u1", c.ID, "outra"); !errors.Is(err, ErrBusy) {
		t.Fatalf("segunda mensagem simultânea: %v", err)
	}
	if err := f.svc.Delete(ctx, "u1", c.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("apagar com resposta em andamento: %v", err)
	}
	if cs, _ := f.svc.List(ctx, "u1"); len(cs) != 1 || cs[0].ActiveRunID != runID {
		t.Fatalf("lista deveria mostrar a execução ativa: %+v", cs)
	}
	if err := f.runs.finish(runID, RunResult{Status: "completed", Result: "Paris.", SessionID: "sess-1", Model: "haiku",
		Usage: Usage{InputTokens: 10, OutputTokens: 2}, CostUSD: 0.001}); err != nil {
		t.Fatal(err)
	}
	idle(t, f.svc, c.ID)

	got, ms, err := f.svc.Get(ctx, "u1", c.ID, 0, 0)
	if err != nil || len(ms) != 2 || ms[1].Content != "Paris." || ms[1].Status != MessageComplete || ms[1].Seq != 2 {
		t.Fatalf("mensagens: %+v %v", ms, err)
	}
	if got.Title != "qual é a capital da França?" || got.SessionID != "sess-1" {
		t.Fatalf("título ou sessão: %+v", got)
	}
	var st string
	var out int64
	if err := f.db.Read.QueryRowContext(ctx, `SELECT status, output_tokens FROM runs WHERE id = ?`, runID).Scan(&st, &out); err != nil ||
		st != "completed" || out != 2 {
		t.Fatalf("resumo da execução: %s %d %v", st, out, err)
	}
	if _, ms, _ := f.svc.Get(ctx, "u1", c.ID, 1, 0); len(ms) != 1 || ms[0].Seq != 2 {
		t.Fatalf("paginação após seq 1: %+v", ms)
	}

	// Segunda mensagem retoma a sessão; cancelar guarda a resposta parcial.
	_, _, err = f.svc.Send(ctx, "u1", c.ID, "e da Itália?")
	if err != nil || f.runs.last().ResumeSessionID != "sess-1" {
		t.Fatalf("retomar: %v %+v", err, f.runs.last())
	}
	if err := f.svc.Cancel(ctx, "u2", c.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("cancelar conversa alheia: %v", err)
	}
	if err := f.svc.Cancel(ctx, "u1", c.ID); err != nil {
		t.Fatal(err)
	}
	idle(t, f.svc, c.ID)
	if _, ms, _ := f.svc.Get(ctx, "u1", c.ID, 2, 0); len(ms) != 2 || ms[1].Status != MessagePartial || ms[1].Content != "meia resp" {
		t.Fatalf("resposta parcial: %+v", ms)
	}
	if err := f.svc.Cancel(ctx, "u1", c.ID); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("cancelar sem execução: %v", err)
	}

	// Isolamento: outra pessoa não vê nem apaga.
	if _, _, err := f.svc.Get(ctx, "u2", c.ID, 0, 0); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ler conversa alheia: %v", err)
	}
	if cs, _ := f.svc.List(ctx, "u2"); len(cs) != 0 {
		t.Fatalf("lista de outra pessoa: %+v", cs)
	}
	if err := f.svc.Delete(ctx, "u2", c.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("apagar conversa alheia: %v", err)
	}
	if err := f.svc.Delete(ctx, "u1", c.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Get(ctx, "u1", c.ID, 0, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("depois de apagar: %v", err)
	}

	for _, a := range []string{"conversation.create", "conversation.message", "conversation.cancel", "conversation.delete"} {
		if !f.rec.has(a, auditlog.Success) {
			t.Errorf("auditoria sem %s", a)
		}
	}
	if !f.rec.has("conversation.create", auditlog.Denied) || !f.rec.has("conversation.cancel", auditlog.Denied) {
		t.Error("tentativas negadas não auditadas")
	}
}

func TestStartFailureReleasesConversation(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	c, _ := f.svc.Create(ctx, "u1", "ag-u1", "t")
	f.runs.startErr = errors.Join(ErrTooManyRuns, errors.New("runtime"))
	if _, _, err := f.svc.Send(ctx, "u1", c.ID, "oi"); !errors.Is(err, ErrTooManyRuns) {
		t.Fatalf("erro do runtime: %v", err)
	}
	if !f.rec.has("conversation.message", auditlog.Denied) {
		t.Error("limite não auditado como negado")
	}
	f.runs.startErr = nil
	if _, _, err := f.svc.Send(ctx, "u1", c.ID, "oi"); err != nil {
		t.Fatalf("conversa ficou travada: %v", err)
	}
	if _, ms, _ := f.svc.Get(ctx, "u1", c.ID, 0, 0); len(ms) != 1 {
		t.Fatalf("a tentativa recusada não deveria gravar mensagem: %+v", ms)
	}
}

func TestFailedRunAndShutdown(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	c, _ := f.svc.Create(ctx, "u1", "ag-u1", "t")
	_, runID, _ := f.svc.Send(ctx, "u1", c.ID, "oi")

	closed := make(chan error, 1)
	go func() { closed <- f.svc.Close(ctx) }()
	select {
	case err := <-closed:
		t.Fatal(err, "Close não esperou a finalização pendente")
	case <-time.After(30 * time.Millisecond):
	}
	_ = f.runs.finish(runID, RunResult{Status: "failed", Error: "limite da assinatura"})
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if _, ms, _ := f.svc.Get(ctx, "u1", c.ID, 0, 0); len(ms) != 2 || ms[1].Status != MessageFailed || ms[1].Content != "limite da assinatura" {
		t.Fatalf("falha sem texto: %+v", ms)
	}
	if _, _, err := f.svc.Send(ctx, "u1", c.ID, "oi"); !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("enviar após Close: %v", err)
	}
}

func TestRecoverInterruptsOrphanRuns(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	c, _ := f.svc.Create(ctx, "u1", "ag-u1", "t")
	if _, _, err := f.svc.Send(ctx, "u1", c.ID, "oi"); err != nil {
		t.Fatal(err)
	}
	// Simula a queda: um serviço novo sobre o mesmo banco.
	fresh := NewService(NewSQLiteRepository(f.db), owners{}, f.runs, f.rec, slog.New(slog.DiscardHandler))
	if err := fresh.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	var st string
	if err := f.db.Read.QueryRowContext(ctx, `SELECT status FROM runs`).Scan(&st); err != nil || st != "interrupted" {
		t.Fatalf("execução órfã: %s %v", st, err)
	}
}

func TestTitleHelpers(t *testing.T) {
	if got := titleFrom(strings.Repeat("á", 70)); len([]rune(got)) != 61 {
		t.Fatalf("título truncado: %q", got)
	}
	if _, err := cleanTitle("linha\nquebrada"); !errors.Is(err, ErrInvalidTitle) {
		t.Fatal("controle aceito no título")
	}
}

// --- HTTP e WebSocket ---

type memStream struct {
	mu   sync.Mutex
	subs map[string][]chan json.RawMessage
}

func (m *memStream) Subscribe(topic string) (<-chan json.RawMessage, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch := make(chan json.RawMessage, 4)
	m.subs[topic] = append(m.subs[topic], ch)
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			list := m.subs[topic]
			for i, c := range list {
				if c == ch {
					m.subs[topic] = append(list[:i], list[i+1:]...)
				}
			}
			close(ch)
		})
	}, nil
}

func (m *memStream) publish(topic, ev string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.subs[topic] {
		c <- json.RawMessage(ev)
	}
	return len(m.subs[topic])
}

func TestHTTPAndWebSocket(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	stream := &memStream{subs: map[string][]chan json.RawMessage{}}
	type key struct{}
	who := func(ctx context.Context) (string, bool) { u, ok := ctx.Value(key{}).(string); return u, ok && u != "" }
	guard := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), key{}, r.Header.Get("X-Test-User"))))
		})
	}
	mux := http.NewServeMux()
	var revoked atomic.Bool
	h := NewHandler(f.svc, who, func(context.Context) bool { return !revoked.Load() }, stream, slog.New(slog.DiscardHandler))
	h.sessionCheck = 20 * time.Millisecond
	h.Register(mux, guard)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	call := func(user, method, path, body string) (int, string) {
		req, _ := http.NewRequestWithContext(ctx, method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("X-Test-User", user)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	if code, _ := call("", "GET", "/api/conversations", ""); code != 401 {
		t.Fatalf("sem identidade: %d", code)
	}
	if code, b := call("u1", "POST", "/api/conversations", `{"agent_id":"ag-u2"}`); code != 404 {
		t.Fatalf("agente alheio: %d %s", code, b)
	}
	if code, _ := call("u1", "POST", "/api/conversations", `{"agent_id":"ag-u1","x":1}`); code != 400 {
		t.Fatalf("campo desconhecido: %d", code)
	}
	code, b := call("u1", "POST", "/api/conversations", `{"agent_id":"ag-u1"}`)
	var c Conversation
	if err := json.Unmarshal([]byte(b), &c); code != 201 || err != nil || strings.Contains(b, "session") {
		t.Fatalf("criar: %d %s", code, b)
	}
	if code, _ := call("u2", "GET", "/api/conversations/"+c.ID, ""); code != 404 {
		t.Fatalf("conversa alheia deveria ser 404: %d", code)
	}
	if code, _ := call("u1", "POST", "/api/conversations/"+c.ID+"/cancel", ""); code != 409 {
		t.Fatalf("cancelar sem execução: %d", code)
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	hdr := func(user string) http.Header { return http.Header{"X-Test-User": {user}} }

	// Página de outra origem não abre WebSocket (CSWSH).
	cross := hdr("u1")
	cross.Set("Origin", "https://evil.example")
	dial := func(h http.Header) (*websocket.Conn, int, error) {
		conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: h})
		code := 0
		if resp != nil {
			code = resp.StatusCode
			if resp.Body != nil {
				_ = resp.Body.Close()
			}
		}
		return conn, code, err
	}
	if _, code, err := dial(cross); err == nil || code != 403 {
		t.Fatalf("origem cruzada aceita: %d %v", code, err)
	}

	conn, _, err := dial(hdr("u2"))
	if err != nil {
		t.Fatal(err)
	}
	read := func(conn *websocket.Conn) wsOut {
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_, data, err := conn.Read(rctx)
		if err != nil {
			t.Fatal(err)
		}
		var o wsOut
		_ = json.Unmarshal(data, &o)
		return o
	}
	write := func(conn *websocket.Conn, s string) {
		if err := conn.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	write(conn, `{"type":"subscribe","conversation_id":"`+c.ID+`"}`)
	if o := read(conn); o.Type != "error" {
		t.Fatalf("assinar conversa alheia: %+v", o)
	}
	_ = conn.CloseNow()

	conn, _, err = dial(hdr("u1"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	write(conn, `{"type":"subscribe","conversation_id":"`+c.ID+`"}`)
	if o := read(conn); o.Type != "subscribed" {
		t.Fatalf("assinar: %+v", o)
	}
	write(conn, `não é json`)
	if o := read(conn); o.Type != "error" {
		t.Fatalf("comando inválido: %+v", o)
	}

	code, b = call("u1", "POST", "/api/conversations/"+c.ID+"/messages", `{"content":"oi"}`)
	if code != 202 || !strings.Contains(b, `"run_id":"run-1"`) {
		t.Fatalf("enviar: %d %s", code, b)
	}
	if code, _ := call("u1", "POST", "/api/conversations/"+c.ID+"/messages", `{"content":"oi"}`); code != 409 {
		t.Fatalf("enviar com resposta em andamento: %d", code)
	}
	if n := stream.publish(Topic(c.ID), `{"kind":"text_delta","text":"ol"}`); n != 1 {
		t.Fatalf("assinantes: %d", n)
	}
	if o := read(conn); o.Type != "event" || o.ConversationID != c.ID || !strings.Contains(string(o.Event), "text_delta") {
		t.Fatalf("evento: %+v", o)
	}
	_ = f.runs.finish("run-1", RunResult{Status: "completed", Result: "olá"})
	idle(t, f.svc, c.ID)
	if code, b := call("u1", "GET", "/api/conversations/"+c.ID, ""); code != 200 || !strings.Contains(b, `"olá"`) {
		t.Fatalf("ler: %d %s", code, b)
	}

	// Mensagem acima do limite de leitura derruba a conexão.
	write(conn, `{"type":"subscribe","conversation_id":"`+strings.Repeat("x", wsReadLimit)+`"}`)
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, _, err := conn.Read(rctx); websocket.CloseStatus(err) != websocket.StatusMessageTooBig {
		t.Fatalf("mensagem grande: %v", err)
	}

	// Sessão encerrada (logout) derruba o WebSocket já aberto.
	conn2, _, err := dial(hdr("u1"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn2.CloseNow() }()
	write(conn2, `{"type":"subscribe","conversation_id":"`+c.ID+`"}`)
	if o := read(conn2); o.Type != "subscribed" {
		t.Fatalf("assinar de novo: %+v", o)
	}
	revoked.Store(true)
	if _, _, err := conn2.Read(rctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("sessão encerrada deveria fechar o WebSocket: %v", err)
	}
}

// blockingRepo segura o DeleteConversation para expor a corrida com Send.
type blockingRepo struct {
	Repository
	entered, release chan struct{}
}

func (b blockingRepo) DeleteConversation(ctx context.Context, id string) error {
	close(b.entered)
	<-b.release
	return b.Repository.DeleteConversation(ctx, id)
}

func TestDeleteReservesConversation(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	c, err := f.svc.Create(ctx, "u1", "ag-u1", "")
	if err != nil {
		t.Fatal(err)
	}
	br := blockingRepo{Repository: f.svc.repo, entered: make(chan struct{}), release: make(chan struct{})}
	f.svc.repo = br
	done := make(chan error, 1)
	go func() { done <- f.svc.Delete(ctx, "u1", c.ID) }()
	<-br.entered
	if _, _, err := f.svc.Send(ctx, "u1", c.ID, "oi"); !errors.Is(err, ErrBusy) {
		t.Errorf("Send durante o Delete: %v", err)
	}
	close(br.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Send(ctx, "u1", c.ID, "oi"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Send depois do Delete: %v", err)
	}
}

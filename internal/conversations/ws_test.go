package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
)

// manualStream entrega canais que o teste fecha quando quer: cancelar a
// assinatura não fecha o canal na hora, como pode acontecer no bus real.
type manualStream struct{ chans chan chan json.RawMessage }

func (m manualStream) Subscribe(string) (<-chan json.RawMessage, func(), error) {
	ch := make(chan json.RawMessage, 4)
	m.chans <- ch
	return ch, func() {}, nil
}

type wsClient struct {
	t    *testing.T
	conn *websocket.Conn
}

func (c wsClient) do(typ, conv, want string) {
	c.t.Helper()
	msg := fmt.Sprintf(`{"type":%q,"conversation_id":%q}`, typ, conv)
	if err := c.conn.Write(context.Background(), websocket.MessageText, []byte(msg)); err != nil {
		c.t.Fatal(err)
	}
	if got, err := c.read(); err != nil || got.Type != want {
		c.t.Fatalf("%s: %+v %v, queria %s", typ, got, err, want)
	}
}

func (c wsClient) read() (o wsOut, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := c.conn.Read(ctx)
	if err != nil {
		return o, err
	}
	return o, json.Unmarshal(data, &o)
}

// wsFixture sobe o handler autenticado como u1 e devolve um discador.
func wsFixture(t *testing.T, f fixture, stream Stream) (dial func() (wsClient, int)) {
	t.Helper()
	mux := http.NewServeMux()
	NewHandler(f.svc, func(context.Context) (string, bool) { return "u1", true }, func(context.Context) bool { return true },
		stream, slog.New(slog.DiscardHandler)).Register(mux, func(h http.Handler) http.Handler { return h })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return func() (wsClient, int) {
		conn, resp, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", nil)
		if resp == nil {
			t.Fatal(err)
		}
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err == nil {
			t.Cleanup(func() { _ = conn.CloseNow() })
		}
		return wsClient{t, conn}, resp.StatusCode
	}
}

func newConv(t *testing.T, f fixture) string {
	t.Helper()
	c, err := f.svc.Create(context.Background(), "u1", "ag-u1", "")
	if err != nil {
		t.Fatal(err)
	}
	return c.ID
}

// Cancelar e reassinar a mesma conversa não pode ser confundido com
// lentidão quando o canal da assinatura antiga finalmente fecha.
func TestResubscribeKeepsConnection(t *testing.T) {
	f := setup(t)
	id := newConv(t, f)
	stream := manualStream{chans: make(chan chan json.RawMessage, 2)}
	c, _ := wsFixture(t, f, stream)()
	c.do("subscribe", id, "subscribed")
	older := <-stream.chans
	c.do("unsubscribe", id, "unsubscribed")
	c.do("subscribe", id, "subscribed")
	newer := <-stream.chans

	close(older)
	time.Sleep(50 * time.Millisecond) // dá tempo à goroutine antiga de reagir
	newer <- json.RawMessage(`{"kind":"text_delta"}`)
	if o, err := c.read(); err != nil || o.Type != "event" {
		t.Fatalf("reassinar derrubou a conexão: %+v %v", o, err)
	}

	// Canal ativo fechado pelo bus = cliente lento: aí sim desconecta.
	close(newer)
	if _, err := c.read(); websocket.CloseStatus(err) != wsStatusTooSlow {
		t.Fatalf("cliente lento: %v", err)
	}
}

func TestWebSocketLimits(t *testing.T) {
	f := setup(t)
	stream := &memStream{subs: map[string][]chan json.RawMessage{}}
	dial := wsFixture(t, f, stream)
	c, _ := dial()
	for range wsMaxSubs {
		c.do("subscribe", newConv(t, f), "subscribed")
	}
	c.do("subscribe", newConv(t, f), "error")

	for range wsMaxConns - 1 {
		if _, code := dial(); code != http.StatusSwitchingProtocols {
			t.Fatalf("conexão dentro do limite: %d", code)
		}
	}
	if _, code := dial(); code != http.StatusTooManyRequests {
		t.Fatalf("conexão acima do limite: %d", code)
	}
	_ = c.conn.CloseNow() // fechar uma libera a vaga
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, code := dial(); code == http.StatusSwitchingProtocols {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("vaga não liberada")
		}
	}
}

func TestSendBodyAndErrors(t *testing.T) {
	f := setup(t)
	id := newConv(t, f)
	mux := http.NewServeMux()
	NewHandler(f.svc, func(context.Context) (string, bool) { return "u1", true }, nil, nil, slog.New(slog.DiscardHandler)).
		Register(mux, func(h http.Handler) http.Handler { return h })
	call := func(method, path, body string) (int, string) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body)))
		return rec.Code, rec.Body.String()
	}
	path := "/api/conversations/" + id
	// Só o texto do erro de domínio sai na resposta, sem a causa.
	f.runs.startErr = errors.Join(ErrBadMessage, errors.New("detalhe interno"))
	if code, b := call("POST", path+"/messages", `{"content":""}`); code != 400 || strings.Contains(b, "interno") {
		t.Fatalf("erro: %d %s", code, b)
	}
	f.runs.startErr = nil
	if code, _ := call("POST", path+"/messages", `{"content":"`+strings.Repeat("x", maxBody)+`"}`); code != 413 {
		t.Fatalf("corpo grande demais: %d", code)
	}
	// 100 KiB de texto cabem mesmo com todo caractere escapado.
	if code, b := call("POST", path+"/messages", `{"content":"`+strings.Repeat(`\u0009`, 100<<10)+`"}`); code != 202 {
		t.Fatalf("mensagem com escapes: %d %s", code, b)
	}
	if code, _ := call("DELETE", path, ""); code != 409 {
		t.Fatalf("apagar ocupada: %d", code)
	}
	_ = f.runs.finish("run-1", RunResult{Status: "completed", Result: "ok", SessionID: "s1", Executor: "fake"})
	idle(t, f.svc, id)
	if _, _, err := f.svc.Send(context.Background(), "u1", id, "de novo"); err != nil {
		t.Fatal(err)
	}
	if r := f.runs.last(); r.ResumeSessionID != "s1" || r.ResumeExecutor != "fake" {
		t.Fatalf("retomada: %+v", r)
	}
	_ = f.runs.finish("run-2", RunResult{Status: "completed", Result: "ok"})
	idle(t, f.svc, id)
	if code, _ := call("DELETE", path, ""); code != 204 {
		t.Fatalf("apagar: %d", code)
	}
}

// auditFunc é um auditlog.Logger que só olha o contexto.
type auditFunc func(context.Context) error

func (f auditFunc) Record(ctx context.Context, _ auditlog.Entry) error { return f(ctx) }

func TestAuditSurvivesDisconnect(t *testing.T) {
	f := setup(t)
	id := newConv(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var seen error
	f.svc.audit = auditFunc(func(ctx context.Context) error { seen = ctx.Err(); return seen })
	_ = f.svc.Delete(ctx, "u1", id)
	if seen != nil {
		t.Fatalf("auditoria recebeu contexto cancelado: %v", seen)
	}
}

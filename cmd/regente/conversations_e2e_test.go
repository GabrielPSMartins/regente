package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// hub é um servidor real (com o executor fake) e um usuário logado nele.
type hub struct {
	t    *testing.T
	base string
	auth map[string]string // cookie + X-CSRF-Token
}

// startHub cadastra "gabriel", sobe o serve com ele como runner e faz login.
func startHub(t *testing.T, extra ...string) *hub {
	t.Helper()
	const pw = "senha comprida de teste" //nolint:gosec // G101: senha fictícia de teste
	vars := map[string]string{
		"REGENTE_DATA_DIR": filepath.Join(t.TempDir(), "dados"), "REGENTE_ADDR": freeAddr(t),
		"REGENTE_KEY_SOURCE": "file", "REGENTE_KEY_FILE": filepath.Join(t.TempDir(), "cfg", "master.key"),
		"REGENTE_RUNNER_USER": "gabriel",
	}
	for i := 0; i+1 < len(extra); i += 2 {
		vars[extra[i]] = extra[i+1]
	}
	e, out, errb := testEnv(vars)
	var uri string
	cr := &codeReader{t: t, out: out, uri: &uri}
	e.stdin = cr
	e.readPassword = func(string) (string, error) { return pw, nil }
	if code := run(context.Background(), []string{"admin", "create-user", "-username", "gabriel"}, e); code != exitOK {
		t.Fatalf("create-user: código %d\n%s", code, errb)
	}

	es, _, errs := testEnv(vars)
	addrc := make(chan net.Addr, 1)
	es.ready = func(a net.Addr) { addrc <- a }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"serve"}, es) }()
	t.Cleanup(func() {
		cancel()
		if code := <-done; code != exitOK {
			t.Errorf("serve saiu com %d: %s", code, errs)
		}
	})
	h := &hub{t: t}
	select {
	case a := <-addrc:
		h.base = "http://" + a.String()
	case <-time.After(10 * time.Second):
		t.Fatalf("serve não subiu: %s", errs)
	}

	code := totpNow(t, uri, time.Now())
	if code == cr.used {
		code = totpNow(t, uri, time.Now().Add(30*time.Second)) // anti-replay: passo +1
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.base+"/api/auth/login",
		strings.NewReader(fmt.Sprintf(`{"username":"gabriel","password":%q,"totp":%q}`, pw, code)))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var sess struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sess); err != nil || resp.StatusCode != 200 || len(resp.Cookies()) == 0 {
		t.Fatalf("login: %d %v", resp.StatusCode, err)
	}
	c := resp.Cookies()[0]
	h.auth = map[string]string{"Cookie": c.Name + "=" + c.Value, "X-CSRF-Token": sess.CSRFToken}
	return h
}

// call faz a requisição autenticada, confere o status e decodifica em out (se não nil).
func (h *hub) call(method, path, body string, want int, out any) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, h.base+path, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	for k, v := range h.auth {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		h.t.Fatalf("%s %s: %d (queria %d) %s", method, path, resp.StatusCode, want, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			h.t.Fatalf("%s %s: %v em %s", method, path, err, b)
		}
	}
}

// dial abre o /ws; devolve também o status do handshake.
func (h *hub) dial(hdr map[string]string) (*websocket.Conn, int, error) {
	hh := http.Header{}
	for k, v := range hdr {
		hh.Set(k, v)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(h.base, "http")+"/ws", &websocket.DialOptions{HTTPHeader: hh})
	code := 0
	if resp != nil {
		code = resp.StatusCode
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	}
	return conn, code, err
}

type wsMsg struct {
	Type  string `json:"type"`
	Event struct {
		Kind     string `json:"kind"`
		Text     string `json:"text"`
		Finished *struct {
			Status string `json:"status"`
		} `json:"finished"`
	} `json:"event"`
}

func readWS(t *testing.T, conn *websocket.Conn) wsMsg {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var m wsMsg
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

type convView struct {
	Conversation struct {
		ActiveRunID string `json:"active_run_id"`
	} `json:"conversation"`
	Messages []struct{ Role, Content, Status string } `json:"messages"`
}

// waitMessages espera a conversa ficar livre com n mensagens gravadas (a
// gravação acontece logo depois do run_finished).
func (h *hub) waitMessages(path string, n int) convView {
	h.t.Helper()
	var v convView
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		v = convView{}
		h.call("GET", path, "", 200, &v)
		if len(v.Messages) == n && v.Conversation.ActiveRunID == "" {
			return v
		}
	}
	h.t.Fatalf("esperava %d mensagens: %+v", n, v)
	return v
}

// TestConversationEndToEnd cobre o "pronto quando" da Fase 3 com o executor
// fake: criar agente, mandar mensagem, ver o streaming, retomar e cancelar.
func TestConversationEndToEnd(t *testing.T) {
	h := startHub(t)
	var agent, conv struct {
		ID string `json:"id"`
	}
	h.call("POST", "/api/agents", `{"name":"Revisor","model":"haiku"}`, 201, &agent)
	h.call("POST", "/api/conversations", `{"agent_id":"`+agent.ID+`"}`, 201, &conv)
	path := "/api/conversations/" + conv.ID

	// /ws exige sessão e recusa página de outra origem (CSWSH).
	if _, code, err := h.dial(nil); err == nil || code != 401 {
		t.Fatalf("ws sem sessão: %d %v", code, err)
	}
	if _, code, err := h.dial(map[string]string{"Cookie": h.auth["Cookie"], "Origin": "https://evil.example"}); err == nil || code != 403 {
		t.Fatalf("ws de outra origem: %d %v", code, err)
	}
	conn, _, err := h.dial(map[string]string{"Cookie": h.auth["Cookie"], "Origin": h.base})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	if err := conn.Write(context.Background(), websocket.MessageText,
		[]byte(`{"type":"subscribe","conversation_id":"`+conv.ID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if m := readWS(t, conn); m.Type != "subscribed" {
		t.Fatalf("assinar: %+v", m)
	}

	// turn lê os eventos até o fim e devolve o texto recebido e o status.
	turn := func() (text, status string) {
		if m := readWS(t, conn); m.Event.Kind != "run_started" {
			t.Fatalf("primeiro evento: %+v", m)
		}
		for {
			switch m := readWS(t, conn); m.Event.Kind {
			case "text_delta":
				text += m.Event.Text
			case "run_finished":
				return text, m.Event.Finished.Status
			}
		}
	}

	// 1. Mensagem com resposta em streaming.
	h.call("POST", path+"/messages", `{"content":"olá, Regente"}`, 202, nil)
	if text, st := turn(); text != "eco: olá, Regente" || st != "completed" {
		t.Fatalf("turno 1: %q %s", text, st)
	}
	v := h.waitMessages(path, 2)
	if v.Messages[0].Role != "user" || v.Messages[1].Content != "eco: olá, Regente" || v.Messages[1].Status != "complete" {
		t.Fatalf("histórico: %+v", v)
	}

	// 2. A segunda mensagem retoma a sessão (--resume).
	h.call("POST", path+"/messages", `{"content":"de novo"}`, 202, nil)
	if text, st := turn(); text != "(continuação) eco: de novo" || st != "completed" {
		t.Fatalf("turno 2: %q %s", text, st)
	}
	h.waitMessages(path, 4)

	// 3. Cancelar no meio guarda o texto parcial.
	long := "/slow " + strings.Repeat("bla ", 200)
	h.call("POST", path+"/messages", `{"content":"`+long+`"}`, 202, nil)
	for readWS(t, conn).Event.Kind != "text_delta" {
	}
	h.call("DELETE", "/api/agents/"+agent.ID, "", 409, nil) // apagaria a conversa e deixaria a execução sem controle
	h.call("DELETE", path, "", 409, nil)
	h.call("POST", path+"/cancel", "", 202, nil)
	for {
		if m := readWS(t, conn); m.Event.Kind == "run_finished" {
			if m.Event.Finished.Status != "cancelled" {
				t.Fatalf("cancelar: %+v", m)
			}
			break
		}
	}
	v = h.waitMessages(path, 6)
	if last := v.Messages[5]; last.Status != "partial" || last.Content == "" || !strings.HasPrefix("(continuação) eco: "+long, last.Content) {
		t.Fatalf("parcial: %+v", last)
	}
	h.call("DELETE", path, "", 204, nil)
	h.call("GET", path, "", 404, nil)

	// 4. Apagar a conversa não apaga o consumo; limite atingido recusa com 429.
	var use struct {
		Total struct {
			Runs         int   `json:"runs"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"total"`
		Windows *struct{} `json:"windows"`
	}
	h.call("GET", "/api/usage", "", 200, &use)
	if use.Total.Runs != 3 || use.Total.OutputTokens == 0 || use.Windows == nil {
		t.Fatalf("uso: %+v", use)
	}
	h.call("PUT", "/api/budgets", `{"agent_id":"`+agent.ID+`","monthly_usd":0}`, 204, nil)
	h.call("POST", "/api/conversations", `{"agent_id":"`+agent.ID+`"}`, 201, &conv)
	path = "/api/conversations/" + conv.ID
	h.call("POST", path+"/messages", `{"content":"oi"}`, 429, nil)
	h.call("DELETE", "/api/budgets?agent_id="+agent.ID, "", 204, nil)
	h.call("POST", path+"/messages", `{"content":"oi"}`, 202, nil)
	h.waitMessages(path, 2)
}

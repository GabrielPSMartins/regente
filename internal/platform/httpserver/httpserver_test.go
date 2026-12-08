package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/logging"
)

func testLogger(buf *bytes.Buffer) *slog.Logger {
	return logging.New(buf, slog.LevelDebug, "json")
}

// stack monta o handler como o composition root fará.
func stack(t *testing.T, logBuf *bytes.Buffer, checks map[string]Check, extra func(*http.ServeMux)) http.Handler {
	t.Helper()
	log := testLogger(logBuf)
	mux := http.NewServeMux()
	RegisterHealth(mux, checks, log)
	if extra != nil {
		extra(mux)
	}
	return Chain(mux, RequestID(), Recover(log), AccessLog(log), SecurityHeaders(),
		AllowedHosts([]string{"localhost", "127.0.0.1", "::1"}, log))
}

func do(h http.Handler, method, target, host string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, target, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthz(t *testing.T) {
	var buf bytes.Buffer
	rec := do(stack(t, &buf, nil, nil), http.MethodGet, "/healthz", "localhost:8080")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("healthz: %d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get(HeaderRequestID) == "" {
		t.Error("sem X-Request-Id")
	}
	for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "Cache-Control"} {
		if rec.Header().Get(h) == "" {
			t.Errorf("cabeçalho de segurança ausente: %s", h)
		}
	}
	// Log de acesso com request_id do context.
	var entry map[string]any
	if err := json.Unmarshal(lastLine(buf.Bytes()), &entry); err != nil {
		t.Fatal(err)
	}
	if entry["msg"] != "http" || entry["request_id"] != rec.Header().Get(HeaderRequestID) || entry["status"] != float64(200) {
		t.Fatalf("log de acesso inesperado: %v", entry)
	}
}

func TestReadyz(t *testing.T) {
	var buf bytes.Buffer
	ok := func(context.Context) error { return nil }
	fail := func(context.Context) error { return errors.New("senha=hunter2 em /var/lib/x") }

	rec := do(stack(t, &buf, map[string]Check{"db": ok}, nil), http.MethodGet, "/readyz", "127.0.0.1")
	if rec.Code != http.StatusOK {
		t.Fatalf("readyz ok: %d %s", rec.Code, rec.Body)
	}

	rec = do(stack(t, &buf, map[string]Check{"db": fail, "x": ok}, nil), http.MethodGet, "/readyz", "127.0.0.1")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"db":"fail"`) {
		t.Fatalf("readyz falha: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "hunter2") || strings.Contains(rec.Body.String(), "/var/lib") {
		t.Fatalf("detalhe interno vazou na resposta: %s", rec.Body)
	}
}

func TestAllowedHostsBlocksRebinding(t *testing.T) {
	var buf bytes.Buffer
	h := stack(t, &buf, nil, nil)
	for host, want := range map[string]int{
		"localhost":           http.StatusOK,
		"LOCALHOST:8080":      http.StatusOK,
		"127.0.0.1:8080":      http.StatusOK,
		"[::1]:8080":          http.StatusOK,
		"evil.example.com":    http.StatusMisdirectedRequest,
		"rebind.attacker.net": http.StatusMisdirectedRequest,
		"":                    http.StatusMisdirectedRequest,
	} {
		if rec := do(h, http.MethodGet, "/healthz", host); rec.Code != want {
			t.Errorf("Host %q: status %d, queria %d", host, rec.Code, want)
		}
	}
}

func TestMethodNotAllowed(t *testing.T) {
	var buf bytes.Buffer
	if rec := do(stack(t, &buf, nil, nil), http.MethodPost, "/healthz", "localhost"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz: %d", rec.Code)
	}
}

func TestRecoverHidesPanicDetails(t *testing.T) {
	var buf bytes.Buffer
	h := stack(t, &buf, nil, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) { panic("segredo interno") })
	})
	rec := do(h, http.MethodGet, "/boom", "localhost")
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "segredo") {
		t.Fatalf("panic: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(buf.String(), "panic no handler") || !strings.Contains(buf.String(), "stack") {
		t.Fatal("panic não foi registrado no log")
	}
}

func TestAccessLogOmitsQuery(t *testing.T) {
	var buf bytes.Buffer
	do(stack(t, &buf, nil, nil), http.MethodGet, "/healthz?token=abc123", "localhost")
	if strings.Contains(buf.String(), "abc123") {
		t.Fatalf("query string no log: %s", buf.String())
	}
}

func TestServeGracefulShutdown(t *testing.T) {
	var buf bytes.Buffer
	log := testLogger(&buf)
	started := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /lento", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, "terminou")
	})

	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, New("127.0.0.1:0", mux, log), 5*time.Second, log, func(a net.Addr) { addrc <- a })
	}()
	addr := <-addrc

	type result struct {
		body string
		err  error
	}
	resc := make(chan result, 1)
	go func() {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr.String()+"/lento", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			resc <- result{err: err}
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		resc <- result{string(b), err}
	}()

	<-started
	cancel() // como um SIGTERM: a requisição em andamento deve terminar

	if r := <-resc; r.err != nil || r.body != "terminou" {
		t.Fatalf("requisição em andamento foi cortada: %q %v", r.body, r.err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
	d := net.Dialer{Timeout: 200 * time.Millisecond}
	if _, err := d.DialContext(context.Background(), "tcp", addr.String()); err == nil {
		t.Fatal("servidor ainda aceita conexões após o shutdown")
	}
}

func TestServeBindError(t *testing.T) {
	var buf bytes.Buffer
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	err = Serve(context.Background(), New(ln.Addr().String(), http.NewServeMux(), testLogger(&buf)), time.Second, testLogger(&buf), nil)
	if err == nil {
		t.Fatal("bind em porta ocupada deveria falhar")
	}
}

func lastLine(b []byte) []byte {
	lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	return lines[len(lines)-1]
}

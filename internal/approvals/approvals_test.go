package approvals

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/db"
	"github.com/GabrielPSMartins/regente/migrations"
)

type recorder struct {
	mu   sync.Mutex
	es   []auditlog.Entry
	fail string // ação cuja auditoria falha
}

func (r *recorder) Record(_ context.Context, e auditlog.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e.Action == r.fail {
		return errors.New("auditoria fora")
	}
	r.es = append(r.es, e)
	return nil
}

func (r *recorder) count(action string, out auditlog.Outcome) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, e := range r.es {
		if e.Action == action && e.Outcome == out {
			n++
		}
	}
	return n
}

type rules struct {
	mu   sync.Mutex
	got  []string
	fail error
}

func (r *rules) Allow(_ context.Context, userID, agentID, tool, scope string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return "", r.fail
	}
	r.got = append(r.got, strings.Join([]string{userID, agentID, tool, scope}, "|"))
	return "r1", nil
}

type fixture struct {
	svc   *Service
	rec   *recorder
	rules *rules
	db    *db.DB
}

func setup(ctx context.Context, t *testing.T, ttl time.Duration) fixture {
	t.Helper()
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
	}
	if _, err := d.Write.ExecContext(ctx, `INSERT INTO agents (id, owner, name, model, max_turns, max_duration_s, created_at, updated_at)
		VALUES ('a1', 'u1', 'a', 'haiku', 5, 60, '', '')`); err != nil {
		t.Fatal(err)
	}
	f := fixture{rec: &recorder{}, rules: &rules{}, db: d}
	f.svc = NewService(NewSQLiteRepository(d), f.rules, ttl, f.rec, slog.New(slog.DiscardHandler))
	return f
}

func request() Request {
	scope := "go test ./..."
	return Request{OwnerID: "u1", AgentID: "a1", RunID: "run1", Tool: "Bash", Input: json.RawMessage(`{"command":"go test ./..."}`),
		Reason: "nenhuma regra libera esta ação", RememberScope: &scope}
}

type answer struct {
	st  Status
	err error
}

// ask pede em segundo plano e devolve o pedido já criado.
func (f fixture) ask(ctx context.Context, t *testing.T, r Request) (Approval, <-chan answer) {
	t.Helper()
	created, done := make(chan Approval, 1), make(chan answer, 1)
	go func() {
		st, err := f.svc.Ask(ctx, r, func(a Approval) { created <- a })
		done <- answer{st, err}
	}()
	select {
	case a := <-created:
		return a, done
	case x := <-done:
		t.Fatalf("Ask terminou sem criar: %+v", x)
	case <-time.After(5 * time.Second):
		t.Fatal("Ask não criou o pedido")
	}
	return Approval{}, nil
}

func wait(t *testing.T, ch <-chan answer) answer {
	t.Helper()
	select {
	case a := <-ch:
		return a
	case <-time.After(5 * time.Second):
		t.Fatal("Ask não voltou")
		return answer{}
	}
}

func TestDecide(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		d         Decision
		ruleErr   error
		want      Status
		wantRules int
	}{
		"aprova uma vez":           {Decision{Approve: true}, nil, Approved, 0},
		"nega":                     {Decision{}, nil, Denied, 0},
		"aprova e lembra":          {Decision{Approve: true, Remember: true}, nil, Approved, 1},
		"regra falha, vale só uma": {Decision{Approve: true, Remember: true}, errors.New("limite"), Approved, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(ctx, t, time.Minute)
			f.rules.fail = tc.ruleErr
			a, done := f.ask(ctx, t, request())
			res, err := f.svc.Decide(ctx, "u1", a.ID, tc.d)
			if err != nil || res.Approval.Status != tc.want || (res.RuleError != "") != (tc.ruleErr != nil) {
				t.Fatalf("%+v %v", res, err)
			}
			if x := wait(t, done); x.st != tc.want || x.err != nil {
				t.Fatalf("Ask: %+v", x)
			}
			if len(f.rules.got) != tc.wantRules || (tc.wantRules == 1 && f.rules.got[0] != "u1|a1|Bash|go test ./...") {
				t.Fatalf("regras: %v", f.rules.got)
			}
			if _, err := f.svc.Decide(ctx, "u1", a.ID, Decision{Approve: true}); !errors.Is(err, ErrNotPending) {
				t.Fatalf("decidir de novo: %v", err)
			}
			got, err := f.svc.Get(ctx, "u1", a.ID)
			if err != nil || got.Status != tc.want || got.DecidedAt == nil || string(got.Input) != `{"command":"go test ./..."}` {
				t.Fatalf("%+v %v", got, err)
			}
			if f.rec.count("approval.request", auditlog.Success) != 1 || f.rec.count("approval.decide", auditlog.Success) != 1 {
				t.Fatalf("auditoria: %+v", f.rec.es)
			}
		})
	}
}

func TestNotDecidedIsDenied(t *testing.T) {
	ctx := context.Background()
	t.Run("expira", func(t *testing.T) {
		f := setup(ctx, t, 30*time.Millisecond)
		a, done := f.ask(ctx, t, request())
		if x := wait(t, done); x.st != Expired || x.err != nil {
			t.Fatalf("%+v", x)
		}
		if _, err := f.svc.Decide(ctx, "u1", a.ID, Decision{Approve: true}); !errors.Is(err, ErrNotPending) {
			t.Fatalf("aprovar expirado: %v", err)
		}
		if f.rec.count("approval.expire", auditlog.Denied) != 1 {
			t.Fatalf("auditoria: %+v", f.rec.es)
		}
	})
	t.Run("prazo vencido no banco, antes do timer", func(t *testing.T) {
		f := setup(ctx, t, time.Minute)
		a, _ := f.ask(ctx, t, request())
		if err := f.svc.repo.Finish(ctx, a.ID, Approved, a.ExpiresAt); !errors.Is(err, ErrNotPending) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("execução cancelada", func(t *testing.T) {
		f := setup(ctx, t, time.Minute)
		cctx, cancel := context.WithCancel(ctx)
		a, done := f.ask(cctx, t, request())
		cancel()
		if x := wait(t, done); x.st == Approved || !errors.Is(x.err, context.Canceled) {
			t.Fatalf("%+v", x)
		}
		if got, _ := f.svc.Get(ctx, "u1", a.ID); got.Status != Cancelled {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("reinício", func(t *testing.T) {
		f := setup(ctx, t, time.Minute)
		a, _ := f.ask(ctx, t, request())
		if err := f.svc.Recover(ctx); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.svc.Get(ctx, "u1", a.ID); got.Status != Expired {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("auditoria do pedido falha", func(t *testing.T) {
		f := setup(ctx, t, time.Minute)
		f.rec.fail = "approval.request"
		if st, err := f.svc.Ask(ctx, request(), nil); st == Approved || err == nil {
			t.Fatalf("%s %v", st, err)
		}
	})
	t.Run("auditoria da decisão falha", func(t *testing.T) {
		f := setup(ctx, t, time.Minute)
		f.rec.fail = "approval.decide"
		a, done := f.ask(ctx, t, request())
		if _, err := f.svc.Decide(ctx, "u1", a.ID, Decision{Approve: true, Remember: true}); err == nil {
			t.Fatal("decidiu sem auditoria")
		}
		if x := wait(t, done); x.st != Denied || len(f.rules.got) != 0 {
			t.Fatalf("%+v regras=%v", x, f.rules.got)
		}
	})
}

func TestRequestLimits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := setup(ctx, t, time.Minute)
	big, bad, noTool := request(), request(), request()
	big.Input = json.RawMessage(`"` + strings.Repeat("a", MaxInput) + `"`)
	bad.Input = json.RawMessage(`{`)
	noTool.Tool = ""
	for _, r := range []Request{big, bad, noTool, {}} {
		if st, err := f.svc.Ask(ctx, r, nil); st != Denied || !errors.Is(err, ErrBadRequest) {
			t.Fatalf("%s %v", st, err)
		}
	}
	for range MaxPending {
		f.ask(ctx, t, request())
	}
	if st, err := f.svc.Ask(ctx, request(), nil); st != Denied || !errors.Is(err, ErrTooManyPending) {
		t.Fatalf("%s %v", st, err)
	}
	if n := len(f.svc.waiters); n > MaxPending {
		t.Fatalf("%d esperas para %d pedidos", n, MaxPending)
	}
}

// Um pedido vencido que não pôde ser encerrado (banco fora na hora) não ocupa
// vaga nem aparece como pendente.
func TestStalePendingIsIgnored(t *testing.T) {
	ctx := context.Background()
	f := setup(ctx, t, time.Minute)
	old := time.Now().Add(-time.Hour)
	for range MaxPending {
		if err := f.svc.repo.Insert(ctx, Approval{ID: newID(), OwnerID: "u1", AgentID: "a1", Tool: "Bash", Input: json.RawMessage(`{}`),
			CreatedAt: old, ExpiresAt: old.Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := f.ask(ctx, t, request())
	if l, err := f.svc.List(ctx, "u1", true); err != nil || len(l) != 1 || l[0].ID != a.ID {
		t.Fatalf("%+v %v", l, err)
	}
}

// Decidir, expirar e cancelar ao mesmo tempo: só um vence, e a execução só
// roda se o banco disser aprovado.
func TestConcurrentOutcomes(t *testing.T) {
	f := setup(context.Background(), t, 40*time.Millisecond)
	var wg sync.WaitGroup
	for i := range MaxPending {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a, done := f.ask(ctx, t, request())
			time.Sleep(time.Duration(30+i) * time.Millisecond)
			var ok sync.Map
			var inner sync.WaitGroup
			for j := range 3 {
				inner.Add(1)
				go func() {
					defer inner.Done()
					if _, err := f.svc.Decide(context.Background(), "u1", a.ID, Decision{Approve: true}); err == nil {
						ok.Store(j, true)
					}
				}()
			}
			if i%4 == 0 {
				cancel()
			}
			inner.Wait()
			x := <-done
			wins := 0
			ok.Range(func(any, any) bool { wins++; return true })
			got, err := f.svc.Get(context.Background(), "u1", a.ID)
			if err != nil || wins > 1 || (x.st == Approved) && (got.Status != Approved || wins != 1) {
				t.Errorf("Ask=%+v banco=%s vitórias=%d err=%v", x, got.Status, wins, err)
			}
			if i%4 != 0 && got.Status == Approved && x.st != Approved {
				t.Errorf("aprovado no banco, mas Ask=%+v", x)
			}
		}()
	}
	wg.Wait()
}

func TestHTTP(t *testing.T) {
	ctx := context.Background()
	f := setup(ctx, t, time.Minute)
	type key struct{}
	who := func(ctx context.Context) (string, bool) { u, _ := ctx.Value(key{}).(string); return u, u != "" }
	mux := http.NewServeMux()
	NewHandler(f.svc, who, slog.New(slog.DiscardHandler)).Register(mux, func(h http.Handler) http.Handler { return h })
	call := func(user, method, path, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(context.WithValue(ctx, key{}, user), method, "/api/approvals"+path, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s %s %s: %d (queria %d) %s", method, path, body, w.Code, want, w.Body)
		}
		return w.Body.String()
	}
	a, done := f.ask(ctx, t, request())
	once := request()
	once.RememberScope = nil
	b, doneB := f.ask(ctx, t, once)

	call("", "GET", "", "", 401)
	call("", "POST", "/"+a.ID+"/decide", `{"decision":"approve"}`, 401)
	call("u2", "GET", "/"+a.ID, "", 404)
	call("u2", "POST", "/"+a.ID+"/decide", `{"decision":"approve"}`, 404)
	if s := call("u2", "GET", "", "", 200); !strings.Contains(s, `"approvals":[]`) {
		t.Fatalf("lista alheia: %s", s)
	}
	if f.rec.count("approval.decide", auditlog.Denied) != 1 {
		t.Fatalf("tentativa alheia não auditada: %+v", f.rec.es)
	}
	if s := call("u1", "GET", "?status=pending", "", 200); strings.Count(s, `"id"`) != 2 || strings.Contains(s, "command") {
		t.Fatalf("pendentes: %s", s)
	}
	if s := call("u1", "GET", "/"+a.ID, "", 200); !strings.Contains(s, `"command":"go test ./..."`) || !strings.Contains(s, `"remember_scope":"go test ./..."`) {
		t.Fatalf("detalhe: %s", s)
	}
	call("u1", "GET", "?status=x", "", 400)
	call("u1", "GET", "/nada", "", 404)
	call("u1", "POST", "/nada/decide", `{"decision":"deny"}`, 404)
	for _, body := range []string{`{}`, `{"decision":"sim"}`, `{"decision":"deny","remember":true}`, `{"decision":"approve","x":1}`, `{`} {
		call("u1", "POST", "/"+a.ID+"/decide", body, 400)
	}
	call("u1", "POST", "/"+b.ID+"/decide", `{"decision":"approve","remember":true}`, 400) // não pode virar regra
	if s := call("u1", "POST", "/"+a.ID+"/decide", `{"decision":"approve","remember":true}`, 200); !strings.Contains(s, `"rule_id":"r1"`) {
		t.Fatalf("decidir: %s", s)
	}
	call("u1", "POST", "/"+a.ID+"/decide", `{"decision":"deny"}`, 409)
	call("u1", "POST", "/"+b.ID+"/decide", `{"decision":"deny"}`, 200)
	if x, y := wait(t, done), wait(t, doneB); x.st != Approved || y.st != Denied {
		t.Fatalf("%+v %+v", x, y)
	}
	if s := call("u1", "GET", "?status=pending", "", 200); !strings.Contains(s, `"approvals":[]`) {
		t.Fatalf("ainda pendentes: %s", s)
	}
	if s := call("u1", "GET", "", "", 200); strings.Count(s, `"id"`) != 2 {
		t.Fatalf("histórico: %s", s)
	}
}

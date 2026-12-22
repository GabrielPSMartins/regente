package budget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/db"
	"github.com/GabrielPSMartins/regente/migrations"
)

type recorder struct{ es []auditlog.Entry }

func (r *recorder) Record(_ context.Context, e auditlog.Entry) error {
	r.es = append(r.es, e)
	return nil
}

func (r *recorder) last() auditlog.Entry { return r.es[len(r.es)-1] }

type owners map[string]string

func (o owners) OwnerOf(_ context.Context, id string) (string, error) {
	if u, ok := o[id]; ok {
		return u, nil
	}
	return "", ErrAgentNotFound
}

type fixture struct {
	svc *Service
	db  *db.DB
	rec *recorder
	now time.Time
	n   int
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, db.Options{Path: filepath.Join(t.TempDir(), "r.db"), Migrations: migrations.FS})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, q := range []string{
		`INSERT INTO users (id, username, password_hash, role, totp_nonce, totp_secret, created_at, updated_at)
			VALUES ('u1', 'u1', 'x', 'member', zeroblob(12), x'00', '', ''), ('u2', 'u2', 'x', 'member', zeroblob(12), x'00', '', '')`,
		`INSERT INTO agents (id, owner, name, model, max_turns, max_duration_s, created_at, updated_at)
			VALUES ('a1', 'u1', 'a', 'haiku', 5, 60, '', ''), ('a2', 'u1', 'b', 'haiku', 5, 60, '', ''), ('b1', 'u2', 'a', 'haiku', 5, 60, '', '')`,
	} {
		if _, err := d.Write.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	f := &fixture{db: d, rec: &recorder{}, now: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)}
	f.svc = NewService(NewSQLiteRepository(d), owners{"a1": "u1", "a2": "u1", "b1": "u2"}, f.rec, 0.9, slog.New(slog.DiscardHandler))
	f.svc.now = func() time.Time { return f.now }
	return f
}

func (f *fixture) spend(t *testing.T, owner, agent string, usd float64, at time.Time) {
	t.Helper()
	f.n++
	r := Record{RunID: fmt.Sprintf("r%d", f.n), Owner: owner, AgentID: agent, Status: "completed", CostUSD: usd, FinishedAt: at}
	if usd > 0 {
		r.Usage = Usage{InputTokens: 10, OutputTokens: 5}
	}
	if err := f.svc.RecordUsage(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

func TestDomainRules(t *testing.T) {
	for _, tc := range []struct {
		spent, limit float64
		want         bool
	}{{0, 1, false}, {0.99, 1, false}, {1, 1, true}, {2, 1, true}, {0, 0, true}} {
		if got := exceeded(tc.spent, tc.limit); got != tc.want {
			t.Errorf("exceeded(%v, %v) = %v", tc.spent, tc.limit, got)
		}
	}
	for v, want := range map[float64]bool{0: true, 5.5: true, MaxMonthlyUSD: true, -0.01: false, MaxMonthlyUSD + 1: false, math.Inf(1): false} {
		if validLimit(v) != want {
			t.Errorf("validLimit(%v) != %v", v, want)
		}
	}
	if validLimit(math.NaN()) {
		t.Error("NaN aceito")
	}
	now := time.Unix(1000, 0)
	for name, tc := range map[string]struct {
		w    Window
		want bool
	}{
		"abaixo":           {Window{0.89, now.Add(time.Hour)}, false},
		"no limite":        {Window{0.9, now.Add(time.Hour)}, true},
		"já renovou":       {Window{1, now}, false},
		"sem renovação":    {Window{1, time.Time{}}, false},
		"nunca observada":  {Window{}, false},
		"acima, a renovar": {Window{1.2, now.Add(time.Second)}, true},
	} {
		if got := tc.w.blocks(0.9, now); got != tc.want {
			t.Errorf("%s: blocks = %v", name, got)
		}
	}
	// Virada do ano, com fuso local diferente de UTC: 31/12 22h em UTC-3 já é janeiro.
	from, to := monthRange(time.Date(2026, 12, 31, 22, 0, 0, 0, time.FixedZone("BRT", -3*3600)))
	if from.Format(time.DateOnly) != "2027-01-01" || to.Format(time.DateOnly) != "2027-02-01" {
		t.Errorf("monthRange: %v %v", from, to)
	}
}

func TestLimitsBlockStart(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	check := func(owner, agent string, want error) {
		t.Helper()
		if err := f.svc.CheckStart(ctx, owner, agent); !errors.Is(err, want) {
			t.Fatalf("CheckStart(%s, %s) = %v, queria %v", owner, agent, err, want)
		}
	}
	f.spend(t, "u1", "a1", 50, f.now)
	check("u1", "a1", nil) // sem limite cadastrado não bloqueia

	// Limite por agente só afeta aquele agente.
	if err := f.svc.SetLimit(ctx, "u1", "a1", 40); err != nil {
		t.Fatal(err)
	}
	check("u1", "a1", ErrExceeded)
	check("u1", "a2", nil)

	// Trocar o limite libera; o total da pessoa soma todos os agentes dela.
	if err := f.svc.SetLimit(ctx, "u1", "a1", 60); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetLimit(ctx, "u1", "", 55); err != nil {
		t.Fatal(err)
	}
	check("u1", "a1", nil)
	f.spend(t, "u2", "b1", 100, f.now) // gasto de outra pessoa não conta
	check("u1", "a1", nil)
	f.spend(t, "u1", "a2", 5, f.now)
	check("u1", "a1", ErrExceeded)
	check("u1", "a2", ErrExceeded)
	check("u2", "b1", nil)

	st, err := f.svc.Limits(ctx, "u1")
	if err != nil || len(st) != 2 || st[0].AgentID != "" || st[0].SpentUSD != 55 || !st[0].Exceeded || st[1].SpentUSD != 50 || st[1].Exceeded {
		t.Fatalf("Limits: %+v %v", st, err)
	}

	// Apagar o agente remove o limite dele, mas não o consumo.
	if _, err := f.db.Write.ExecContext(ctx, `DELETE FROM agents WHERE id = 'a2'`); err != nil {
		t.Fatal(err)
	}
	check("u1", "a1", ErrExceeded)

	// Mês novo zera a conta.
	f.now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	check("u1", "a1", nil)

	if err := f.svc.DeleteLimit(ctx, "u1", ""); err != nil || f.rec.last().Action != "budget.delete" {
		t.Fatalf("DeleteLimit: %v", err)
	}
	if err := f.svc.DeleteLimit(ctx, "u1", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("apagar de novo: %v", err)
	}
}

func TestStartFailsClosedOnReadError(t *testing.T) {
	f := setup(t)
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.CheckStart(context.Background(), "u1", "a1"); err == nil {
		t.Fatal("erro no banco liberou a execução")
	}
}

func TestSubscriptionWindowIsPerOwner(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.svc.ObserveWindows("u1", Window{Used: 0.5, ResetsAt: f.now.Add(time.Hour)}, Window{Used: 0.95, ResetsAt: f.now.Add(48 * time.Hour)})
	if err := f.svc.CheckStart(ctx, "u1", "a1"); !errors.Is(err, ErrWindowExhausted) {
		t.Fatalf("janela de 7 dias cheia: %v", err)
	}
	f.svc.ObserveWindows("u1", Window{Used: 0.1, ResetsAt: f.now.Add(time.Hour)}, Window{}) // evento sem a janela de 7 dias
	if err := f.svc.CheckStart(ctx, "u1", "a1"); !errors.Is(err, ErrWindowExhausted) {
		t.Fatalf("leitura incompleta liberou: %v", err)
	}
	if err := f.svc.CheckStart(ctx, "u2", "b1"); err != nil {
		t.Fatalf("a assinatura de u1 afetou u2: %v", err)
	}
	f.now = f.now.Add(48 * time.Hour)
	if err := f.svc.CheckStart(ctx, "u1", "a1"); err != nil {
		t.Fatalf("depois de renovar: %v", err)
	}
}

func TestReport(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	dec := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.spend(t, "u1", "a1", 1, dec.Add(-time.Nanosecond)) // novembro
	f.spend(t, "u1", "a1", 2, dec)
	f.spend(t, "u1", "a2", 3, dec.AddDate(0, 1, 0).Add(-time.Nanosecond))
	f.spend(t, "u1", "a2", 0, f.now)                  // cancelada sem consumo informado
	f.spend(t, "u1", "a1", 4, dec.AddDate(0, 1, 0))   // janeiro
	f.spend(t, "u2", "b1", 9, dec.Add(2*time.Minute)) // outra pessoa

	r, err := f.svc.Report(ctx, "u1", "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Month != "2026-12" || r.Total.CostUSD != 5 || r.Total.Runs != 3 || r.Total.UnmeteredRuns != 1 ||
		r.Total.OutputTokens != 10 || len(r.Agents) != 2 || r.Agents[0].AgentID != "a2" || r.Windows != nil {
		t.Fatalf("relatório: %+v", r)
	}
	if r, _ := f.svc.Report(ctx, "u1", "2026-11"); r.Total.CostUSD != 1 {
		t.Fatalf("novembro: %+v", r)
	}
	if _, err := f.svc.Report(ctx, "u1", "12/2026"); !errors.Is(err, ErrInvalidMonth) {
		t.Fatalf("mês inválido: %v", err)
	}
}

func TestHTTP(t *testing.T) {
	f := setup(t)
	type key struct{}
	who := func(ctx context.Context) (string, bool) { u, _ := ctx.Value(key{}).(string); return u, u != "" }
	mux := http.NewServeMux()
	NewHandler(f.svc, who, slog.New(slog.DiscardHandler)).Register(mux, func(h http.Handler) http.Handler { return h })
	call := func(user, method, path, body string, want int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		ctx := context.WithValue(context.Background(), key{}, user)
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body)))
		if rec.Code != want {
			t.Fatalf("%s %s %s: %d (queria %d) %s", method, path, body, rec.Code, want, rec.Body)
		}
		return rec.Body.String()
	}
	for _, r := range [][2]string{{"GET", "/api/usage"}, {"GET", "/api/budgets"}, {"PUT", "/api/budgets"}, {"DELETE", "/api/budgets"}} {
		call("", r[0], r[1], "", 401)
	}
	call("u1", "PUT", "/api/budgets", `{"monthly_usd":10}`, 204)
	call("u1", "PUT", "/api/budgets", `{"agent_id":"a1","monthly_usd":0}`, 204)
	call("u1", "PUT", "/api/budgets", `{}`, 400)
	call("u1", "PUT", "/api/budgets", `{"monthly_usd":-1}`, 400)
	call("u1", "PUT", "/api/budgets", `{"monthly_usd":1,"owner":"u2"}`, 400)
	// Agente alheio e inexistente respondem igual, e a tentativa é auditada.
	alheio := call("u1", "PUT", "/api/budgets", `{"agent_id":"b1","monthly_usd":1}`, 404)
	if e := f.rec.last(); e.Action != "budget.set" || e.Outcome != auditlog.Denied {
		t.Fatalf("auditoria: %+v", e)
	}
	if nada := call("u1", "PUT", "/api/budgets", `{"agent_id":"zz","monthly_usd":1}`, 404); nada != alheio {
		t.Fatalf("resposta revela agente alheio: %q %q", alheio, nada)
	}

	var got struct{ Budgets []Status }
	if err := json.Unmarshal([]byte(call("u1", "GET", "/api/budgets", "", 200)), &got); err != nil || len(got.Budgets) != 2 || !got.Budgets[1].Exceeded {
		t.Fatalf("listar: %+v %v", got, err)
	}
	if b := call("u2", "GET", "/api/budgets", "", 200); !strings.Contains(b, `"budgets":[]`) {
		t.Fatalf("u2 vê limites de u1: %s", b)
	}
	call("u2", "DELETE", "/api/budgets", "", 404) // não apaga o de u1
	call("u1", "DELETE", "/api/budgets?agent_id=a1", "", 204)
	call("u1", "GET", "/api/usage?month=x", "", 400)
	if b := call("u1", "GET", "/api/usage?month=2026-12", "", 200); !strings.Contains(b, `"agents":[]`) {
		t.Fatalf("uso vazio: %s", b)
	}
}

// TestMigrationKeepsOldUsage: o consumo gravado em runs antes da ADR-018
// entra em usage_records (as execuções sem fim não).
func TestMigrationKeepsOldUsage(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO conversations (id, owner, agent_id, created_at, updated_at) VALUES ('c1', 'u1', 'a1', '', '')`,
		`INSERT INTO runs (id, conversation_id, agent_id, owner, status, cost_usd, started_at, finished_at)
			VALUES ('old', 'c1', 'a1', 'u1', 'completed', 7, '', '2026-12-02T00:00:00.000000000Z'), ('open', 'c1', 'a1', 'u1', 'running', 0, '', '')`,
	} {
		if _, err := f.db.Write.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := migrations.FS.ReadFile("00008_budget.sql")
	if err != nil {
		t.Fatal(err)
	}
	stmt := regexp.MustCompile(`(?s)INSERT INTO usage_records.*?;`).FindString(string(raw))
	if _, err := f.db.Write.ExecContext(ctx, stmt); err != nil {
		t.Fatal(err)
	}
	r, err := f.svc.Report(ctx, "u1", "")
	if err != nil || r.Total.Runs != 1 || r.Total.CostUSD != 7 {
		t.Fatalf("histórico: %+v %v", r, err)
	}
}

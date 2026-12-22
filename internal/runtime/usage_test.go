package runtime_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/eventbus"
	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/runtime"
	"github.com/GabrielPSMartins/regente/internal/runtime/fake"
)

// gate é um runtime.UsageGate de teste.
type gate struct {
	mu        sync.Mutex
	deny      error
	recordErr error
	records   []runtime.UsageRecord
	limits    map[string]runtime.RateLimit
}

func (g *gate) CheckStart(context.Context, string, string) error { return g.deny }

func (g *gate) RecordUsage(_ context.Context, u runtime.UsageRecord) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.records = append(g.records, u)
	return g.recordErr
}

func (g *gate) ObserveRateLimit(owner string, rl runtime.RateLimit) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.limits == nil {
		g.limits = map[string]runtime.RateLimit{}
	}
	g.limits[owner] = rl
}

func TestUsageGate(t *testing.T) {
	g := &gate{}
	rec := &recorder{}
	root := filepath.Join(t.TempDir(), "ws")
	bus := eventbus.New[runtime.Event](64)
	svc := runtime.NewService(runtime.Config{WorkspaceRoot: root},
		agentsStub{"a1": {ID: "a1", Owner: "gabriel", Model: "haiku", MaxDuration: time.Minute}},
		runtime.LocalRunner{UserID: "gabriel", Executor: fake.Executor{}}, g, runtime.Permissions{}, bus, rec, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	ctx := context.Background()
	req := runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: "oi", Topic: "t"}

	for _, deny := range []error{runtime.ErrOverBudget, runtime.ErrUsageWindow, errors.New("banco fora")} {
		g.deny = deny
		if _, err := svc.Start(ctx, req); !errors.Is(err, deny) {
			t.Fatalf("queria %v: %v", deny, err)
		}
		want := auditlog.Denied
		if !errors.Is(deny, runtime.ErrOverBudget) && !errors.Is(deny, runtime.ErrUsageWindow) {
			want = auditlog.Failure
		}
		if es := rec.find("run.start"); es[len(es)-1].Outcome != want {
			t.Fatalf("%v auditado como %v", deny, es[len(es)-1].Outcome)
		}
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("execução negada criou workspace: %v", err)
	}

	// Falha ao registrar não trava nem muda o resultado; o consumo já está
	// registrado quando o run_finished sai.
	g.deny, g.recordErr = nil, errors.New("disco cheio")
	sub, err := bus.Subscribe("t")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	run, err := svc.Start(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	for ev := range sub.C {
		if ev.Kind == runtime.KindRunFinished {
			break
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.records) != 1 || g.records[0].RunID != run.ID || g.records[0].OwnerID != "gabriel" || g.records[0].AgentID != "a1" ||
		g.records[0].Result.Usage.InputTokens == 0 || g.records[0].FinishedAt.IsZero() {
		t.Fatalf("consumo: %+v", g.records)
	}
	if g.limits["gabriel"].Status != "allowed" {
		t.Fatalf("rate limit não observado: %+v", g.limits)
	}
	if run.Result().Status != runtime.StatusCompleted {
		t.Fatalf("resultado: %+v", run.Result())
	}
}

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

type agentsStub map[string]runtime.AgentInfo

func (a agentsStub) AgentForRun(_ context.Context, id string) (runtime.AgentInfo, error) {
	ag, ok := a[id]
	if !ok {
		return runtime.AgentInfo{}, runtime.ErrAgentNotFound
	}
	return ag, nil
}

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

func (r *recorder) find(action string) []auditlog.Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []auditlog.Entry
	for _, e := range r.es {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

type fixture struct {
	svc   *runtime.Service
	bus   *eventbus.Bus[runtime.Event]
	audit *recorder
	root  string
}

func setup(t *testing.T, exec runtime.AgentExecutor, maxPerUser int) *fixture {
	t.Helper()
	ags := agentsStub{
		"a1": {ID: "a1", Owner: "gabriel", Model: "haiku", MaxTurns: 5, MaxDuration: time.Minute},
		"a2": {ID: "a2", Owner: "amigo", Model: "haiku", MaxTurns: 5, MaxDuration: time.Minute},
		"a3": {ID: "a3", Owner: "gabriel", Model: "haiku", MaxTurns: 5, MaxDuration: 100 * time.Millisecond},
	}
	f := &fixture{bus: eventbus.New[runtime.Event](1024), audit: &recorder{}, root: filepath.Join(t.TempDir(), "ws")}
	f.svc = runtime.NewService(runtime.Config{MaxConcurrentPerUser: maxPerUser, WorkspaceRoot: f.root},
		ags, runtime.LocalRunner{UserID: "gabriel", Executor: exec}, &gate{}, runtime.Permissions{}, f.bus, f.audit, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = f.svc.Close(context.Background()) })
	return f
}

// collect assina o tópico extra e devolve os eventos até o run_finished.
func collect(t *testing.T, f *fixture, req runtime.StartRequest) (*runtime.Run, []runtime.Event) {
	t.Helper()
	req.Topic = "conversation:test-" + req.AgentID
	sub, err := f.bus.Subscribe(req.Topic)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	run, err := f.svc.Start(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	var evs []runtime.Event
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-sub.C:
			evs = append(evs, ev)
			if ev.Kind == runtime.KindRunFinished {
				return run, evs
			}
		case <-timeout:
			t.Fatalf("sem run_finished; eventos: %+v", evs)
		}
	}
}

func TestRunLifecycle(t *testing.T) {
	f := setup(t, fake.Executor{}, 2)
	run, evs := collect(t, f, runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: "oi"})
	for i, ev := range evs {
		if ev.Seq != i+1 || ev.RunID != run.ID || ev.Time.IsZero() {
			t.Fatalf("evento %d mal carimbado: %+v", i, ev)
		}
	}
	last := evs[len(evs)-1].Finished
	if last.Status != runtime.StatusCompleted || last.Result != "eco: oi" || last.SessionID == "" {
		t.Fatalf("fim: %+v", last)
	}
	if run.Result().SessionID != last.SessionID {
		t.Fatal("Result difere do evento final")
	}
	if fi, err := os.Stat(filepath.Join(f.root, "a1")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("workspace: %v %v", fi, err)
	}
	if len(f.audit.find("run.start")) != 1 || f.audit.find("run.finish")[0].Details["status"] != "completed" {
		t.Fatalf("auditoria: %+v", f.audit.es)
	}

	// Retomada mantém a sessão.
	_, evs = collect(t, f, runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: "e agora?", ResumeSessionID: last.SessionID, ResumeExecutor: "fake"})
	if fin := evs[len(evs)-1].Finished; fin.SessionID != last.SessionID {
		t.Fatalf("retomada trocou a sessão: %s", fin.SessionID)
	}

	// Sessão aberta por outro executor não é retomada.
	_, evs = collect(t, f, runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: "oi", ResumeSessionID: "de-outro", ResumeExecutor: "claudecli"})
	if fin := evs[len(evs)-1].Finished; fin.SessionID == "de-outro" || fin.Result != "eco: oi" {
		t.Fatalf("retomou sessão de outro executor: %+v", fin)
	}
	if f.svc.AgentBusy("a2") {
		t.Fatal("a2 nunca executou")
	}
}

func TestOwnershipAndRunnerRule(t *testing.T) {
	f := setup(t, fake.Executor{}, 2)
	ctx := context.Background()
	cases := []struct {
		req  runtime.StartRequest
		want error
	}{
		{runtime.StartRequest{UserID: "amigo", AgentID: "a1", Prompt: "x"}, runtime.ErrForbidden},
		// Regra 1: o agente do amigo não roda na assinatura do Gabriel.
		{runtime.StartRequest{UserID: "amigo", AgentID: "a2", Prompt: "x"}, runtime.ErrNoRunner},
		{runtime.StartRequest{UserID: "gabriel", AgentID: "nada", Prompt: "x"}, runtime.ErrAgentNotFound},
		{runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: ""}, runtime.ErrBadPrompt},
		{runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: "\xff"}, runtime.ErrBadPrompt},
	}
	for _, c := range cases {
		if _, err := f.svc.Start(ctx, c.req); !errors.Is(err, c.want) {
			t.Errorf("%+v: %v, queria %v", c.req, err, c.want)
		}
	}
	denied := 0
	for _, e := range f.audit.find("run.start") {
		if e.Outcome == auditlog.Denied {
			denied++
		}
	}
	if denied != 2 {
		t.Fatalf("negações auditadas: %d", denied)
	}
}

func TestRunnerDisabledWhenUnset(t *testing.T) {
	svc := runtime.NewService(runtime.Config{WorkspaceRoot: t.TempDir()},
		agentsStub{"a1": {ID: "a1", Owner: "gabriel", MaxDuration: time.Minute}}, runtime.LocalRunner{Executor: fake.Executor{}},
		&gate{}, runtime.Permissions{}, eventbus.New[runtime.Event](8), &recorder{}, slog.New(slog.DiscardHandler))
	if _, err := svc.Start(context.Background(), runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: "x"}); !errors.Is(err, runtime.ErrNoRunner) {
		t.Fatalf("sem usuário no LocalRunner deveria negar: %v", err)
	}
}

func TestCancelTimeoutAndLimits(t *testing.T) {
	f := setup(t, fake.Executor{Delay: 20 * time.Millisecond, ChunkSize: 1}, 1)
	ctx := context.Background()
	sub, err := f.bus.Subscribe("conversation:cancel")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	run, err := f.svc.Start(ctx, runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: "uma resposta longa o bastante", Topic: "conversation:cancel"})
	if err != nil {
		t.Fatal(err)
	}
	for ev := range sub.C { // espera o primeiro pedaço de texto antes de cancelar
		if ev.Kind == runtime.KindTextDelta {
			break
		}
	}
	if _, err := f.svc.Start(ctx, runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: "outra"}); !errors.Is(err, runtime.ErrTooManyRuns) {
		t.Fatalf("limite simultâneo: %v", err)
	}
	if err := f.svc.Cancel(ctx, "amigo", run.ID); !errors.Is(err, runtime.ErrForbidden) {
		t.Fatalf("cancelar execução alheia: %v", err)
	}
	if err := f.svc.Cancel(ctx, "gabriel", run.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-run.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("cancelamento não terminou a execução")
	}
	if res := run.Result(); res.Status != runtime.StatusCancelled || !res.Partial || res.Result == "" || res.Model != "haiku" {
		t.Fatalf("cancelada deveria guardar texto parcial e modelo: %+v", res)
	}
	if _, err := f.svc.Get("gabriel", run.ID); !errors.Is(err, runtime.ErrRunNotFound) {
		t.Fatal("execução terminada continua ativa")
	}

	// Vaga liberada; a3 tem duração máxima de 100 ms.
	run, err = f.svc.Start(ctx, runtime.StartRequest{UserID: "gabriel", AgentID: "a3", Prompt: "resposta bem longa que não cabe em cem milissegundos"})
	if err != nil {
		t.Fatal(err)
	}
	<-run.Done()
	if st := run.Result().Status; st != runtime.StatusTimeout {
		t.Fatalf("status após estourar a duração: %s", st)
	}
}

func TestPanicIsIsolated(t *testing.T) {
	f := setup(t, fake.Executor{}, 2)
	_, evs := collect(t, f, runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: fake.CmdPanic})
	if fin := evs[len(evs)-1].Finished; fin.Status != runtime.StatusFailed || fin.Error == "" {
		t.Fatalf("panic deveria virar failed: %+v", fin)
	}
}

func TestCloseCancelsRuns(t *testing.T) {
	f := setup(t, fake.Executor{Delay: 50 * time.Millisecond, ChunkSize: 1}, 2)
	run, err := f.svc.Start(context.Background(), runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: "longa longa longa"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := f.svc.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if run.Result().Status != runtime.StatusCancelled {
		t.Fatalf("status: %s", run.Result().Status)
	}
	if _, err := f.svc.Start(context.Background(), runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: "x"}); !errors.Is(err, runtime.ErrShuttingDown) {
		t.Fatalf("Start depois do Close: %v", err)
	}
}

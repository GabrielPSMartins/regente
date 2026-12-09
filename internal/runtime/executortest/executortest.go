// Package executortest verifica o contrato de runtime.AgentExecutor. Todo
// adapter (fake, claudecli, anthropicapi) roda a mesma bateria: o fake no
// CI, o claudecli só com a build tag integration (consome assinatura).
package executortest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/runtime"
)

// Prompts usados pela bateria. Adapters reais devem tratá-los como texto comum.
type Prompts struct {
	Short string // resposta curta
	Slow  string // demora o suficiente para ser cancelada no meio
}

// Recorder guarda os eventos emitidos.
type Recorder struct {
	mu     sync.Mutex
	Events []runtime.Event
}

// Emit é o runtime.Emit do Recorder.
func (r *Recorder) Emit(ev runtime.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Events = append(r.Events, ev)
}

// Snapshot copia os eventos até agora.
func (r *Recorder) Snapshot() []runtime.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]runtime.Event(nil), r.Events...)
}

// Run executa a bateria de contrato.
func Run(t *testing.T, newExec func(t *testing.T) runtime.AgentExecutor, spec runtime.RunSpec, p Prompts, timeout time.Duration) {
	t.Helper()

	t.Run("completa", func(t *testing.T) {
		ex := newExec(t)
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		rec := &Recorder{}
		s := spec
		s.Prompt = p.Short
		res := ex.Execute(ctx, s, rec.Emit)
		evs := rec.Snapshot()
		if res.Status != runtime.StatusCompleted {
			t.Fatalf("status %s (%s)", res.Status, res.Error)
		}
		checkShape(t, evs)
		if res.SessionID == "" || res.SessionID != evs[0].Started.SessionID {
			t.Fatalf("session_id do fim (%q) difere do início", res.SessionID)
		}
		if res.Result == "" || textOf(evs) == "" {
			t.Fatal("sem texto")
		}
	})

	t.Run("retoma", func(t *testing.T) {
		ex := newExec(t)
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		s := spec
		s.Prompt = p.Short
		first := ex.Execute(ctx, s, (&Recorder{}).Emit)
		s.ResumeSessionID = first.SessionID
		rec := &Recorder{}
		second := ex.Execute(ctx, s, rec.Emit)
		if second.Status != runtime.StatusCompleted || second.SessionID != first.SessionID {
			t.Fatalf("retomada: status %s, sessão %q (queria %q)", second.Status, second.SessionID, first.SessionID)
		}
		checkShape(t, rec.Snapshot())
	})

	t.Run("cancela", func(t *testing.T) {
		ex := newExec(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		rec := &Recorder{}
		s := spec
		s.Prompt = p.Slow
		done := make(chan runtime.RunFinished, 1)
		go func() { done <- ex.Execute(ctx, s, rec.Emit) }()

		deadline := time.After(timeout)
		for len(rec.Snapshot()) < 2 { // espera começar a transmitir
			select {
			case <-deadline:
				t.Fatal("não começou a transmitir")
			case <-time.After(5 * time.Millisecond):
			}
		}
		cancel()
		select {
		case res := <-done:
			if res.Status != runtime.StatusCancelled {
				t.Fatalf("status após cancelar: %s", res.Status)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Execute não retornou 10 s depois do cancelamento")
		}
		n := len(rec.Snapshot())
		time.Sleep(50 * time.Millisecond)
		if len(rec.Snapshot()) != n {
			t.Fatal("emitiu eventos depois de retornar")
		}
	})
}

func checkShape(t *testing.T, evs []runtime.Event) {
	t.Helper()
	if len(evs) == 0 || evs[0].Kind != runtime.KindRunStarted || evs[0].Started == nil {
		t.Fatalf("primeiro evento deveria ser run_started: %+v", evs)
	}
	for i, ev := range evs {
		if ev.Kind == runtime.KindRunFinished {
			t.Fatalf("evento %d: o executor não deve emitir run_finished", i)
		}
		if ev.Kind == runtime.KindRunStarted && i > 0 {
			t.Fatalf("run_started repetido no evento %d", i)
		}
	}
}

func textOf(evs []runtime.Event) string {
	s := ""
	for _, ev := range evs {
		if ev.Kind == runtime.KindTextDelta {
			s += ev.Text
		}
	}
	return s
}

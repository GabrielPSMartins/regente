package fake

import (
	"context"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/runtime"
	"github.com/GabrielPSMartins/regente/internal/runtime/executortest"
)

func TestContract(t *testing.T) {
	executortest.Run(t, func(*testing.T) runtime.AgentExecutor { return Executor{Delay: time.Millisecond} },
		runtime.RunSpec{RunID: "r1", Model: "haiku"},
		executortest.Prompts{Short: "oi", Slow: CmdSlow + " uma resposta comprida o bastante para ser cancelada no meio do caminho"},
		5*time.Second)
}

func TestDeterministicAndSpecialPrompts(t *testing.T) {
	ctx := context.Background()
	rec := &executortest.Recorder{}
	res := Executor{}.Execute(ctx, runtime.RunSpec{RunID: "r1", Prompt: "olá, mundo"}, rec.Emit)
	if res.Result != "eco: olá, mundo" || res.SessionID != sessionFor("r1") {
		t.Fatalf("resultado: %+v", res)
	}
	text := ""
	for _, ev := range rec.Events {
		text += ev.Text
	}
	if text != res.Result {
		t.Fatalf("deltas %q != resultado %q", text, res.Result)
	}

	if res := (Executor{}).Execute(ctx, runtime.RunSpec{Prompt: CmdFail}, (&executortest.Recorder{}).Emit); res.Status != runtime.StatusFailed {
		t.Fatalf("/fail: %s", res.Status)
	}
	rec = &executortest.Recorder{}
	Executor{}.Execute(ctx, runtime.RunSpec{Prompt: CmdTool}, rec.Emit)
	kinds := map[runtime.Kind]bool{}
	for _, ev := range rec.Events {
		kinds[ev.Kind] = true
	}
	if !kinds[runtime.KindPermissionDenied] || !kinds[runtime.KindToolCallFinished] {
		t.Fatalf("/tool: %v", kinds)
	}
}

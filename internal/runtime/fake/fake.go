package fake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/GabrielPSMartins/regente/internal/runtime"
)

// Comandos especiais no prompt, para testes e para o front simular casos
// difíceis sem gastar assinatura.
const (
	CmdFail  = "/fail"  // termina com StatusFailed
	CmdSlow  = "/slow"  // demora (útil para testar cancelamento)
	CmdTool  = "/tool"  // "/tool Bash {...}" pede autorização de verdade e finge executar; sozinho, simula uma negação
	CmdPanic = "/panic" // entra em panic (o serviço deve isolar)
)

// Executor responde "eco: <prompt>" em pedaços, de forma determinística.
type Executor struct {
	// Delay entre pedaços de texto. Zero = sem espera.
	Delay time.Duration
	// ChunkSize em runes. Zero = 8.
	ChunkSize int
}

var _ runtime.AgentExecutor = Executor{}

// Name identifica o executor na auditoria.
func (Executor) Name() string { return "fake" }

// Execute implementa runtime.AgentExecutor.
func (e Executor) Execute(ctx context.Context, spec runtime.RunSpec, emit runtime.Emit) runtime.RunFinished {
	start := time.Now()
	session := spec.ResumeSessionID
	if session == "" {
		session = sessionFor(spec.RunID)
	}
	emit(runtime.Event{Kind: runtime.KindRunStarted, Started: &runtime.RunStarted{SessionID: session, Model: spec.Model, CLIVersion: "fake"}})

	finish := func(st runtime.Status, result, errMsg string) runtime.RunFinished {
		return runtime.RunFinished{
			Status: st, SessionID: session, Result: result, Error: errMsg, NumTurns: 1,
			Usage:      runtime.Usage{InputTokens: int64(len(spec.Prompt)), OutputTokens: int64(len(result))},
			DurationMS: time.Since(start).Milliseconds(),
		}
	}

	prompt := strings.TrimSpace(spec.Prompt)
	delay := e.Delay
	switch {
	case strings.HasPrefix(prompt, CmdPanic):
		panic("fake: panic pedido no prompt")
	case strings.HasPrefix(prompt, CmdFail):
		return finish(runtime.StatusFailed, "", "falha simulada")
	case strings.HasPrefix(prompt, CmdSlow):
		delay = max(delay, 50*time.Millisecond)
	case strings.HasPrefix(prompt, CmdTool+" ") && spec.Authorize != nil:
		name, input, _ := strings.Cut(strings.TrimPrefix(prompt, CmdTool+" "), " ")
		emit(runtime.Event{Kind: runtime.KindToolCallStarted, Tool: &runtime.ToolCall{ID: "toolu_fake", Name: name, Input: input}})
		p := spec.Authorize(ctx, name, json.RawMessage(input))
		if ctx.Err() != nil {
			return finish(runtime.StatusCancelled, "", "")
		}
		prompt = "negado: " + p.Reason
		if p.Allow {
			prompt = "executaria " + name + " " + string(p.Input)
		}
		emit(runtime.Event{Kind: runtime.KindToolCallFinished, Tool: &runtime.ToolCall{ID: "toolu_fake", Name: name, Output: prompt, IsError: !p.Allow}})
	case strings.HasPrefix(prompt, CmdTool):
		emit(runtime.Event{Kind: runtime.KindToolCallStarted, Tool: &runtime.ToolCall{ID: "toolu_fake", Name: "Write", Input: `{"file_path":"x.txt"}`}})
		emit(runtime.Event{Kind: runtime.KindPermissionDenied, Denied: &runtime.Denial{Tool: "Write", Reason: "sem aprovador nesta fase (fail-closed)"}})
		emit(runtime.Event{Kind: runtime.KindToolCallFinished, Tool: &runtime.ToolCall{ID: "toolu_fake", Name: "Write", Output: "negado", IsError: true}})
	}

	reply := "eco: " + prompt
	if spec.ResumeSessionID != "" {
		reply = "(continuação) " + reply
	}
	size := e.ChunkSize
	if size <= 0 {
		size = 8
	}
	runes := []rune(reply)
	var sent strings.Builder
	for i := 0; i < len(runes); i += size {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return finish(runtime.StatusCancelled, sent.String(), "")
			case <-time.After(delay):
			}
		} else if ctx.Err() != nil {
			return finish(runtime.StatusCancelled, sent.String(), "")
		}
		chunk := string(runes[i:min(i+size, len(runes))])
		sent.WriteString(chunk)
		emit(runtime.Event{Kind: runtime.KindTextDelta, Text: chunk})
	}
	emit(runtime.Event{Kind: runtime.KindRateLimit, RateLimit: &runtime.RateLimit{Status: "allowed", FiveHour: 0.01, SevenDay: 0.001}})
	return finish(runtime.StatusCompleted, reply, "")
}

// sessionFor gera um id de sessão estável a partir do id da execução.
func sessionFor(runID string) string {
	h := sha256.Sum256([]byte("fake-session|" + runID))
	return "fake-" + hex.EncodeToString(h[:8])
}

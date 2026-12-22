package main

// Adapters entre módulos. Os módulos só conhecem os próprios ports (ADR-001);
// aqui, no composition root, cada port é ligado à implementação de outro
// módulo, com tradução explícita de tipos e de erros.

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/GabrielPSMartins/regente/internal/agents"
	"github.com/GabrielPSMartins/regente/internal/conversations"
	"github.com/GabrielPSMartins/regente/internal/eventbus"
	"github.com/GabrielPSMartins/regente/internal/runtime"
)

// agentsForRuntime implementa runtime.AgentSource.
type agentsForRuntime struct{ svc *agents.Service }

func (a agentsForRuntime) AgentForRun(ctx context.Context, id string) (runtime.AgentInfo, error) {
	ag, err := a.svc.GetForRun(ctx, id)
	if errors.Is(err, agents.ErrNotFound) {
		return runtime.AgentInfo{}, runtime.ErrAgentNotFound
	}
	if err != nil {
		return runtime.AgentInfo{}, err
	}
	return runtime.AgentInfo{
		ID: ag.ID, Owner: ag.Owner, Model: ag.Model, Effort: ag.Effort, Instructions: ag.Instructions,
		MaxTurns: ag.MaxTurns, MaxDuration: ag.MaxDuration,
	}, nil
}

// runsForAgents implementa agents.ActiveRuns. O runtime depende de agents e
// é criado depois dele; serve preenche rt antes de aceitar requisições.
type runsForAgents struct{ rt *runtime.Service }

func (r *runsForAgents) AgentBusy(id string) bool { return r.rt != nil && r.rt.AgentBusy(id) }

// agentsForConversations implementa conversations.AgentOwners.
type agentsForConversations struct{ svc *agents.Service }

func (a agentsForConversations) OwnerOf(ctx context.Context, id string) (string, error) {
	ag, err := a.svc.GetForRun(ctx, id)
	if errors.Is(err, agents.ErrNotFound) {
		return "", conversations.ErrAgentNotFound
	}
	return ag.Owner, err
}

// runsForConversations implementa conversations.Runs sobre o runtime.
type runsForConversations struct{ rt *runtime.Service }

func (r runsForConversations) Start(ctx context.Context, req conversations.RunRequest) (string, func() conversations.RunResult, error) {
	run, err := r.rt.Start(ctx, runtime.StartRequest{
		UserID: req.UserID, AgentID: req.AgentID, Prompt: req.Prompt, ResumeSessionID: req.ResumeSessionID,
		ResumeExecutor: req.ResumeExecutor, Topic: req.Topic,
	})
	if err != nil {
		return "", nil, runtimeErr(err)
	}
	wait := func() conversations.RunResult {
		f := run.Result()
		return conversations.RunResult{
			Status: string(f.Status), SessionID: f.SessionID, Executor: run.Executor(), Result: f.Result, Partial: f.Partial, Error: f.Error,
			Model: f.Model, CLIVersion: f.CLIVersion, CostUSD: f.CostUSD, NumTurns: f.NumTurns, DurationMS: f.DurationMS,
			Usage: conversations.Usage{
				InputTokens: f.Usage.InputTokens, OutputTokens: f.Usage.OutputTokens,
				CacheReadTokens: f.Usage.CacheReadTokens, CacheCreationTokens: f.Usage.CacheCreationTokens,
			},
		}
	}
	return run.ID, wait, nil
}

func (r runsForConversations) Cancel(ctx context.Context, userID, runID string) error {
	return runtimeErr(r.rt.Cancel(ctx, userID, runID))
}

// runtimeErr traduz erros do runtime para os do módulo de conversas,
// preservando a mensagem original na cadeia (errors.Join).
func runtimeErr(err error) error {
	pairs := []struct{ from, to error }{
		{runtime.ErrAgentNotFound, conversations.ErrAgentNotFound},
		{runtime.ErrForbidden, conversations.ErrForbidden},
		{runtime.ErrNoRunner, conversations.ErrNoRunner},
		{runtime.ErrTooManyRuns, conversations.ErrTooManyRuns},
		{runtime.ErrBadPrompt, conversations.ErrBadMessage},
		{runtime.ErrShuttingDown, conversations.ErrShuttingDown},
		{runtime.ErrRunNotFound, conversations.ErrNotRunning},
	}
	for _, p := range pairs {
		if errors.Is(err, p.from) {
			return errors.Join(p.to, err)
		}
	}
	return err
}

// busStream implementa conversations.Stream: assina o bus e entrega os
// eventos já serializados. Se o bus desconectar o assinante por lentidão,
// o canal de saída é fechado e o WebSocket avisa o cliente.
type busStream struct{ bus *eventbus.Bus[runtime.Event] }

func (b busStream) Subscribe(topic string) (<-chan json.RawMessage, func(), error) {
	sub, err := b.bus.Subscribe(topic)
	if err != nil {
		return nil, nil, err
	}
	out := make(chan json.RawMessage, 1)
	done := make(chan struct{})
	go func() {
		defer close(out)
		for ev := range sub.C {
			raw, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			select {
			case out <- raw:
			case <-done:
				return
			}
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			close(done)
			sub.Unsubscribe()
		})
	}
	return out, stop, nil
}

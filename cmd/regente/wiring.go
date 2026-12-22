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
	"github.com/GabrielPSMartins/regente/internal/approvals"
	"github.com/GabrielPSMartins/regente/internal/budget"
	"github.com/GabrielPSMartins/regente/internal/conversations"
	"github.com/GabrielPSMartins/regente/internal/eventbus"
	"github.com/GabrielPSMartins/regente/internal/policy"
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
		Tools: ag.Tools, MaxTurns: ag.MaxTurns, MaxDuration: ag.MaxDuration,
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

// agentsForBudget implementa budget.AgentOwners.
type agentsForBudget struct{ svc *agents.Service }

func (a agentsForBudget) OwnerOf(ctx context.Context, id string) (string, error) {
	ag, err := a.svc.GetForRun(ctx, id)
	if errors.Is(err, agents.ErrNotFound) {
		return "", budget.ErrAgentNotFound
	}
	return ag.Owner, err
}

// agentsForPolicy implementa policy.AgentOwners.
type agentsForPolicy struct{ svc *agents.Service }

func (a agentsForPolicy) OwnerOf(ctx context.Context, id string) (string, error) {
	ag, err := a.svc.GetForRun(ctx, id)
	if errors.Is(err, agents.ErrNotFound) {
		return "", policy.ErrAgentNotFound
	}
	return ag.Owner, err
}

// policyForRuntime implementa runtime.PolicyGate.
type policyForRuntime struct{ svc *policy.Service }

func (p policyForRuntime) Check(ctx context.Context, agentID, tool string, input json.RawMessage) (runtime.Verdict, error) {
	v, fixed, err := p.svc.Check(ctx, agentID, tool, input)
	if err != nil {
		return runtime.Verdict{}, err
	}
	out := runtime.Verdict{Reason: v.Reason, RuleID: v.RuleID, Target: v.Target, Input: fixed}
	switch v.Decision {
	case policy.Allow:
		out.Decision = runtime.VerdictAllow
	case policy.Ask:
		out.Decision = runtime.VerdictAsk
		scope, ok, err := p.svc.Suggest(ctx, agentID, tool, fixed)
		if err != nil {
			return runtime.Verdict{}, err
		}
		if ok {
			out.RememberScope = &scope
		}
	case policy.Deny: // Decision vazia nega
	}
	return out, nil
}

// approvalsForRuntime implementa runtime.Approver.
type approvalsForRuntime struct{ svc *approvals.Service }

func (a approvalsForRuntime) Ask(ctx context.Context, r runtime.ApprovalRequest, notify func(runtime.ApprovalInfo)) (bool, string, error) {
	var info runtime.ApprovalInfo
	st, err := a.svc.Ask(ctx, approvals.Request{
		OwnerID: r.OwnerID, AgentID: r.AgentID, RunID: r.RunID, Tool: r.Tool, Input: r.Input, Reason: r.Reason, RememberScope: r.RememberScope,
	}, func(ap approvals.Approval) {
		info = runtime.ApprovalInfo{ID: ap.ID, Tool: ap.Tool, Status: string(ap.Status), ExpiresAt: ap.ExpiresAt}
		notify(info)
	})
	if info.ID != "" {
		info.Status = string(st)
		notify(info)
	}
	switch {
	case errors.Is(err, approvals.ErrTooManyPending):
		return false, "há aprovações pendentes demais; espere a pessoa responder", nil
	case errors.Is(err, approvals.ErrBadRequest):
		return false, "a entrada é grande demais para ser aprovada por uma pessoa", nil
	}
	switch st {
	case approvals.Approved:
		return err == nil, "aprovado por uma pessoa", err
	case approvals.Expired:
		return false, "ninguém respondeu a tempo", err
	case approvals.Pending, approvals.Denied, approvals.Cancelled:
	}
	return false, "negado por uma pessoa", err
}

// rulesForApprovals implementa approvals.Rules.
type rulesForApprovals struct{ svc *policy.Service }

func (r rulesForApprovals) Allow(ctx context.Context, userID, agentID, tool, scope string) (string, error) {
	rule, err := r.svc.AddRule(ctx, userID, agentID, tool, scope, policy.Allow)
	return rule.ID, err
}

// budgetForRuntime implementa runtime.UsageGate.
type budgetForRuntime struct{ svc *budget.Service }

func (b budgetForRuntime) CheckStart(ctx context.Context, ownerID, agentID string) error {
	err := b.svc.CheckStart(ctx, ownerID, agentID)
	switch {
	case errors.Is(err, budget.ErrExceeded):
		return runtime.ErrOverBudget
	case errors.Is(err, budget.ErrWindowExhausted):
		return runtime.ErrUsageWindow
	}
	return err
}

func (b budgetForRuntime) RecordUsage(ctx context.Context, u runtime.UsageRecord) error {
	return b.svc.RecordUsage(ctx, budget.Record{
		RunID: u.RunID, Owner: u.OwnerID, AgentID: u.AgentID, Model: u.Result.Model, Status: string(u.Result.Status),
		Usage: budget.Usage{
			InputTokens: u.Result.Usage.InputTokens, OutputTokens: u.Result.Usage.OutputTokens,
			CacheReadTokens: u.Result.Usage.CacheReadTokens, CacheCreationTokens: u.Result.Usage.CacheCreationTokens,
		},
		CostUSD: u.Result.CostUSD, FinishedAt: u.FinishedAt,
	})
}

func (b budgetForRuntime) ObserveRateLimit(ownerID string, rl runtime.RateLimit) {
	five := budget.Window{Used: rl.FiveHour, ResetsAt: rl.FiveHourResetsAt}
	seven := budget.Window{Used: rl.SevenDay, ResetsAt: rl.SevenDayResetsAt}
	if rl.Status == "rejected" && !rl.ResetsAt.IsZero() {
		// Recusado: nada roda até renovar. ResetsAt diz qual janela limitou.
		full := budget.Window{Used: 1, ResetsAt: rl.ResetsAt}
		if rl.ResetsAt.Equal(rl.SevenDayResetsAt) {
			seven = full
		} else {
			five = full
		}
	}
	b.svc.ObserveWindows(ownerID, five, seven)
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
		{runtime.ErrOverBudget, conversations.ErrOverBudget},
		{runtime.ErrUsageWindow, conversations.ErrUsageWindow},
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

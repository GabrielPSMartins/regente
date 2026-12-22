package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
)

// Permission é a resposta a uma chamada de ferramenta. O valor zero nega.
type Permission struct {
	Allow  bool            `json:"allow"`
	Input  json.RawMessage `json:"input,omitempty"` // o que executar, já resolvido
	Reason string          `json:"reason,omitempty"`
}

// Authorize decide uma chamada de ferramenta.
type Authorize func(ctx context.Context, tool string, input json.RawMessage) Permission

// Vereditos da política. Qualquer outro valor nega.
const (
	VerdictAllow = "allow"
	VerdictAsk   = "ask"
)

// Verdict é a resposta da política.
type Verdict struct {
	Decision      string
	Reason        string
	RuleID        string
	Target        string          // o que foi avaliado; se mudar durante a espera, a ação é negada
	Input         json.RawMessage // entrada a executar no lugar da original
	RememberScope *string         // escopo da regra que evitaria perguntar de novo
}

// PolicyGate avalia uma ação (port para o módulo policy, ADR-019).
type PolicyGate interface {
	Check(ctx context.Context, agentID, tool string, input json.RawMessage) (Verdict, error)
}

// ApprovalRequest é um pedido de decisão humana.
type ApprovalRequest struct {
	OwnerID, AgentID, RunID, Tool string
	Input                         json.RawMessage
	Reason                        string
	RememberScope                 *string
}

// Approver pergunta a uma pessoa (port para o módulo approvals, ADR-020).
type Approver interface {
	// Ask bloqueia até a decisão, chamando notify quando o pedido nasce e
	// quando termina. Só approved com erro nil libera.
	Ask(ctx context.Context, req ApprovalRequest, notify func(ApprovalInfo)) (approved bool, reason string, err error)
}

// Permissions reúne quem decide sobre as ferramentas.
type Permissions struct {
	Policy   PolicyGate
	Approver Approver
}

// authorizer devolve a função que o executor chama a cada ferramenta. Toda
// decisão é auditada; sem auditoria, a ação é negada.
func (s *Service) authorizer(run *Run, spec RunSpec, emit Emit) Authorize {
	return func(ctx context.Context, tool string, input json.RawMessage) Permission {
		p, d := s.authorize(ctx, spec, tool, input, emit)
		d["tool"], d["reason"] = clip(tool), p.Reason
		out := auditlog.Success
		if !p.Allow {
			out = auditlog.Denied
		}
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := s.audit.Record(actx, auditlog.Entry{Actor: "agent:" + run.AgentID, Action: "tool.authorize",
			Target: "run:" + run.ID, Outcome: out, Details: d}); err != nil {
			s.log.ErrorContext(ctx, "auditar ferramenta", "run_id", run.ID, "err", err)
			p = Permission{Reason: "falha ao registrar a auditoria"}
		}
		if !p.Allow {
			p.Input = nil
			emit(Event{Kind: KindPermissionDenied, Denied: &Denial{Tool: clip(tool), Reason: p.Reason}})
		}
		return p
	}
}

func (s *Service) authorize(ctx context.Context, spec RunSpec, tool string, input json.RawMessage, emit Emit) (Permission, map[string]string) {
	d := map[string]string{"by": "policy"}
	if !slices.Contains(spec.Tools, tool) {
		return Permission{Reason: "ferramenta não liberada para este agente"}, d
	}
	v, err := s.perms.Policy.Check(ctx, spec.AgentID, tool, input)
	if err != nil {
		s.log.ErrorContext(ctx, "avaliar política", "run_id", spec.RunID, "err", err)
		return Permission{Reason: "erro ao avaliar a política"}, d
	}
	if v.RuleID != "" {
		d["rule_id"] = v.RuleID
	}
	switch v.Decision {
	case VerdictAllow:
		return Permission{Allow: true, Input: v.Input, Reason: v.Reason}, d
	case VerdictAsk:
	default:
		return Permission{Reason: v.Reason}, d
	}

	d["by"] = "person"
	ok, reason, err := s.perms.Approver.Ask(ctx, ApprovalRequest{
		OwnerID: spec.OwnerID, AgentID: spec.AgentID, RunID: spec.RunID, Tool: tool,
		Input: v.Input, Reason: v.Reason, RememberScope: v.RememberScope,
	}, func(i ApprovalInfo) {
		d["approval_id"] = i.ID
		emit(Event{Kind: KindApproval, Approval: &i})
	})
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			s.log.ErrorContext(ctx, "pedir aprovação", "run_id", spec.RunID, "err", err)
		}
		return Permission{Reason: "não foi possível obter a aprovação"}, d
	}
	if !ok {
		return Permission{Reason: reason}, d
	}
	// Durante a espera, uma regra nova pode ter negado a ação ou um link
	// simbólico pode ter mudado de destino: vale o que a pessoa viu.
	again, err := s.perms.Policy.Check(ctx, spec.AgentID, tool, v.Input)
	if err != nil || (again.Decision != VerdictAllow && again.Decision != VerdictAsk) ||
		again.Target != v.Target || !bytes.Equal(again.Input, v.Input) {
		return Permission{Reason: "a política ou o caminho mudou durante a espera"}, d
	}
	return Permission{Allow: true, Input: v.Input, Reason: reason}, d
}

// clip limita um texto vindo do modelo antes de ir para log, evento e auditoria.
func clip(s string) string {
	if r := []rune(s); len(r) > 100 {
		return string(r[:100]) + "…"
	}
	return s
}

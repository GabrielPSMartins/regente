package policy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
)

// Service mantém a política dos agentes e decide ações.
type Service struct {
	repo   RuleRepository
	agents AgentOwners
	ws     Workspaces
	audit  auditlog.Logger
	log    *slog.Logger
	now    func() time.Time
}

// NewService cria o serviço.
func NewService(repo RuleRepository, agents AgentOwners, ws Workspaces, audit auditlog.Logger, log *slog.Logger) *Service {
	return &Service{repo: repo, agents: agents, ws: ws, audit: audit, log: log, now: time.Now}
}

// Decide responde se o agente pode executar a ação. Erro = não executar.
// Quem chama audita a decisão junto com a execução a que ela pertence.
func (s *Service) Decide(ctx context.Context, agentID, tool string, input json.RawMessage) (Verdict, error) {
	p, err := s.repo.Policy(ctx, agentID)
	if err != nil {
		return Verdict{Decision: Deny, Reason: "erro ao ler a política"}, err
	}
	return p.decide(tool, input, func(path string) (string, error) { return s.ws.Resolve(agentID, path) }), nil
}

// Check é Decide para uma chamada real: devolve também a entrada que deve ser
// executada no lugar da original, com o caminho absoluto já resolvido. Assim o
// CLI usa exatamente o que foi avaliado, sem reinterpretar o texto do modelo.
func (s *Service) Check(ctx context.Context, agentID, tool string, input json.RawMessage) (Verdict, json.RawMessage, error) {
	v, err := s.Decide(ctx, agentID, tool, input)
	if err != nil || v.Decision == Deny {
		return v, nil, err
	}
	fixed, err := s.pin(agentID, tool, input)
	if err != nil {
		return Verdict{Decision: Deny, Reason: "caminho fora do workspace"}, nil, nil //nolint:nilerr // o caminho mudou desde o Decide: nega
	}
	// Avalia o que vai de fato rodar, não o que foi pedido.
	v, err = s.Decide(ctx, agentID, tool, fixed)
	return v, fixed, err
}

// pin reescreve a entrada: caminho absoluto resolvido e sem chaves repetidas.
func (s *Service) pin(agentID, tool string, input json.RawMessage) (json.RawMessage, error) {
	var in map[string]json.RawMessage
	if err := json.Unmarshal(input, &in); err != nil {
		return nil, err
	}
	key := pathKey(tool)
	if key == "" {
		return marshal(in)
	}
	p := "."
	if raw, ok := in[key]; ok {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
	}
	rel, err := s.ws.Resolve(agentID, p)
	if err != nil {
		return nil, err
	}
	root, err := s.ws.Root(agentID)
	if err != nil {
		return nil, err
	}
	if in[key], err = json.Marshal(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
		return nil, err
	}
	return marshal(in)
}

// marshal não escapa <, > e &: cada um viraria 6 bytes, e um arquivo grande
// passaria do limite da ponte.
func marshal(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}

// Suggest devolve o escopo da regra allow que liberaria esta ação daqui em
// diante. ok falso: a ação só pode ser aprovada uma vez.
func (s *Service) Suggest(ctx context.Context, agentID, tool string, input json.RawMessage) (scope string, ok bool, err error) {
	p, err := s.repo.Policy(ctx, agentID)
	if err != nil {
		return "", false, err
	}
	scope, ok = p.suggest(tool, input, func(path string) (string, error) { return s.ws.Resolve(agentID, path) })
	return scope, ok, nil
}

// Simulate mostra o que Decide responderia, sem executar nada.
func (s *Service) Simulate(ctx context.Context, userID, agentID, tool string, input json.RawMessage) (Verdict, error) {
	if err := s.owned(ctx, userID, agentID); err != nil {
		return Verdict{}, err
	}
	return s.Decide(ctx, agentID, tool, input)
}

// Get devolve a política de um agente do usuário.
func (s *Service) Get(ctx context.Context, userID, agentID string) (Policy, error) {
	if err := s.owned(ctx, userID, agentID); err != nil {
		return Policy{}, err
	}
	return s.repo.Policy(ctx, agentID)
}

// SetLevel troca o nível do agente.
func (s *Service) SetLevel(ctx context.Context, userID, agentID string, l Level) error {
	err := s.owned(ctx, userID, agentID)
	if err == nil && !l.valid() {
		err = ErrInvalidLevel
	}
	if err == nil {
		err = s.repo.SetLevel(ctx, agentID, l, s.now().UTC())
	}
	return s.record(ctx, userID, agentID, "policy.level", err, map[string]string{"level": string(l)})
}

// AddRule cria uma regra.
func (s *Service) AddRule(ctx context.Context, userID, agentID, tool, scope string, d Decision) (Rule, error) {
	r := Rule{ID: newID(), AgentID: agentID, Tool: tool, Scope: scope, Decision: d, CreatedAt: s.now().UTC()}
	err := s.owned(ctx, userID, agentID)
	if err == nil {
		err = r.validate()
	}
	if err == nil {
		err = s.repo.AddRule(ctx, r)
	}
	details := map[string]string{"decision": string(d)}
	if !errors.Is(err, ErrInvalidRule) { // texto inválido não vai para a auditoria
		details = map[string]string{"decision": string(d), "rule_id": r.ID, "tool": tool, "scope": scope}
	}
	return r, s.record(ctx, userID, agentID, "policy.rule.create", err, details)
}

// DeleteRule remove uma regra.
func (s *Service) DeleteRule(ctx context.Context, userID, agentID, ruleID string) error {
	err := s.owned(ctx, userID, agentID)
	if err == nil {
		err = s.repo.DeleteRule(ctx, agentID, ruleID)
	}
	return s.record(ctx, userID, agentID, "policy.rule.delete", err, map[string]string{"rule_id": ruleID})
}

func (s *Service) owned(ctx context.Context, userID, agentID string) error {
	owner, err := s.agents.OwnerOf(ctx, agentID)
	if err != nil {
		return err
	}
	if owner != userID {
		return ErrForbidden
	}
	return nil
}

func (s *Service) record(ctx context.Context, userID, agentID, action string, err error, details map[string]string) error {
	out := auditlog.Success
	switch {
	case errors.Is(err, ErrForbidden):
		out = auditlog.Denied
	case err != nil:
		out = auditlog.Failure
	}
	// A mudança já foi feita: audita mesmo que o cliente tenha desconectado.
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	aerr := s.audit.Record(actx, auditlog.Entry{Actor: "user:" + userID, Action: action, Target: "agent:" + agentID, Outcome: out, Details: details})
	if aerr != nil { // a resposta HTTP só mostra o erro de domínio; a falha da auditoria não pode sumir
		s.log.ErrorContext(ctx, "auditar política", "action", action, "err", aerr)
	}
	return errors.Join(err, aerr)
}

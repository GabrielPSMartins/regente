package runtime

import "context"

// RunnerRegistry responde "qual runner executa os agentes deste dono?"
// (ADR-014, ADR-017). Regra 1 do projeto: um agente só roda com a
// assinatura do próprio dono, então nunca há fallback para o runner de outra
// pessoa. Sem runner para o dono: ErrNoRunner.
type RunnerRegistry interface {
	RunnerFor(ctx context.Context, ownerID string) (AgentExecutor, error)
}

// LocalRunner é o registro da Fase 3: esta máquina executa os agentes de um
// único usuário (REGENTE_RUNNER_USER), com o claude logado na conta dele. Na
// Fase 9 entra um registro de Runners remotos, um por pessoa.
type LocalRunner struct {
	UserID   string        // vazio desliga a execução
	Executor AgentExecutor // claudecli ou fake
}

var _ RunnerRegistry = LocalRunner{}

// RunnerFor implementa RunnerRegistry.
func (l LocalRunner) RunnerFor(_ context.Context, ownerID string) (AgentExecutor, error) {
	if l.UserID == "" || l.Executor == nil || ownerID != l.UserID {
		return nil, ErrNoRunner
	}
	return l.Executor, nil
}

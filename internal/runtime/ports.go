package runtime

import (
	"context"
	"time"
)

// RunSpec é tudo que um executor precisa para uma execução. Não contém
// credenciais: o executor claudecli usa o login do próprio CLI (ADR-002).
type RunSpec struct {
	RunID           string
	AgentID         string
	OwnerID         string
	Model           string
	Effort          string
	Instructions    string
	Prompt          string
	ResumeSessionID string // vazio = conversa nova
	MaxTurns        int
	Workspace       string   // diretório absoluto, já criado (0700)
	Tools           []string // ferramentas disponíveis; vazio = só conversa
	// Authorize decide cada chamada de ferramenta; pode bloquear até uma pessoa
	// responder. O executor não roda nada sem Allow, e executa Input no lugar
	// da entrada original. Pode ser chamada de várias goroutines, mas nunca
	// depois de Execute voltar.
	Authorize Authorize
}

// Emit recebe os eventos do executor, em ordem e da mesma goroutine. O
// serviço preenche RunID, Seq e Time.
type Emit func(Event)

// AgentExecutor executa um agente. Contrato (verificado por
// runtime/executortest para todo adapter):
//   - Execute bloqueia até a execução terminar ou ctx ser cancelado;
//   - o primeiro evento emitido é RunStarted (se a sessão chegou a abrir);
//   - o executor NÃO emite RunFinished: ele o devolve, e o serviço o publica;
//   - com ctx cancelado, devolve StatusCancelled rapidamente e não deixa
//     processo nem goroutine para trás.
type AgentExecutor interface {
	Name() string
	Execute(ctx context.Context, spec RunSpec, emit Emit) RunFinished
}

// AgentInfo é o que o runtime precisa saber de um agente (port para o
// módulo agents, ligado em cmd/regente).
type AgentInfo struct {
	ID           string
	Owner        string
	Model        string
	Effort       string
	Instructions string
	Tools        []string
	MaxTurns     int
	MaxDuration  time.Duration
}

// AgentSource busca agentes. Deve devolver ErrAgentNotFound se não existir.
type AgentSource interface {
	AgentForRun(ctx context.Context, agentID string) (AgentInfo, error)
}

// Publisher distribui eventos (implementado por eventbus.Bus[Event]).
type Publisher interface {
	Publish(topic string, ev Event) int
}

// UsageGate confere o orçamento antes de executar e registra o consumo no
// fim (port para o módulo budget, ADR-018). As chamadas são síncronas: o
// consumo não passa pelo event bus, que pode perder eventos (ADR-010).
type UsageGate interface {
	// CheckStart devolve ErrOverBudget ou ErrUsageWindow para recusar.
	// Qualquer outro erro também impede a execução.
	CheckStart(ctx context.Context, ownerID, agentID string) error
	RecordUsage(ctx context.Context, u UsageRecord) error
	ObserveRateLimit(ownerID string, rl RateLimit)
}

// UsageRecord é o consumo de uma execução terminada.
type UsageRecord struct {
	RunID, OwnerID, AgentID string
	FinishedAt              time.Time
	Result                  RunFinished
}

// RunTopic é o tópico do event bus de uma execução.
func RunTopic(runID string) string { return "run:" + runID }

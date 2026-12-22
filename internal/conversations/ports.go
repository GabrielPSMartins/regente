package conversations

import (
	"context"
	"encoding/json"
	"time"
)

// Repository persiste conversas, mensagens e execuções.
type Repository interface {
	CreateConversation(ctx context.Context, c Conversation) error
	Conversation(ctx context.Context, id string) (Conversation, error) // ErrNotFound
	ListConversations(ctx context.Context, owner string, limit int) ([]Conversation, error)
	UpdateConversation(ctx context.Context, c Conversation) error // título, sessão e UpdatedAt
	DeleteConversation(ctx context.Context, id string) error

	// AppendMessage atribui o próximo seq da conversa.
	AppendMessage(ctx context.Context, m Message) (Message, error)
	Messages(ctx context.Context, conversationID string, afterSeq, limit int) ([]Message, error)

	CreateRun(ctx context.Context, r RunRecord) error
	FinishRun(ctx context.Context, r RunRecord) error
	// InterruptRunning marca como "interrupted" execuções que ficaram como
	// "running" (o Hub caiu no meio). Chamado na inicialização.
	InterruptRunning(ctx context.Context, at time.Time) (int64, error)
}

// AgentOwners diz quem é dono de um agente (port para o módulo agents).
type AgentOwners interface {
	OwnerOf(ctx context.Context, agentID string) (string, error) // ErrAgentNotFound
}

// RunRequest pede uma execução ao runtime.
type RunRequest struct {
	UserID, AgentID, Prompt, ResumeSessionID, ResumeExecutor, Topic string
}

// RunResult é o fim de uma execução, como o runtime informa.
type RunResult struct {
	Status     string // completed, cancelled, timeout, failed
	SessionID  string
	Executor   string // quem executou; dono da SessionID
	Result     string
	Partial    bool
	Error      string
	Model      string
	CLIVersion string
	Usage      Usage
	CostUSD    float64
	NumTurns   int
	DurationMS int64
}

// Runs é o port para o runtime (ligado em cmd/regente).
type Runs interface {
	// Start inicia a execução; wait bloqueia até o fim e devolve o resultado.
	Start(ctx context.Context, req RunRequest) (runID string, wait func() RunResult, err error)
	Cancel(ctx context.Context, userID, runID string) error
}

// Stream entrega os eventos de um tópico já em JSON (o WebSocket só repassa).
// O canal é fechado quando a assinatura termina (cancel ou cliente lento).
type Stream interface {
	Subscribe(topic string) (events <-chan json.RawMessage, cancel func(), err error)
}

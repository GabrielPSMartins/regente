package runtime

import "time"

// Kind é o tipo de um evento de domínio. Os eventos são independentes do
// CLI: o adapter claudecli traduz stream-json para eles, o fake os gera
// direto, e a UI e a auditoria só conhecem estes tipos.
type Kind string

// Tipos de evento.
const (
	KindRunStarted       Kind = "run_started"        // primeiro evento: sessão, modelo, versão do CLI
	KindTextDelta        Kind = "text_delta"         // pedaço de texto do assistente
	KindToolCallStarted  Kind = "tool_call_started"  // o modelo pediu uma ferramenta
	KindToolCallFinished Kind = "tool_call_finished" // resultado (ou erro) da ferramenta
	KindPermissionDenied Kind = "permission_denied"  // ação negada (política ou fail-closed)
	KindApproval         Kind = "approval"           // uma ação espera (ou deixou de esperar) uma pessoa
	KindRateLimit        Kind = "rate_limit"         // utilização das janelas da assinatura
	KindRunFinished      Kind = "run_finished"       // último evento, sempre exatamente um
)

// Event é um evento de domínio de uma execução. Só os campos do Kind
// correspondente vêm preenchidos.
type Event struct {
	RunID string    `json:"run_id"`
	Seq   int       `json:"seq"` // 1, 2, 3... por execução
	Time  time.Time `json:"ts"`
	Kind  Kind      `json:"kind"`

	Started   *RunStarted   `json:"started,omitempty"`
	Text      string        `json:"text,omitempty"`
	Tool      *ToolCall     `json:"tool,omitempty"`
	Denied    *Denial       `json:"denied,omitempty"`
	Approval  *ApprovalInfo `json:"approval,omitempty"`
	RateLimit *RateLimit    `json:"rate_limit,omitempty"`
	Finished  *RunFinished  `json:"finished,omitempty"`
}

// RunStarted descreve a sessão aberta pelo executor.
type RunStarted struct {
	SessionID  string `json:"session_id"`
	Model      string `json:"model"`
	CLIVersion string `json:"cli_version,omitempty"`
}

// ToolCall é uma chamada de ferramenta. Input e Output são resumidos pelo
// adapter (podem conter dados do workspace; nunca segredos do cofre).
type ToolCall struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Input   string `json:"input,omitempty"`
	Output  string `json:"output,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
}

// Denial é uma ação negada.
type Denial struct {
	Tool   string `json:"tool"`
	Reason string `json:"reason"`
}

// ApprovalInfo avisa sobre um pedido de aprovação. Os detalhes ficam na API
// de aprovações: o evento não carrega a entrada da ferramenta.
type ApprovalInfo struct {
	ID        string    `json:"id"`
	Tool      string    `json:"tool"`
	Status    string    `json:"status"` // pending, approved, denied, expired ou cancelled
	ExpiresAt time.Time `json:"expires_at"`
}

// RateLimit é a utilização da assinatura informada pelo CLI (0 a 1).
type RateLimit struct {
	Status           string    `json:"status"`
	FiveHour         float64   `json:"five_hour"`
	SevenDay         float64   `json:"seven_day"`
	ResetsAt         time.Time `json:"resets_at,omitzero"` // da janela que está limitando
	FiveHourResetsAt time.Time `json:"five_hour_resets_at,omitzero"`
	SevenDayResetsAt time.Time `json:"seven_day_resets_at,omitzero"`
}

// Status é como a execução terminou.
type Status string

// Status finais.
const (
	StatusCompleted Status = "completed" // terminou normalmente
	StatusCancelled Status = "cancelled" // cancelada por pessoa ou desligamento
	StatusTimeout   Status = "timeout"   // passou da duração máxima
	StatusFailed    Status = "failed"    // erro do executor ou do CLI
)

// Usage é o consumo de tokens de uma execução.
type Usage struct {
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
}

// RunFinished fecha a execução.
type RunFinished struct {
	Status    Status `json:"status"`
	SessionID string `json:"session_id,omitempty"` // para --resume
	Result    string `json:"result,omitempty"`     // texto final do assistente
	Error     string `json:"error,omitempty"`      // mensagem curta, sem segredos
	Usage     Usage  `json:"usage"`
	// CostUSD é estimativa a preço de lista (costBasis "list"): com
	// assinatura não é cobrado; serve para comparar agentes.
	CostUSD    float64 `json:"cost_usd"`
	NumTurns   int     `json:"num_turns"`
	DurationMS int64   `json:"duration_ms"`
	// Preenchidos pelo serviço a partir do run_started.
	Model      string `json:"model,omitempty"`
	CLIVersion string `json:"cli_version,omitempty"`
	// Partial indica que Result é só o texto recebido antes de cancelar/falhar.
	Partial bool `json:"partial,omitempty"`
}

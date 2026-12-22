package conversations

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Erros de domínio.
var (
	ErrNotFound     = errors.New("conversa não encontrada")
	ErrForbidden    = errors.New("a conversa pertence a outra pessoa")
	ErrBusy         = errors.New("já há uma resposta em andamento nesta conversa")
	ErrNotRunning   = errors.New("não há resposta em andamento nesta conversa")
	ErrInvalidTitle = errors.New("título com mais de 200 caracteres")

	// Erros que o adapter do runtime traduz para este módulo (cmd/regente).
	ErrAgentNotFound = errors.New("agente não encontrado")
	ErrNoRunner      = errors.New("runner indisponível para este agente: só o dono pode executá-lo, na máquina dele")
	ErrTooManyRuns   = errors.New("limite de execuções simultâneas atingido; aguarde uma terminar")
	ErrBadMessage    = errors.New("mensagem vazia, maior que 100 KiB ou com UTF-8 inválido")
	ErrOverBudget    = errors.New("limite mensal de uso atingido")
	ErrUsageWindow   = errors.New("a assinatura está perto do limite da janela de uso; aguarde ela renovar")
	ErrShuttingDown  = errors.New("o servidor está encerrando")
)

// MaxTitleLen limita o título.
const MaxTitleLen = 200

// Conversation é uma conversa 1:1 com um agente.
type Conversation struct {
	ID        string `json:"id"`
	Owner     string `json:"owner"`
	AgentID   string `json:"agent_id"`
	Title     string `json:"title"`
	SessionID string `json:"-"` // interno: usado no --resume
	// SessionExecutor é quem abriu a sessão; outro executor não a retoma.
	SessionExecutor string    `json:"-"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	// ActiveRunID é preenchido na leitura se houver resposta em andamento.
	ActiveRunID string `json:"active_run_id,omitempty"`
}

// Role é o autor da mensagem.
type Role string

// Autores.
const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// MessageStatus diz se a resposta veio inteira.
type MessageStatus string

// Status de mensagem.
const (
	MessageComplete MessageStatus = "complete"
	MessagePartial  MessageStatus = "partial" // cancelada ou interrompida no meio
	MessageFailed   MessageStatus = "failed"
)

// Message é uma mensagem persistida.
type Message struct {
	ID             string        `json:"id"`
	ConversationID string        `json:"conversation_id"`
	Seq            int           `json:"seq"`
	Role           Role          `json:"role"`
	Content        string        `json:"content"`
	RunID          string        `json:"run_id,omitempty"`
	Status         MessageStatus `json:"status"`
	CreatedAt      time.Time     `json:"created_at"`
}

// RunRecord é o resumo persistido de uma execução.
type RunRecord struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id"`
	AgentID        string    `json:"agent_id"`
	Owner          string    `json:"owner"`
	Status         string    `json:"status"`
	Error          string    `json:"error,omitempty"`
	SessionID      string    `json:"-"`
	Model          string    `json:"model,omitempty"`
	CLIVersion     string    `json:"cli_version,omitempty"`
	Usage          Usage     `json:"usage"`
	CostUSD        float64   `json:"cost_usd"`
	NumTurns       int       `json:"num_turns"`
	DurationMS     int64     `json:"duration_ms"`
	StartedAt      time.Time `json:"started_at"`
	FinishedAt     time.Time `json:"finished_at,omitzero"`
}

// Usage é o consumo de tokens.
type Usage struct {
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
}

// Topic é o tópico do event bus de uma conversa (o WebSocket assina este).
func Topic(conversationID string) string { return "conversation:" + conversationID }

func cleanTitle(t string) (string, error) {
	t = strings.TrimSpace(t)
	if utf8.RuneCountInString(t) > MaxTitleLen || strings.ContainsFunc(t, func(r rune) bool { return r < 0x20 }) {
		return "", ErrInvalidTitle
	}
	return t, nil
}

// titleFrom gera um título a partir da primeira mensagem.
func titleFrom(prompt string) string {
	t := strings.Join(strings.Fields(prompt), " ")
	if r := []rune(t); len(r) > 60 {
		t = string(r[:60]) + "…"
	}
	return t
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read nunca falha (Go 1.24+)
	return hex.EncodeToString(b[:])
}

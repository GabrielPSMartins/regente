package approvals

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// Erros de domínio.
var (
	ErrNotFound       = errors.New("aprovação não encontrada")
	ErrForbidden      = errors.New("a aprovação pertence a outra pessoa")
	ErrNotPending     = errors.New("a aprovação já foi decidida, cancelada ou expirou")
	ErrCannotRemember = errors.New("esta ação não pode virar regra: aprove só desta vez")
	ErrTooManyPending = errors.New("limite de aprovações pendentes atingido")
	ErrBadRequest     = errors.New("pedido de aprovação inválido ou grande demais")
)

const (
	// DefaultTTL é o prazo para decidir. O CLI esperou 310 s no spike
	// (docs/spikes/claudecli.md §12); acima disso não foi verificado.
	DefaultTTL = 5 * time.Minute
	// MaxPending limita os pedidos abertos por pessoa: um agente em laço não
	// pode soterrar os pedidos que importam.
	MaxPending = 20
	// MaxInput limita a entrada guardada. Acima disso o pedido é negado, e
	// não truncado: a pessoa precisa ver tudo o que aprova.
	MaxInput = 256 << 10
	// maxList limita a listagem do histórico.
	maxList = 100
)

// Status de um pedido.
type Status string

// Só Approved libera a ação.
const (
	Pending   Status = "pending"
	Approved  Status = "approved"
	Denied    Status = "denied"
	Expired   Status = "expired"
	Cancelled Status = "cancelled" // a execução terminou antes da decisão
)

// Approval é um pedido de aprovação.
type Approval struct {
	ID      string `json:"id"`
	OwnerID string `json:"-"`
	AgentID string `json:"agent_id"`
	RunID   string `json:"run_id"`
	Tool    string `json:"tool"`
	// Input é a entrada completa da ferramenta; a listagem não a traz.
	Input  json.RawMessage `json:"input,omitempty"`
	Reason string          `json:"reason"` // por que a política perguntou
	// RememberScope é o escopo exato da regra que "lembrar" criaria. nil:
	// a ação não pode ser lembrada. Vazio: a ferramenta inteira.
	RememberScope *string    `json:"remember_scope"`
	Status        Status     `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
	ExpiresAt     time.Time  `json:"expires_at"`
	DecidedAt     *time.Time `json:"decided_at,omitempty"`
}

// Request é o que a execução precisa informar para pedir aprovação.
type Request struct {
	OwnerID, AgentID, RunID string
	Tool                    string
	Input                   json.RawMessage
	Reason                  string
	RememberScope           *string
}

func (r Request) valid() bool {
	return r.OwnerID != "" && r.AgentID != "" && r.Tool != "" && len(r.Tool) <= 200 &&
		len(r.Input) <= MaxInput && json.Valid(r.Input)
}

// Decision é a resposta da pessoa.
type Decision struct {
	Approve  bool
	Remember bool // cria a regra allow de RememberScope
}

// Decided é o resultado de uma decisão. Falha ao criar a regra não desfaz a
// aprovação: a ação vale só desta vez e RuleError explica.
type Decided struct {
	Approval  Approval `json:"approval"`
	RuleID    string   `json:"rule_id,omitempty"`
	RuleError string   `json:"rule_error,omitempty"`
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read nunca falha (Go 1.24+)
	return hex.EncodeToString(b[:])
}

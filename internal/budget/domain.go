package budget

import (
	"errors"
	"math"
	"time"
)

// Erros de domínio.
var (
	ErrExceeded        = errors.New("limite mensal de uso atingido")
	ErrWindowExhausted = errors.New("a assinatura está perto do limite da janela de uso; aguarde ela renovar")
	ErrAgentNotFound   = errors.New("agente não encontrado")
	ErrForbidden       = errors.New("o agente pertence a outra pessoa")
	ErrNotFound        = errors.New("limite não cadastrado")
	ErrInvalidLimit    = errors.New("monthly_usd deve ser um número de 0 a 100000")
	ErrInvalidMonth    = errors.New("mês inválido: use AAAA-MM")
)

// MaxMonthlyUSD é o maior limite aceito (barra erro de digitação).
const MaxMonthlyUSD = 100_000

const monthLayout = "2006-01"

// Usage é o consumo de tokens.
type Usage struct {
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
}

// Record é o consumo de uma execução terminada.
type Record struct {
	RunID, Owner, AgentID, Model, Status string
	Usage                                Usage
	CostUSD                              float64 // estimativa a preço de lista
	FinishedAt                           time.Time
}

// Totals é o consumo somado de várias execuções.
type Totals struct {
	Runs int64 `json:"runs"`
	// UnmeteredRuns terminaram sem o CLI informar consumo (ex.: canceladas):
	// quando é maior que zero, os totais estão subestimados.
	UnmeteredRuns int64 `json:"unmetered_runs"`
	Usage
	CostUSD float64 `json:"cost_usd"`
}

func (t *Totals) add(o Totals) {
	t.Runs += o.Runs
	t.UnmeteredRuns += o.UnmeteredRuns
	t.InputTokens += o.InputTokens
	t.OutputTokens += o.OutputTokens
	t.CacheReadTokens += o.CacheReadTokens
	t.CacheCreationTokens += o.CacheCreationTokens
	t.CostUSD += o.CostUSD
}

// AgentTotals é o consumo de um agente no período.
type AgentTotals struct {
	AgentID string `json:"agent_id"`
	Totals
}

// Report é o consumo de uma pessoa num mês (UTC).
type Report struct {
	Month  string        `json:"month"`
	Total  Totals        `json:"total"`
	Agents []AgentTotals `json:"agents"`
	// Windows é a última leitura das janelas da assinatura; nil se nenhuma
	// execução informou desde que o servidor subiu.
	Windows *Windows `json:"windows"`
}

// Limit é um limite mensal. AgentID vazio = total da pessoa.
type Limit struct {
	AgentID    string    `json:"agent_id,omitempty"`
	MonthlyUSD float64   `json:"monthly_usd"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Status é um limite com o gasto do mês corrente.
type Status struct {
	Limit
	SpentUSD float64 `json:"spent_usd"`
	Exceeded bool    `json:"exceeded"`
}

// exceeded: atingir o limite já bloqueia; limite 0 bloqueia sempre.
func exceeded(spent, limit float64) bool { return spent >= limit }

// Window é a utilização (0 a 1) de uma janela da assinatura.
type Window struct {
	Used     float64   `json:"used"`
	ResetsAt time.Time `json:"resets_at,omitzero"`
}

// blocks informa se a janela impede novas execuções. Sem ResetsAt não
// bloqueia: só uma execução nova atualizaria a leitura, então o bloqueio
// nunca terminaria.
func (w Window) blocks(threshold float64, now time.Time) bool {
	return w.Used >= threshold && now.Before(w.ResetsAt)
}

// Windows são as janelas da assinatura, como o CLI informou.
type Windows struct {
	FiveHour   Window    `json:"five_hour"`
	SevenDay   Window    `json:"seven_day"`
	ObservedAt time.Time `json:"observed_at"`
}

// monthRange devolve o início do mês de t e o do mês seguinte, em UTC.
func monthRange(t time.Time) (from, to time.Time) {
	t = t.UTC()
	from = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	return from, from.AddDate(0, 1, 0)
}

func parseMonth(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return now.UTC(), nil
	}
	t, err := time.Parse(monthLayout, s)
	if err != nil {
		return time.Time{}, ErrInvalidMonth
	}
	return t, nil
}

func validLimit(usd float64) bool {
	return !math.IsNaN(usd) && usd >= 0 && usd <= MaxMonthlyUSD
}

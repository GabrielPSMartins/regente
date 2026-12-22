package claudecli

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/GabrielPSMartins/regente/internal/runtime"
)

// Limites de resumo de ferramentas: entradas e saídas podem ser enormes
// (arquivos inteiros); a UI e a auditoria só precisam de um trecho.
const (
	maxToolInput  = 1000
	maxToolOutput = 2000
)

// ErrUnexpectedCapability indica que o CLI carregou um servidor MCP ou uma
// ferramenta que o Regente não pediu (ex.: conectores do claude.ai da conta,
// spike §10.1). A execução é abortada.
var ErrUnexpectedCapability = errors.New("o CLI carregou capacidade não autorizada")

// Expectation diz o que o system/init pode conter. nil em Tools/MCPServers
// desliga a checagem (só para testes com golden files antigos).
type Expectation struct {
	Tools      []string
	MCPServers []string
}

// Parser converte linhas de stream-json (CLI 2.1.340, ver
// docs/spikes/claudecli.md §4) em eventos de domínio. É tolerante a tipos e
// campos novos (ignora) e estrito nos campos de que depende (erro).
type Parser struct {
	expect   *Expectation
	started  bool
	session  string
	toolSeen map[string]bool
	finished *runtime.RunFinished
}

// NewParser cria um parser. expect nil = sem checagem de capacidades.
func NewParser(expect *Expectation) *Parser {
	return &Parser{expect: expect, toolSeen: map[string]bool{}}
}

// Finished devolve o resultado do evento result, ou nil se não chegou.
func (p *Parser) Finished() *runtime.RunFinished { return p.finished }

// SessionID devolve a sessão informada pelo CLI (vazia se não chegou init).
func (p *Parser) SessionID() string { return p.session }

// Formatos mínimos de que dependemos. Campos ausentes viram zero; os
// obrigatórios são checados explicitamente.
type (
	line struct {
		Type            string          `json:"type"`
		Subtype         string          `json:"subtype"`
		SessionID       string          `json:"session_id"`
		ParentToolUseID *string         `json:"parent_tool_use_id"`
		Event           json.RawMessage `json:"event"`
		Message         json.RawMessage `json:"message"`
	}
	initLine struct {
		Model      string   `json:"model"`
		Version    string   `json:"claude_code_version"`
		Tools      []string `json:"tools"`
		MCPServers []struct {
			Name string `json:"name"`
		} `json:"mcp_servers"`
	}
	streamEvent struct {
		Type  string `json:"type"`
		Delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
	}
	content struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
		IsError   bool            `json:"is_error"`
	}
	message struct {
		Content []content `json:"content"`
	}
	permissionDenied struct {
		ToolName       string `json:"tool_name"`
		DecisionReason string `json:"decision_reason"`
	}
	rateWindow struct {
		Utilization float64 `json:"utilization"`
		ResetsAt    int64   `json:"resetsAt"`
	}
	rateLimitLine struct {
		Info *struct {
			Status   string `json:"status"`
			ResetsAt int64  `json:"resetsAt"`
			Windows  struct {
				FiveHour rateWindow `json:"five_hour"`
				SevenDay rateWindow `json:"seven_day"`
			} `json:"unifiedWindows"`
		} `json:"rate_limit_info"`
	}
	resultLine struct {
		IsError    bool     `json:"is_error"`
		Result     string   `json:"result"`
		Errors     []string `json:"errors"`
		NumTurns   int      `json:"num_turns"`
		DurationMS int64    `json:"duration_ms"`
		TotalCost  float64  `json:"total_cost_usd"`
		Usage      struct {
			Input         int64 `json:"input_tokens"`
			Output        int64 `json:"output_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
		ModelUsage map[string]struct {
			Input         int64 `json:"inputTokens"`
			Output        int64 `json:"outputTokens"`
			CacheRead     int64 `json:"cacheReadInputTokens"`
			CacheCreation int64 `json:"cacheCreationInputTokens"`
		} `json:"modelUsage"`
	}
)

// Feed processa uma linha e devolve os eventos que ela gerou.
func (p *Parser) Feed(raw []byte) ([]runtime.Event, error) {
	var l line
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, fmt.Errorf("stream-json inválido: %w", err)
	}
	if l.Type == "" {
		return nil, errors.New("stream-json: evento sem type")
	}
	// Eventos de subagentes (parent_tool_use_id != null) não entram no fluxo
	// principal nesta fase.
	if l.ParentToolUseID != nil && *l.ParentToolUseID != "" {
		return nil, nil
	}
	switch l.Type {
	case "system":
		return p.system(l, raw)
	case "stream_event":
		return p.stream(l)
	case "assistant":
		return p.assistant(l)
	case "user":
		return p.user(l)
	case "rate_limit_event":
		return p.rateLimit(raw)
	case "result":
		return nil, p.result(l, raw)
	}
	return nil, nil // tipo novo: ignorado (tolerância a versões futuras)
}

func (p *Parser) system(l line, raw []byte) ([]runtime.Event, error) {
	switch l.Subtype {
	case "init":
		if l.SessionID == "" {
			return nil, errors.New("stream-json: system/init sem session_id")
		}
		var in initLine
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, fmt.Errorf("stream-json: system/init: %w", err)
		}
		// Todo init é checado, não só o primeiro: conectores chegam depois.
		if err := p.check(in); err != nil {
			return nil, err
		}
		if p.started {
			return nil, nil
		}
		p.started, p.session = true, l.SessionID
		return []runtime.Event{{Kind: runtime.KindRunStarted, Started: &runtime.RunStarted{
			SessionID: l.SessionID, Model: in.Model, CLIVersion: in.Version,
		}}}, nil
	case "permission_denied":
		var d permissionDenied
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, fmt.Errorf("stream-json: permission_denied: %w", err)
		}
		return []runtime.Event{{Kind: runtime.KindPermissionDenied, Denied: &runtime.Denial{
			Tool: d.ToolName, Reason: truncate(d.DecisionReason, 300),
		}}}, nil
	}
	return nil, nil
}

func (p *Parser) check(in initLine) error {
	if p.expect == nil {
		return nil
	}
	if p.expect.Tools != nil {
		for _, t := range in.Tools {
			if !slices.Contains(p.expect.Tools, t) {
				return fmt.Errorf("%w: ferramenta %q", ErrUnexpectedCapability, truncate(t, 100))
			}
		}
	}
	if p.expect.MCPServers != nil {
		for _, s := range in.MCPServers {
			if !slices.Contains(p.expect.MCPServers, s.Name) {
				return fmt.Errorf("%w: servidor MCP %q", ErrUnexpectedCapability, truncate(s.Name, 100))
			}
		}
	}
	return nil
}

func (p *Parser) stream(l line) ([]runtime.Event, error) {
	var ev streamEvent
	if err := json.Unmarshal(l.Event, &ev); err != nil {
		return nil, fmt.Errorf("stream-json: stream_event: %w", err)
	}
	if ev.Type == "content_block_delta" && ev.Delta.Type == "text_delta" && ev.Delta.Text != "" {
		return []runtime.Event{{Kind: runtime.KindTextDelta, Text: ev.Delta.Text}}, nil
	}
	return nil, nil // thinking, json parcial de ferramenta etc.: não vão para a UI agora
}

// assistant traz a mensagem completa; usamos só os tool_use (o texto já veio
// em deltas). O input completo só existe aqui, não no content_block_start.
func (p *Parser) assistant(l line) ([]runtime.Event, error) {
	var m message
	if err := json.Unmarshal(l.Message, &m); err != nil {
		return nil, fmt.Errorf("stream-json: assistant: %w", err)
	}
	var out []runtime.Event
	for _, c := range m.Content {
		if c.Type != "tool_use" || c.ID == "" || p.toolSeen[c.ID] {
			continue
		}
		p.toolSeen[c.ID] = true
		out = append(out, runtime.Event{Kind: runtime.KindToolCallStarted, Tool: &runtime.ToolCall{
			ID: c.ID, Name: c.Name, Input: truncate(string(c.Input), maxToolInput),
		}})
	}
	return out, nil
}

func (p *Parser) user(l line) ([]runtime.Event, error) {
	var m message
	if err := json.Unmarshal(l.Message, &m); err != nil {
		// Mensagens de usuário com content em string (eco do prompt) são válidas e ignoradas.
		return nil, nil //nolint:nilerr // formato alternativo legítimo, não é erro
	}
	var out []runtime.Event
	for _, c := range m.Content {
		if c.Type != "tool_result" {
			continue
		}
		out = append(out, runtime.Event{Kind: runtime.KindToolCallFinished, Tool: &runtime.ToolCall{
			ID: c.ToolUseID, Output: truncate(resultText(c.Content), maxToolOutput), IsError: c.IsError,
		}})
	}
	return out, nil
}

// resultText aceita content como string ou lista de blocos {type:text}.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, x := range blocks {
		if x.Type == "text" {
			b.WriteString(x.Text)
		}
	}
	return b.String()
}

func (p *Parser) rateLimit(raw []byte) ([]runtime.Event, error) {
	var r rateLimitLine
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("stream-json: rate_limit_event: %w", err)
	}
	if r.Info == nil {
		return nil, nil
	}
	rl := &runtime.RateLimit{
		Status: r.Info.Status, FiveHour: r.Info.Windows.FiveHour.Utilization, SevenDay: r.Info.Windows.SevenDay.Utilization,
		ResetsAt:         unixTime(r.Info.ResetsAt),
		FiveHourResetsAt: unixTime(r.Info.Windows.FiveHour.ResetsAt),
		SevenDayResetsAt: unixTime(r.Info.Windows.SevenDay.ResetsAt),
	}
	return []runtime.Event{{Kind: runtime.KindRateLimit, RateLimit: rl}}, nil
}

// unixTime converte segundos Unix; 0 (campo ausente) vira o tempo zero.
func unixTime(s int64) time.Time {
	if s <= 0 {
		return time.Time{}
	}
	return time.Unix(s, 0).UTC()
}

func (p *Parser) result(l line, raw []byte) error {
	if l.SessionID == "" || l.Subtype == "" {
		return errors.New("stream-json: result sem session_id ou subtype")
	}
	var r resultLine
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("stream-json: result: %w", err)
	}
	f := &runtime.RunFinished{
		Status: runtime.StatusCompleted, SessionID: l.SessionID, Result: r.Result,
		CostUSD: r.TotalCost, NumTurns: r.NumTurns, DurationMS: r.DurationMS,
	}
	// modelUsage soma todos os modelos e vem preenchido mesmo quando usage
	// está zerado (golden budget.jsonl); usage é o plano B.
	for _, m := range r.ModelUsage {
		f.Usage.InputTokens += m.Input
		f.Usage.OutputTokens += m.Output
		f.Usage.CacheReadTokens += m.CacheRead
		f.Usage.CacheCreationTokens += m.CacheCreation
	}
	if len(r.ModelUsage) == 0 {
		f.Usage = runtime.Usage{InputTokens: r.Usage.Input, OutputTokens: r.Usage.Output,
			CacheReadTokens: r.Usage.CacheRead, CacheCreationTokens: r.Usage.CacheCreation}
	}
	if l.Subtype != "success" || r.IsError {
		f.Status = runtime.StatusFailed
		f.Error = "o CLI terminou com " + truncate(l.Subtype, 60)
		if len(r.Errors) > 0 {
			f.Error += ": " + truncate(r.Errors[0], 200)
		}
	}
	if p.session == "" {
		p.session = l.SessionID
	}
	p.finished = f
	return nil
}

// truncate corta em n bytes sem quebrar UTF-8.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

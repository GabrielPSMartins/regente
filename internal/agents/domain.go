package agents

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Erros de domínio.
var (
	ErrNotFound     = errors.New("agente não encontrado")
	ErrForbidden    = errors.New("agente pertence a outra pessoa")
	ErrBusy         = errors.New("o agente está executando: cancele a resposta antes de apagar")
	ErrNameConflict = errors.New("você já tem um agente com esse nome")
)

// Limites e padrões.
const (
	MaxNameLen         = 64
	MaxDescriptionLen  = 500
	MaxInstructionsLen = 32 << 10
	DefaultMaxTurns    = 20
	MaxMaxTurns        = 100
	DefaultMaxDuration = 15 * time.Minute
	MinMaxDuration     = time.Minute
	MaxMaxDuration     = 2 * time.Hour
	DefaultModel       = "sonnet"
)

// Aliases do CLI (claude --help, 2.1.340) ou nome completo de modelo.
var modelPattern = regexp.MustCompile(`^(fable|opus|sonnet|haiku|claude-[a-z0-9][a-z0-9.-]{2,62})$`)

// validEffort aceita os níveis de --effort (claude --help, 2.1.340). Vazio =
// padrão do CLI. É uma função, e não um map de pacote, para não haver estado
// global mutável (regra 3 do CLAUDE.md).
func validEffort(e string) bool {
	switch e {
	case "", "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

// Ferramentas do CLI que um agente pode receber. Ter a ferramenta não libera
// nada: cada chamada ainda passa pela política (ADR-021).
func validTool(t string) bool {
	switch t {
	case "Read", "Write", "Edit", "Glob", "Grep", "Bash", "WebFetch":
		return true
	}
	return false
}

// Agent é a definição de um agente. Skills e servidores MCP entram nas fases
// 6 e 7; a política fica no módulo policy.
type Agent struct {
	ID           string        `json:"id"`
	Owner        string        `json:"owner"`
	Name         string        `json:"name"`
	Description  string        `json:"description"`
	Model        string        `json:"model"`
	Effort       string        `json:"effort,omitempty"`
	Instructions string        `json:"instructions"`
	Tools        []string      `json:"tools"` // vazio: só conversa
	MaxTurns     int           `json:"max_turns"`
	MaxDuration  time.Duration `json:"-"`
	CreatedAt    time.Time     `json:"created_at"`
	UpdatedAt    time.Time     `json:"updated_at"`
}

// Spec são os campos editáveis de um agente.
type Spec struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Model        string   `json:"model"`
	Effort       string   `json:"effort"`
	Instructions string   `json:"instructions"`
	Tools        []string `json:"tools"`
	MaxTurns     int      `json:"max_turns"`
	MaxDurationS int      `json:"max_duration_s"`
}

// ValidationError lista todos os problemas de uma Spec.
type ValidationError struct{ Problems []string }

func (e *ValidationError) Error() string {
	return "agente inválido: " + strings.Join(e.Problems, "; ")
}

// normalize aplica padrões e valida.
func (s Spec) normalize() (Spec, error) {
	s.Name = strings.TrimSpace(s.Name)
	s.Description = strings.TrimSpace(s.Description)
	if s.Model == "" {
		s.Model = DefaultModel
	}
	if s.MaxTurns == 0 {
		s.MaxTurns = DefaultMaxTurns
	}
	if s.MaxDurationS == 0 {
		s.MaxDurationS = int(DefaultMaxDuration / time.Second)
	}

	var p []string
	if n := utf8.RuneCountInString(s.Name); n == 0 || n > MaxNameLen || strings.ContainsFunc(s.Name, isControl) {
		p = append(p, fmt.Sprintf("nome obrigatório, até %d caracteres, sem caracteres de controle", MaxNameLen))
	}
	if utf8.RuneCountInString(s.Description) > MaxDescriptionLen {
		p = append(p, fmt.Sprintf("descrição com mais de %d caracteres", MaxDescriptionLen))
	}
	if !modelPattern.MatchString(s.Model) {
		p = append(p, "modelo inválido: use fable, opus, sonnet, haiku ou um nome completo claude-...")
	}
	if !validEffort(s.Effort) {
		p = append(p, "esforço inválido: low, medium, high, xhigh ou max")
	}
	if len(s.Instructions) > MaxInstructionsLen || !utf8.ValidString(s.Instructions) {
		p = append(p, "instruções com mais de 32 KiB ou UTF-8 inválido")
	}
	s.Tools = slices.Compact(slices.Sorted(slices.Values(s.Tools)))
	if s.Tools == nil {
		s.Tools = []string{}
	}
	if slices.ContainsFunc(s.Tools, func(t string) bool { return !validTool(t) }) {
		p = append(p, "ferramenta inválida: use Read, Write, Edit, Glob, Grep, Bash ou WebFetch")
	}
	if s.MaxTurns < 1 || s.MaxTurns > MaxMaxTurns {
		p = append(p, fmt.Sprintf("max_turns entre 1 e %d", MaxMaxTurns))
	}
	if d := time.Duration(s.MaxDurationS) * time.Second; d < MinMaxDuration || d > MaxMaxDuration {
		p = append(p, "max_duration_s entre 60 e 7200")
	}
	if len(p) > 0 {
		return Spec{}, &ValidationError{Problems: p}
	}
	return s, nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

func (a *Agent) apply(s Spec) {
	a.Name, a.Description, a.Model, a.Effort = s.Name, s.Description, s.Model, s.Effort
	a.Instructions, a.Tools, a.MaxTurns = s.Instructions, s.Tools, s.MaxTurns
	a.MaxDuration = time.Duration(s.MaxDurationS) * time.Second
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read nunca falha (Go 1.24+)
	return hex.EncodeToString(b[:])
}

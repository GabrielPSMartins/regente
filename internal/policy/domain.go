package policy

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Erros de domínio.
var (
	ErrAgentNotFound = errors.New("agente não encontrado")
	ErrForbidden     = errors.New("o agente pertence a outra pessoa")
	ErrRuleNotFound  = errors.New("regra não encontrada")
	ErrRuleConflict  = errors.New("já existe uma regra para essa ferramenta e escopo")
	ErrTooManyRules  = errors.New("limite de 200 regras por agente")
	ErrInvalidRule   = errors.New("regra inválida: confira ferramenta, escopo e decisão")
	ErrInvalidLevel  = errors.New("nível inválido: use ask ou workspace")
)

// MaxRules limita as regras de um agente.
const MaxRules = 200

const maxScopeLen = 500

// Decision é o resultado da política.
type Decision string

// Decisões, da mais à menos restritiva.
const (
	Deny  Decision = "deny"
	Ask   Decision = "ask"
	Allow Decision = "allow"
)

func (d Decision) rank() int {
	switch d {
	case Allow:
		return 1
	case Ask:
		return 2
	}
	return 3 // deny e qualquer valor desconhecido
}

// Level é o que acontece quando nenhuma regra casa.
type Level string

// Níveis de um agente.
const (
	LevelAsk       Level = "ask"       // pergunta tudo
	LevelWorkspace Level = "workspace" // libera arquivos do workspace e pergunta o resto
)

func (l Level) valid() bool { return l == LevelAsk || l == LevelWorkspace }

// Rule é uma regra de um agente. Tool é um nome exato ou, para MCP, um
// prefixo terminado em "*" (mcp__github__*). Scope vazio casa tudo.
type Rule struct {
	ID        string    `json:"id"`
	AgentID   string    `json:"agent_id"`
	Tool      string    `json:"tool"`
	Scope     string    `json:"scope"`
	Decision  Decision  `json:"decision"`
	CreatedAt time.Time `json:"created_at"`
}

// Policy é a política completa de um agente.
type Policy struct {
	Level Level  `json:"level"`
	Rules []Rule `json:"rules"`
}

// Verdict é a decisão com a explicação (vai para a auditoria e o simulador).
type Verdict struct {
	Decision Decision `json:"decision"`
	Reason   string   `json:"reason"`
	RuleID   string   `json:"rule_id,omitempty"` // regra que decidiu, se houve
}

type kind int

const (
	kindUnknown kind = iota
	kindRead
	kindWrite
	kindCommand
	kindWeb
	kindMCP
)

var (
	mcpTool    = regexp.MustCompile(`^mcp__[A-Za-z0-9_-]{1,120}$`)
	mcpPattern = regexp.MustCompile(`^mcp__[A-Za-z0-9-]+(_[A-Za-z0-9-]+)*__[A-Za-z0-9_-]*\*?$`)
	// simpleCommand: só palavras com caracteres sem significado para o shell.
	// Fora disso (aspas, $, ;, |, >, *, ~, quebra de linha...) nenhuma regra
	// libera o comando (ADR-019).
	simpleCommand = regexp.MustCompile(`^[A-Za-z0-9_./:@%+,-]+( [A-Za-z0-9_./:@%+,=-]+)*$`)
	simpleBraces  = regexp.MustCompile(`\{[A-Za-z0-9_*-]+(,[A-Za-z0-9_*-]+)*\}`)
	hostPattern   = regexp.MustCompile(`^(\*\.)?[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
)

func kindOf(tool string) kind {
	switch tool {
	case "Read", "Glob", "Grep":
		return kindRead
	case "Write", "Edit", "NotebookEdit":
		return kindWrite
	case "Bash":
		return kindCommand
	case "WebFetch":
		return kindWeb
	}
	if mcpTool.MatchString(tool) {
		return kindMCP
	}
	return kindUnknown
}

// validate confere uma regra nova.
func (r Rule) validate() error {
	if r.Decision != Allow && r.Decision != Ask && r.Decision != Deny {
		return ErrInvalidRule
	}
	if len(r.Scope) > maxScopeLen || !utf8.ValidString(r.Scope) || strings.ContainsFunc(r.Scope, func(c rune) bool { return c < 0x20 }) ||
		r.Scope != strings.TrimSpace(r.Scope) {
		return ErrInvalidRule
	}
	if strings.HasPrefix(r.Tool, "mcp__") {
		if !mcpPattern.MatchString(r.Tool) || r.Scope != "" { // entrada de MCP não tem escopo conhecido
			return ErrInvalidRule
		}
		return nil
	}
	var ok bool
	switch kindOf(r.Tool) {
	case kindRead, kindWrite:
		ok = r.Scope == "" || (path.Clean(r.Scope) == r.Scope && !path.IsAbs(r.Scope) && r.Scope != ".." && !strings.HasPrefix(r.Scope, "../"))
		if ok {
			_, err := path.Match(strings.ReplaceAll(r.Scope, "**", "x"), "")
			ok = err == nil
		}
	case kindCommand:
		ok = r.Scope == "" || simpleCommand.MatchString(strings.TrimSuffix(r.Scope, " *"))
	case kindWeb:
		ok = r.Scope == "" || hostPattern.MatchString(r.Scope)
	default:
		ok = false
	}
	if !ok {
		return ErrInvalidRule
	}
	return nil
}

// action é uma chamada de ferramenta já interpretada.
type action struct {
	kind   kind
	tool   string
	target string // caminho relativo ao workspace, comando ou domínio
	simple bool   // comando sem metacaracteres de shell
}

// PathResolver converte o caminho pedido em caminho relativo ao workspace,
// com links simbólicos resolvidos. Erro = fora do workspace ou duvidoso.
type PathResolver func(p string) (rel string, err error)

// parse interpreta a entrada da ferramenta. problem não vazio = negar.
func parse(tool string, input json.RawMessage, resolve PathResolver) (a action, problem string) {
	a = action{kind: kindOf(tool), tool: tool}
	// Mapa, e não struct: encoding/json casa campos de struct sem diferenciar
	// maiúsculas, e o CLI diferencia. "File_Path" não pode valer por "file_path".
	var in map[string]any
	if err := json.Unmarshal(input, &in); err != nil || in == nil {
		return a, "entrada da ferramenta malformada"
	}
	str := func(k string) (string, bool) { s, ok := in[k].(string); return s, ok && s != "" }

	switch a.kind {
	case kindRead, kindWrite:
		key, required := "file_path", true
		switch tool {
		case "Glob", "Grep":
			key, required = "path", false // ausente = diretório de trabalho
		case "NotebookEdit":
			key = "notebook_path"
		}
		p, ok := str(key)
		if !ok {
			if _, present := in[key]; required || present {
				return a, "caminho ausente ou inválido"
			}
			p = "."
		}
		// O padrão de busca também pode apontar para fora.
		for _, k := range []string{"pattern", "glob"} {
			if s, ok := str(k); ok && (k == "glob" || tool == "Glob") && escapes(s) {
				return a, "padrão de busca sai do workspace"
			}
		}
		rel, err := resolve(p)
		if err != nil {
			return a, "caminho fora do workspace"
		}
		a.target = rel
		if a.kind == kindWrite && protected(rel) {
			return a, "escrita em arquivo de configuração protegido (.claude, .mcp.json, .git)"
		}
	case kindCommand:
		c, ok := str("command")
		if !ok {
			return a, "comando ausente"
		}
		a.target, a.simple = c, simpleCommand.MatchString(c)
		for k := range in {
			switch k {
			case "command", "description", "timeout", "run_in_background":
			default: // ex.: desligar sandbox. Opção que não conhecemos pede pessoa.
				a.simple = false
			}
		}
	case kindWeb:
		raw, _ := str("url")
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
			return a, "URL inválida"
		}
		a.target = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	case kindMCP, kindUnknown:
	}
	return a, ""
}

// escapes informa se um padrão de busca pode sair do workspace. Chaves só
// com alternativas simples (*.{ts,tsx}): "{.,x}{.,y}/etc" se expande em "../etc".
func escapes(pattern string) bool {
	p := simpleBraces.ReplaceAllString(pattern, "x")
	return path.IsAbs(p) || strings.HasPrefix(p, "~") || strings.Contains(p, "..") || strings.ContainsAny(p, `\{}`)
}

// protected: o CLI lê hooks e servidores MCP desses arquivos, e o git
// executa hooks. EqualFold cobre sistemas de arquivos que ignoram a caixa.
func protected(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		for _, p := range []string{".claude", ".mcp.json", ".git"} {
			if strings.EqualFold(part, p) {
				return true
			}
		}
	}
	return false
}

// matches informa se a regra casa com a ação.
func (r Rule) matches(a action) bool {
	if prefix, ok := strings.CutSuffix(r.Tool, "*"); ok {
		if !strings.HasPrefix(a.tool, prefix) {
			return false
		}
	} else if r.Tool != a.tool {
		return false
	}
	if r.Scope == "" {
		return true
	}
	switch a.kind {
	case kindRead, kindWrite:
		return globMatch(strings.Split(r.Scope, "/"), strings.Split(a.target, "/"))
	case kindCommand:
		if a.simple {
			return commandMatch(r.Scope, a.target)
		}
		// Comando composto: regra de allow não chega aqui (decide a barra);
		// para negar ou perguntar, procura o comando em cada parte.
		for _, seg := range strings.FieldsFunc(a.target, func(c rune) bool { return strings.ContainsRune(";&|()`\n{}", c) }) {
			if commandMatch(r.Scope, strings.Join(strings.Fields(seg), " ")) {
				return true
			}
		}
		return false
	case kindWeb:
		if suffix, ok := strings.CutPrefix(r.Scope, "*"); ok {
			return strings.HasSuffix(a.target, suffix)
		}
		return r.Scope == a.target
	case kindMCP, kindUnknown:
	}
	return false
}

func commandMatch(scope, command string) bool {
	if prefix, ok := strings.CutSuffix(scope, " *"); ok {
		return command == prefix || strings.HasPrefix(command, prefix+" ")
	}
	return command == scope
}

// globMatch casa por segmento; "**" vale zero ou mais segmentos.
// Programação dinâmica: custo len(pat)*len(name), sem explosão com vários "**".
func globMatch(pat, name []string) bool {
	prev := make([]bool, len(name)+1)
	prev[0] = true
	for _, p := range pat {
		cur := make([]bool, len(name)+1)
		cur[0] = p == "**" && prev[0]
		for j, n := range name {
			if p == "**" {
				cur[j+1] = prev[j+1] || cur[j]
			} else if prev[j] {
				cur[j+1], _ = path.Match(p, n)
			}
		}
		prev = cur
	}
	return prev[len(name)]
}

// decide aplica a política: travas fixas, depois a regra mais restritiva
// que casar, depois o nível do agente.
func (p Policy) decide(tool string, input json.RawMessage, resolve PathResolver) Verdict {
	a, problem := parse(tool, input, resolve)
	if problem != "" {
		return Verdict{Decision: Deny, Reason: problem}
	}
	var best *Rule
	for i := range p.Rules {
		r := &p.Rules[i]
		if a.kind == kindCommand && !a.simple && r.Decision == Allow {
			continue
		}
		if r.matches(a) && (best == nil || r.Decision.rank() > best.Decision.rank()) {
			best = r
		}
	}
	switch {
	case best != nil:
		return Verdict{Decision: best.Decision, Reason: "regra do agente", RuleID: best.ID}
	case a.kind == kindUnknown:
		return Verdict{Decision: Deny, Reason: "ferramenta desconhecida"}
	case p.Level == LevelWorkspace && (a.kind == kindRead || a.kind == kindWrite):
		return Verdict{Decision: Allow, Reason: "arquivo dentro do workspace"}
	case a.kind == kindCommand && !a.simple:
		return Verdict{Decision: Ask, Reason: "comando composto ou com opção especial sempre pergunta"}
	}
	return Verdict{Decision: Ask, Reason: "nenhuma regra libera esta ação"}
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read nunca falha (Go 1.24+)
	return hex.EncodeToString(b[:])
}

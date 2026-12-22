package policy

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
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

// Limites das entradas, que vêm do modelo. Acima deles a resposta é negar:
// truncar poderia esconder o trecho que uma regra negaria.
const (
	maxScopeLen   = 500
	maxDoubleStar = 4
	maxPathLen    = 4096
	maxCommandLen = 16 << 10
)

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
	// Target é o que foi avaliado: caminho real (no Glob, com o início do
	// padrão), comando ou domínio.
	Target string `json:"-"`
}

type kind int

const (
	kindUnknown kind = iota
	kindRead
	kindSearch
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
	numericHost   = regexp.MustCompile(`(^|\.)([0-9]+|0x[0-9a-f]*)$`) // termina em número: o cliente lê como IPv4
	hostPattern   = regexp.MustCompile(`^(\*\.)?[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
)

func kindOf(tool string) kind {
	switch tool {
	case "Read":
		return kindRead
	case "Glob", "Grep":
		return kindSearch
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
		ok = r.Scope == "" || validGlob(r.Scope)
	case kindSearch:
		// Uma busca alcança tudo abaixo de onde começa, então o escopo é
		// sempre uma pasta inteira.
		dir, isDir := strings.CutSuffix(r.Scope, "/**")
		ok = r.Scope == "" || (isDir && validGlob(dir) && !strings.ContainsAny(dir, "*?"))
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

// validGlob aceita caminhos relativos limpos com "*", "?" e "**" (este só
// como segmento inteiro). Classes ([...]) e escapes ficam de fora: um padrão
// que não casa como a pessoa espera é uma negação que não nega.
func validGlob(g string) bool {
	if g == "" || path.Clean(g) != g || path.IsAbs(g) || strings.ContainsAny(g, `[]\`) {
		return false
	}
	stars := 0
	for _, seg := range strings.Split(g, "/") {
		if seg == "**" {
			stars++
		} else if seg == ".." || strings.Contains(seg, "**") {
			return false
		}
	}
	return stars <= maxDoubleStar
}

// action é uma chamada de ferramenta já interpretada.
type action struct {
	kind   kind
	tool   string
	target string // caminho relativo ao workspace (nas buscas, a pasta inicial), comando ou domínio
	// parts são os comandos de um comando composto, para achar negações.
	parts []string
	// noAllow: nenhuma regra libera (comando composto, IPv6...); no máximo pergunta.
	noAllow bool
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
	case kindRead, kindSearch, kindWrite:
		key := pathKey(tool)
		p, ok := str(key)
		if !ok {
			if _, present := in[key]; a.kind != kindSearch || present {
				return a, "caminho ausente ou inválido"
			}
			p = "." // busca sem caminho parte do diretório de trabalho
		}
		// O filtro do Grep e o padrão do Glob também podem apontar para fora.
		for _, k := range []string{"pattern", "glob"} {
			if s, ok := str(k); ok && (k == "glob" || tool == "Glob") && escapes(s) {
				return a, "padrão de busca sai do workspace"
			}
		}
		if suspicious(p) { // antes de juntar o padrão: depois, a ponta vira meio
			return a, "caminho ambíguo: use um caminho direto, sem .."
		}
		if s, ok := str("pattern"); ok && tool == "Glob" {
			if padded(s) {
				return a, "padrão de busca ambíguo"
			}
			p += "/" + literalPrefix(s) // "fora/*" parte de "fora": resolve os links também
		}
		rel, err := resolve(p)
		if err != nil {
			return a, "caminho fora do workspace"
		}
		a.target = rel
		if a.kind == kindWrite && protected(rel) {
			return a, "escrita em arquivo de configuração protegido (.claude, .mcp.json, .git, HEAD)"
		}
	case kindCommand:
		c, ok := str("command")
		if !ok {
			return a, "comando ausente"
		}
		if len(c) > maxCommandLen {
			return a, "comando grande demais"
		}
		a.target, a.noAllow = c, !simpleCommand.MatchString(c)
		if a.noAllow {
			for _, seg := range strings.FieldsFunc(c, func(r rune) bool { return strings.ContainsRune(";&|()<>`\n{}", r) }) {
				a.parts = append(a.parts, strings.Join(strings.Fields(seg), " "))
			}
		}
		for k, v := range in {
			switch {
			case k == "command", k == "description", k == "timeout", k == "run_in_background":
			case k == "dangerouslyDisableSandbox" && v == false: // o CLI manda o padrão explícito (spike §12)
			default: // ex.: desligar sandbox. Opção que não conhecemos pede pessoa.
				a.noAllow = true
				a.parts = append(a.parts, c)
			}
		}
	case kindWeb:
		raw, _ := str("url")
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
			return a, "URL inválida"
		}
		a.target = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		ip, err := netip.ParseAddr(a.target)
		switch {
		case err == nil && ip.Is4():
		case err == nil: // IPv6 tem muitas grafias e não cabe numa regra
			a.noAllow = true
		case !hostPattern.MatchString(a.target) || strings.HasPrefix(a.target, "*") || numericHost.MatchString(a.target):
			// O cliente converteria "ｅvil.com" em evil.com e 127.1 em 127.0.0.1,
			// e a regra que nega o destino não casaria.
			return a, "domínio em grafia não canônica"
		}
	case kindMCP, kindUnknown:
	}
	return a, ""
}

// pathKey é o campo da entrada que guarda o caminho; vazio se não há.
func pathKey(tool string) string {
	switch kindOf(tool) {
	case kindRead, kindWrite:
		if tool == "NotebookEdit" {
			return "notebook_path"
		}
		return "file_path"
	case kindSearch:
		return "path"
	case kindCommand, kindWeb, kindMCP, kindUnknown:
	}
	return ""
}

// suspicious recusa caminhos que o CLI pode ler diferente de nós: ".." depois
// de um link simbólico depende de quem resolve primeiro, e espaços nas pontas
// podem ser cortados (" /etc/passwd").
func suspicious(p string) bool {
	if len(p) > maxPathLen || padded(p) {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// padded: espaço nas pontas, inclusive U+FEFF, que o trim do JavaScript corta
// e o TrimSpace do Go não.
func padded(s string) bool {
	return s != strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' })
}

// literalPrefix devolve os segmentos do padrão antes do primeiro curinga.
func literalPrefix(pattern string) string {
	var out []string
	for _, seg := range strings.Split(pattern, "/") {
		if strings.ContainsAny(seg, "*?[{!(") {
			break
		}
		out = append(out, seg)
	}
	return strings.Join(out, "/")
}

// escapes informa se um padrão de busca pode sair do workspace. Chaves só
// com alternativas simples (*.{ts,tsx}): "{.,x}{.,y}/etc" se expande em "../etc".
func escapes(pattern string) bool {
	p := simpleBraces.ReplaceAllString(pattern, "x")
	return path.IsAbs(p) || strings.HasPrefix(p, "~") || strings.Contains(p, "..") || strings.ContainsAny(p, `\{}`)
}

// protected: o CLI lê hooks e servidores MCP desses arquivos, e o git
// executa hooks. HEAD: uma pasta com HEAD, config, objects e refs já é um
// repositório para o git, e o config dele executa programas até com
// `git status`; sem HEAD, não é. EqualFold cobre sistemas de arquivos que
// ignoram a caixa.
func protected(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		for _, p := range []string{".claude", ".mcp.json", ".git", "HEAD"} {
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
		if !a.noAllow {
			return commandMatch(r.Scope, a.target)
		}
		return slices.ContainsFunc(a.parts, func(c string) bool { return commandMatch(r.Scope, c) })
	case kindSearch:
		return under(a.target, strings.TrimSuffix(r.Scope, "/**"))
	case kindWeb:
		if suffix, ok := strings.CutPrefix(r.Scope, "*"); ok {
			return strings.HasSuffix(a.target, suffix)
		}
		return r.Scope == a.target
	case kindMCP, kindUnknown:
	}
	return false
}

// under informa se p é dir ou está dentro dele. "." é o workspace inteiro.
func under(p, dir string) bool {
	return dir == "." || p == dir || strings.HasPrefix(p, dir+"/")
}

// reaches: a busca parte de cima da pasta da regra e passa por ela.
func (r Rule) reaches(a action) bool {
	return a.kind == kindSearch && r.Tool == a.tool && r.Scope != "" && under(strings.TrimSuffix(r.Scope, "/**"), a.target)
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
	v := p.judge(a)
	v.Target = a.target
	return v
}

func (p Policy) judge(a action) Verdict {
	var best, crossed *Rule
	for i := range p.Rules {
		r := &p.Rules[i]
		if r.Decision == Allow && a.noAllow {
			continue
		}
		if r.Decision != Allow && r.reaches(a) {
			crossed = r
		}
		if r.matches(a) && (best == nil || r.Decision.rank() > best.Decision.rank()) {
			best = r
		}
	}
	switch {
	case crossed != nil && (best == nil || best.Decision == Allow):
		return Verdict{Decision: Ask, Reason: "a busca passa por uma pasta restrita por regra", RuleID: crossed.ID}
	case best != nil:
		return Verdict{Decision: best.Decision, Reason: "regra do agente", RuleID: best.ID}
	case a.kind == kindUnknown:
		return Verdict{Decision: Deny, Reason: "ferramenta desconhecida"}
	case p.Level == LevelWorkspace && (a.kind == kindRead || a.kind == kindSearch || a.kind == kindWrite):
		return Verdict{Decision: Allow, Reason: "arquivo dentro do workspace"}
	case a.kind == kindCommand && a.noAllow:
		return Verdict{Decision: Ask, Reason: "comando composto ou com opção especial sempre pergunta"}
	}
	return Verdict{Decision: Ask, Reason: "nenhuma regra libera esta ação"}
}

// suggest devolve o escopo da menor regra allow que liberaria exatamente esta
// ação. ok falso: nenhuma regra a liberaria (comando composto, regra ask ou
// deny que vence, nome de arquivo com curinga...).
func (p Policy) suggest(tool string, input json.RawMessage, resolve PathResolver) (scope string, ok bool) {
	a, problem := parse(tool, input, resolve)
	if problem != "" || a.noAllow {
		return "", false
	}
	switch a.kind {
	case kindRead, kindWrite:
		if strings.ContainsAny(a.target, "*?") { // viraria um padrão mais amplo que o arquivo
			return "", false
		}
		scope = a.target
	case kindSearch:
		if a.target != "." {
			scope = a.target + "/**"
		}
	case kindCommand, kindWeb:
		scope = a.target
	case kindMCP: // sem escopo conhecido: a regra vale para a ferramenta
	case kindUnknown:
		return "", false
	}
	r := Rule{Tool: tool, Scope: scope, Decision: Allow}
	if r.validate() != nil {
		return "", false
	}
	with := Policy{Level: p.Level, Rules: append(slices.Clone(p.Rules), r)}
	return scope, with.decide(tool, input, resolve).Decision == Allow
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read nunca falha (Go 1.24+)
	return hex.EncodeToString(b[:])
}

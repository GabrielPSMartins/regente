package policy

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/db"
	"github.com/GabrielPSMartins/regente/migrations"
)

// workspace cria <root>/a1 com um arquivo, um link para fora e um link quebrado.
func workspace(t *testing.T) DirWorkspaces {
	t.Helper()
	root := t.TempDir()
	ws := filepath.Join(root, "a1")
	outside := filepath.Join(root, "segredos")
	for _, d := range []string{filepath.Join(ws, "src"), outside, filepath.Join(ws, ".git", "hooks")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{
		"fora": outside, "quebrado": filepath.Join(outside, "novo"), "dentro": filepath.Join(ws, "src"), "disfarce": filepath.Join(ws, ".git"),
	} {
		if err := os.Symlink(to, filepath.Join(ws, link)); err != nil {
			t.Fatal(err)
		}
	}
	return DirWorkspaces{Dir: root}
}

func input(t *testing.T, kv ...string) json.RawMessage {
	t.Helper()
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecide(t *testing.T) {
	ws := workspace(t)
	resolve := func(p string) (string, error) { return ws.Resolve("a1", p) }
	abs := filepath.Join(ws.Dir, "a1", "src", "x.go")
	file := func(p string) json.RawMessage { return input(t, "file_path", p) }
	cmd := func(c string) json.RawMessage { return input(t, "command", c) }
	rule := func(tool, scope string, d Decision) Rule {
		r := Rule{ID: tool + "|" + scope + "|" + string(d), Tool: tool, Scope: scope, Decision: d}
		if err := r.validate(); err != nil {
			t.Fatalf("regra de teste inválida: %+v", r)
		}
		return r
	}
	allowAll := []Rule{rule("Read", "", Allow), rule("Write", "", Allow), rule("Bash", "", Allow), rule("Glob", "", Allow), rule("WebFetch", "", Allow)}
	goTest := []Rule{rule("Bash", "go test ./...", Allow), rule("Bash", "git *", Allow), rule("Bash", "git push *", Deny)}

	noSecrets := []Rule{rule("Grep", "secrets/**", Deny), rule("Glob", "secrets/**", Deny)}
	web := []Rule{rule("WebFetch", "", Allow), rule("WebFetch", "evil.com", Deny), rule("WebFetch", "127.0.0.1", Deny)}

	for _, tc := range []struct {
		name  string
		level Level
		rules []Rule
		tool  string
		in    json.RawMessage
		want  Decision
	}{
		// Nível, sem regras.
		{"ask pergunta leitura", LevelAsk, nil, "Read", file("src/x.go"), Ask},
		{"workspace libera leitura", LevelWorkspace, nil, "Read", file("src/x.go"), Allow},
		{"workspace libera caminho absoluto de dentro", LevelWorkspace, nil, "Write", file(abs), Allow},
		{"workspace libera link interno", LevelWorkspace, nil, "Read", file("dentro/x.go"), Allow},
		{"workspace pergunta comando", LevelWorkspace, nil, "Bash", cmd("ls"), Ask},
		{"workspace pergunta web", LevelWorkspace, nil, "WebFetch", input(t, "url", "https://go.dev"), Ask},
		{"workspace pergunta mcp", LevelWorkspace, nil, "mcp__github__get_pr", input(t), Ask},
		{"busca sem caminho", LevelWorkspace, nil, "Grep", input(t, "pattern", "../TODO"), Allow},
		{"busca com chaves", LevelWorkspace, nil, "Glob", input(t, "pattern", "**/*.{ts,tsx}"), Allow},
		{"nível desconhecido pergunta", Level("full"), nil, "Read", file("x"), Ask},

		// Travas fixas: nem regra liberando tudo afrouxa.
		{"sobe diretório", LevelWorkspace, allowAll, "Read", file("../segredos/x"), Deny},
		{"absoluto de fora", LevelWorkspace, allowAll, "Read", file("/etc/passwd"), Deny},
		{"prefixo parecido", LevelWorkspace, allowAll, "Read", file(filepath.Join(ws.Dir, "a10", "x")), Deny},
		{"link para fora", LevelWorkspace, allowAll, "Read", file("fora/x"), Deny},
		{"link quebrado para fora", LevelWorkspace, allowAll, "Write", file("quebrado"), Deny},
		{"home", LevelWorkspace, allowAll, "Read", file("~/.ssh/id"), Deny},
		{"nulo no caminho", LevelWorkspace, allowAll, "Read", file("a\x00b"), Deny},
		{"glob sobe", LevelWorkspace, allowAll, "Glob", input(t, "pattern", "../**"), Deny},
		{"glob absoluto", LevelWorkspace, allowAll, "Glob", input(t, "pattern", "/etc/*"), Deny},
		{"glob sobe por chaves", LevelWorkspace, allowAll, "Glob", input(t, "pattern", "{.,x}{.,y}/etc"), Deny},
		{"glob do grep sobe", LevelWorkspace, nil, "Grep", input(t, "pattern", "x", "glob", "../*"), Deny},
		{"hook do CLI", LevelWorkspace, allowAll, "Write", file(".claude/settings.json"), Deny},
		{"mcp do projeto", LevelWorkspace, allowAll, "Write", file("sub/.MCP.json"), Deny},
		{"hook do git por link", LevelWorkspace, allowAll, "Write", file("disfarce/hooks/pre-commit"), Deny},
		{"caminho ausente", LevelWorkspace, allowAll, "Read", input(t), Deny},
		{"campo com outra caixa", LevelWorkspace, allowAll, "Read", input(t, "File_Path", "src/x.go"), Deny},
		{"caminho não texto", LevelWorkspace, nil, "Grep", json.RawMessage(`{"pattern":"x","path":["/etc"]}`), Deny},
		{"entrada não é objeto", LevelWorkspace, allowAll, "Bash", json.RawMessage(`"ls"`), Deny},
		{"entrada nula", LevelWorkspace, allowAll, "Bash", json.RawMessage(`null`), Deny},
		{"entrada vazia", LevelWorkspace, allowAll, "Bash", nil, Deny},
		{"ferramenta desconhecida", LevelWorkspace, allowAll, "Task", input(t), Deny},
		{"url com usuário", LevelWorkspace, allowAll, "WebFetch", input(t, "url", "https://go.dev@evil.example"), Deny},
		{"url de arquivo", LevelWorkspace, allowAll, "WebFetch", input(t, "url", "file:///etc/passwd"), Deny},

		// Reproduções da revisão do PR.
		{"sobe depois de link", LevelWorkspace, allowAll, "Read", file("fora/../fuga"), Deny},
		{"sobe por dentro", LevelWorkspace, allowAll, "Read", file("src/../x"), Deny},
		{"espaço antes do absoluto", LevelWorkspace, allowAll, "Read", file(" /etc/passwd"), Deny},
		{"glob por link para fora", LevelWorkspace, allowAll, "Glob", input(t, "pattern", "fora/*"), Deny},
		{"glob literal por link", LevelWorkspace, allowAll, "Glob", input(t, "path", "src", "pattern", "../fora/x"), Deny},
		{"repositório git montado na raiz", LevelWorkspace, allowAll, "Write", file("HEAD"), Deny},
		{"repositório git em subpasta", LevelWorkspace, allowAll, "Edit", file("a/b/head"), Deny},
		{"nome que só contém HEAD", LevelWorkspace, nil, "Write", file("HEADERS.md"), Allow},
		{"ler HEAD", LevelWorkspace, nil, "Read", file("HEAD"), Allow},
		{"glob com espaço no fim do caminho", LevelWorkspace, noSecrets, "Glob", input(t, "path", "secrets ", "pattern", "*"), Deny},
		{"glob com espaço antes do padrão", LevelWorkspace, allowAll, "Glob", input(t, "pattern", " /etc/*"), Deny},
		{"BOM antes do absoluto", LevelWorkspace, allowAll, "Read", file("\ufeff/etc/passwd"), Deny},
		{"extglob não é prefixo literal", LevelWorkspace, noSecrets, "Glob", input(t, "pattern", "@(secrets)/**"), Ask},
		{"negação não é prefixo literal", LevelWorkspace, noSecrets, "Glob", input(t, "pattern", "!src/x"), Ask},
		{"grep passa por pasta negada", LevelWorkspace, noSecrets, "Grep", input(t, "pattern", "x"), Ask},
		{"grep com filtro na pasta negada", LevelWorkspace, noSecrets, "Grep", input(t, "pattern", "x", "glob", "secrets/**"), Ask},
		{"grep na pasta negada", LevelWorkspace, noSecrets, "Grep", input(t, "pattern", "x", "path", "secrets/a"), Deny},
		{"glob na pasta negada", LevelWorkspace, noSecrets, "Glob", input(t, "pattern", "secrets/**"), Deny},
		{"glob passa por pasta negada", LevelWorkspace, append(noSecrets, rule("Glob", "", Allow)), "Glob", input(t, "pattern", "**"), Ask},
		{"grep em outra pasta", LevelWorkspace, noSecrets, "Grep", input(t, "pattern", "x", "path", "src"), Allow},
		{"grep em pasta parecida", LevelWorkspace, noSecrets, "Grep", input(t, "pattern", "x", "path", "secrets2"), Allow},
		{"host unicode", LevelAsk, web, "WebFetch", input(t, "url", "https://ｅvil.com"), Deny},
		{"host com ponto unicode", LevelAsk, web, "WebFetch", input(t, "url", "https://evil。com"), Deny},
		{"host com hífen invisível", LevelAsk, web, "WebFetch", input(t, "url", "https://ev\u00adil.com"), Deny},
		{"ipv4 decimal", LevelAsk, web, "WebFetch", input(t, "url", "http://2130706433/"), Deny},
		{"ipv4 curto", LevelAsk, web, "WebFetch", input(t, "url", "http://127.1/"), Deny},
		{"ipv4 hexadecimal", LevelAsk, web, "WebFetch", input(t, "url", "http://0x7f.0.0.1/"), Deny},
		{"ipv4 negado", LevelAsk, web, "WebFetch", input(t, "url", "http://127.0.0.1:8080/"), Deny},
		{"ipv4 canônico", LevelAsk, web, "WebFetch", input(t, "url", "http://10.0.0.1/"), Allow},
		{"ipv6 pergunta", LevelAsk, web, "WebFetch", input(t, "url", "http://[::1]/"), Ask},
		{"redirecionamento não esconde negação", LevelAsk, []Rule{rule("Bash", "git push", Deny)}, "Bash", cmd("git push > x"), Deny},
		{"opção extra não esconde negação", LevelAsk, []Rule{rule("Bash", "git push", Deny)}, "Bash", json.RawMessage(`{"command":"git push","x":1}`), Deny},
		{"comando gigante", LevelAsk, allowAll, "Bash", cmd(strings.Repeat("a;", maxCommandLen)), Deny},
		{"caminho gigante", LevelWorkspace, allowAll, "Read", file(strings.Repeat("a/", maxPathLen)), Deny},

		// Comandos.
		{"comando exato", LevelAsk, goTest, "Bash", cmd("go test ./..."), Allow},
		{"exato não aceita sufixo", LevelAsk, goTest, "Bash", cmd("go test ./... -exec rm"), Ask},
		{"prefixo", LevelAsk, goTest, "Bash", cmd("git status"), Allow},
		{"prefixo respeita a palavra", LevelAsk, goTest, "Bash", cmd("gitx status"), Ask},
		{"negar vence", LevelAsk, goTest, "Bash", cmd("git push --force"), Deny},
		{"composto não herda allow", LevelAsk, goTest, "Bash", cmd("git status; rm -rf ."), Ask},
		{"substituição não herda allow", LevelAsk, goTest, "Bash", cmd("git log $(id)"), Ask},
		{"quebra de linha não herda allow", LevelAsk, goTest, "Bash", cmd("git status\nrm x"), Ask},
		{"variável antes não herda allow", LevelAsk, allowAll, "Bash", cmd("GIT_SSH=x git status"), Ask},
		{"composto encontra negação", LevelAsk, goTest, "Bash", cmd("cd x &&  git  push"), Deny},
		{"allow geral não cobre composto", LevelAsk, allowAll, "Bash", cmd("ls | sh"), Ask},
		{"opção desconhecida pergunta", LevelAsk, allowAll, "Bash", json.RawMessage(`{"command":"ls","dangerouslyDisableSandbox":true}`), Ask},

		// Arquivos, web e MCP com escopo.
		{"glob casa", LevelAsk, []Rule{rule("Write", "src/**", Allow)}, "Write", file("src/a/b.go"), Allow},
		{"glob não casa", LevelAsk, []Rule{rule("Write", "src/**", Allow)}, "Write", file("main.go"), Ask},
		{"glob casa o caminho real", LevelAsk, []Rule{rule("Read", "src/*", Deny)}, "Read", file("dentro/x.go"), Deny},
		{"ask vence allow", LevelAsk, []Rule{rule("Read", "", Allow), rule("Read", "**/*.env", Ask)}, "Read", file("a/b.env"), Ask},
		{"domínio exato", LevelAsk, []Rule{rule("WebFetch", "go.dev", Allow)}, "WebFetch", input(t, "url", "https://GO.dev./x"), Allow},
		{"domínio parecido", LevelAsk, []Rule{rule("WebFetch", "*.go.dev", Allow)}, "WebFetch", input(t, "url", "https://evilgo.dev"), Ask},
		{"subdomínio", LevelAsk, []Rule{rule("WebFetch", "*.go.dev", Allow)}, "WebFetch", input(t, "url", "https://pkg.go.dev/x"), Allow},
		{"mcp por prefixo", LevelAsk, []Rule{rule("mcp__github__*", "", Allow)}, "mcp__github__get_pr", input(t), Allow},
		{"mcp de outro servidor", LevelAsk, []Rule{rule("mcp__github__*", "", Allow)}, "mcp__githubx__get_pr", input(t), Ask},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Policy{Level: tc.level, Rules: tc.rules}
			if v := p.decide(tc.tool, tc.in, resolve); v.Decision != tc.want || v.Reason == "" {
				t.Fatalf("%s %s = %+v, queria %s", tc.tool, tc.in, v, tc.want)
			}
			// A ordem das regras não muda a decisão.
			rev := Policy{Level: tc.level}
			for i := len(tc.rules) - 1; i >= 0; i-- {
				rev.Rules = append(rev.Rules, tc.rules[i])
			}
			if v := rev.decide(tc.tool, tc.in, resolve); v.Decision != tc.want {
				t.Fatalf("ordem invertida: %+v", v)
			}
		})
	}
}

func TestSuggest(t *testing.T) {
	ws := workspace(t)
	bash := func(c string) json.RawMessage { return input(t, "command", c) }
	for _, tc := range []struct {
		name  string
		rules []Rule
		tool  string
		in    json.RawMessage
		scope string
		ok    bool
	}{
		{"comando exato", nil, "Bash", bash("go test ./..."), "go test ./...", true},
		{"sandbox no padrão", nil, "Bash", json.RawMessage(`{"command":"ls","dangerouslyDisableSandbox":false}`), "ls", true},
		{"sandbox desligado", nil, "Bash", json.RawMessage(`{"command":"ls","dangerouslyDisableSandbox":true}`), "", false},
		{"comando composto", nil, "Bash", bash("ls; rm x"), "", false},
		{"arquivo", nil, "Write", input(t, "file_path", "src/novo.go"), "src/novo.go", true},
		{"nome com curinga", nil, "Write", input(t, "file_path", "src/*"), "", false},
		{"nome com colchete", nil, "Write", input(t, "file_path", "app/[id]/x"), "", false},
		{"busca em pasta", nil, "Grep", input(t, "pattern", "x", "path", "src"), "src/**", true},
		{"busca na raiz", nil, "Grep", input(t, "pattern", "x"), "", true},
		{"domínio", nil, "WebFetch", input(t, "url", "https://Exemplo.com/a"), "exemplo.com", true},
		{"ipv6", nil, "WebFetch", input(t, "url", "http://[::1]/"), "", false},
		{"mcp", nil, "mcp__github__get_pr", input(t, "id", "1"), "", true},
		{"ferramenta desconhecida", nil, "Agent", input(t, "x", "1"), "", false},
		{"fora do workspace", nil, "Read", input(t, "file_path", "/etc/passwd"), "", false},
		{"regra ask vence", []Rule{{Tool: "Bash", Decision: Ask}}, "Bash", bash("ls"), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolve := func(p string) (string, error) { return ws.Resolve("a1", p) }
			scope, ok := Policy{Level: LevelAsk, Rules: tc.rules}.suggest(tc.tool, tc.in, resolve)
			if ok != tc.ok || (ok && scope != tc.scope) {
				t.Fatalf("%q %v", scope, ok)
			}
		})
	}
}

// Check devolve o que deve rodar: caminho real e absoluto, sem chave repetida.
func TestCheckPinsInput(t *testing.T) {
	ws := workspace(t)
	root, err := ws.Root("a1")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(fixedPolicy{Level: LevelWorkspace}, nil, ws, nil, nil)
	for _, tc := range []struct{ name, tool, in, want string }{
		{"relativo", "Read", `{"file_path":"src/x","limit":3}`, `{"file_path":"` + root + `/src/x","limit":3}`},
		{"link vira destino", "Write", `{"file_path":"dentro/x","content":"a"}`, `{"content":"a","file_path":"` + root + `/src/x"}`},
		{"busca sem caminho", "Grep", `{"pattern":"x"}`, `{"path":"` + root + `","pattern":"x"}`},
		{"chave repetida", "Read", `{"file_path":"/etc/passwd","file_path":"src/x"}`, `{"file_path":"` + root + `/src/x"}`},
		{"comando", "Bash", `{"command":"ls","timeout":12345678901234567890}`, `{"command":"ls","timeout":12345678901234567890}`},
		{"sem escapar html", "Write", `{"file_path":"src/x","content":"<a>&"}`, `{"content":"<a>&","file_path":"` + root + `/src/x"}`},
		{"fora", "Read", `{"file_path":"/etc/passwd"}`, ""},
	} {
		v, got, err := svc.Check(context.Background(), "a1", tc.tool, json.RawMessage(tc.in))
		if err != nil || string(got) != tc.want || (v.Decision == Deny) != (tc.want == "") {
			t.Errorf("%s: %+v %s %v", tc.name, v, got, err)
			continue
		}
		if tc.want == "" {
			continue
		}
		if _, again, _ := svc.Check(context.Background(), "a1", tc.tool, got); string(again) != tc.want {
			t.Errorf("%s: a segunda checagem mudou a entrada: %s", tc.name, again)
		}
	}
}

type fixedPolicy Policy

func (p fixedPolicy) Policy(context.Context, string) (Policy, error)         { return Policy(p), nil }
func (fixedPolicy) SetLevel(context.Context, string, Level, time.Time) error { return nil }
func (fixedPolicy) AddRule(context.Context, Rule) error                      { return nil }
func (fixedPolicy) DeleteRule(context.Context, string, string) error         { return nil }

func TestRuleValidation(t *testing.T) {
	for _, r := range []Rule{
		{Tool: "Bash", Decision: "talvez"}, {Tool: "", Decision: Allow}, {Tool: "*", Decision: Allow}, {Tool: "Task", Decision: Allow},
		{Tool: "Bash*", Decision: Allow}, {Tool: "Bash", Scope: "*", Decision: Allow}, {Tool: "Bash", Scope: "ls; rm", Decision: Allow},
		{Tool: "Bash", Scope: "ls ", Decision: Allow}, {Tool: "Read", Scope: "../x", Decision: Allow}, {Tool: "Read", Scope: "/etc", Decision: Allow},
		{Tool: "Read", Scope: "[", Decision: Allow}, {Tool: "Read", Scope: strings.Repeat("a", 501), Decision: Allow},
		{Tool: "WebFetch", Scope: "https://go.dev", Decision: Allow}, {Tool: "WebFetch", Scope: "*", Decision: Allow},
		{Tool: "Read", Scope: "src/[a/b]", Decision: Deny}, {Tool: "Read", Scope: `src\/x.go`, Decision: Deny},
		{Tool: "Read", Scope: "src/**.env", Decision: Deny}, {Tool: "Read", Scope: "**/a/**/b/**/c/**/d/**", Decision: Deny},
		{Tool: "Grep", Scope: "secrets", Decision: Deny}, {Tool: "Glob", Scope: "a/*/**", Decision: Deny}, {Tool: "Glob", Scope: "**", Decision: Deny},
		{Tool: "mcp__*", Decision: Allow}, {Tool: "mcp__github__x", Scope: "y", Decision: Allow},
	} {
		if err := r.validate(); !errors.Is(err, ErrInvalidRule) {
			t.Errorf("aceitou %+v", r)
		}
	}
}

// TestDecideCostIsBounded: a entrada vem do modelo; a pior aceita, com o
// máximo de regras, não pode ocupar a CPU por muito tempo.
func TestDecideCostIsBounded(t *testing.T) {
	p := Policy{Level: LevelAsk}
	for i := range MaxRules / 2 {
		n := strconv.Itoa(i)
		p.Rules = append(p.Rules, Rule{Tool: "Bash", Scope: "cmd" + n + " *", Decision: Deny},
			Rule{Tool: "Read", Scope: "**/x/**/y/**/z/**/" + n, Decision: Deny})
	}
	same := func(p string) (string, error) { return p, nil }
	start := time.Now()
	p.decide("Bash", input(t, "command", strings.Repeat("a;", maxCommandLen/2)), same)
	p.decide("Read", input(t, "file_path", strings.Repeat("x/", maxPathLen/2-1)+"x"), same)
	if d := time.Since(start); d > 2*time.Second { // folga para o race detector em máquina ocupada
		t.Fatalf("decide levou %v", d)
	}
}

func FuzzDecide(f *testing.F) {
	f.Add("Bash", `{"command":"ls; id"}`)
	f.Add("Read", `{"file_path":"../../etc/passwd"}`)
	f.Add("Glob", `{"pattern":"{a,b}/**"}`)
	f.Add("Grep", `{"pattern":"x","path":"a/../b"}`)
	ws := DirWorkspaces{Dir: f.TempDir()}
	p := Policy{Level: LevelWorkspace, Rules: []Rule{{Tool: "Bash", Decision: Allow}}}
	f.Fuzz(func(t *testing.T, tool, in string) {
		v := p.decide(tool, json.RawMessage(in), func(p string) (string, error) { return ws.Resolve("a1", p) })
		if v.Decision != Allow {
			return
		}
		if m := map[string]any{}; json.Unmarshal([]byte(in), &m) == nil {
			for _, k := range []string{"file_path", "path"} {
				if s, _ := m[k].(string); tool != "Bash" && strings.Contains("/"+s+"/", "/../") {
					t.Fatalf("liberou %s com %q", tool, s)
				}
			}
		}
		// Se liberou um comando, ele não tem nada que o shell interprete.
		var m map[string]any
		_ = json.Unmarshal([]byte(in), &m)
		if c, _ := m["command"].(string); tool == "Bash" && (c == "" || strings.ContainsAny(c, ";&|<>$`\\\"'\n\r\t*?[]{}()~#!")) {
			t.Fatalf("liberou %q", c)
		}
	})
}

type recorder struct{ es []auditlog.Entry }

func (r *recorder) Record(_ context.Context, e auditlog.Entry) error {
	r.es = append(r.es, e)
	return nil
}

type owners map[string]string

func (o owners) OwnerOf(_ context.Context, id string) (string, error) {
	if u, ok := o[id]; ok {
		return u, nil
	}
	return "", ErrAgentNotFound
}

func TestHTTP(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, db.Options{Path: filepath.Join(t.TempDir(), "r.db"), Migrations: migrations.FS})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, q := range []string{
		`INSERT INTO users (id, username, password_hash, role, totp_nonce, totp_secret, created_at, updated_at)
			VALUES ('u1', 'u1', 'x', 'member', zeroblob(12), x'00', '', '')`,
		`INSERT INTO agents (id, owner, name, model, max_turns, max_duration_s, created_at, updated_at)
			VALUES ('a1', 'u1', 'a', 'haiku', 5, 60, '', '')`,
	} {
		if _, err := d.Write.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	rec := &recorder{}
	svc := NewService(NewSQLiteRepository(d), owners{"a1": "u1"}, workspace(t), rec, slog.New(slog.DiscardHandler))
	type key struct{}
	who := func(ctx context.Context) (string, bool) { u, _ := ctx.Value(key{}).(string); return u, u != "" }
	mux := http.NewServeMux()
	NewHandler(svc, who, slog.New(slog.DiscardHandler)).Register(mux, func(h http.Handler) http.Handler { return h })
	call := func(user, method, path, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(context.WithValue(ctx, key{}, user), method, "/api/agents/"+path, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s %s %s: %d (queria %d) %s", method, path, body, w.Code, want, w.Body)
		}
		return w.Body.String()
	}
	const simRead = `{"tool":"Read","input":{"file_path":"src/x"}}`
	for _, r := range [][3]string{{"GET", "a1/policy", ""}, {"PUT", "a1/policy", `{"level":"workspace"}`},
		{"POST", "a1/policy/rules", `{"tool":"Bash","decision":"allow"}`}, {"DELETE", "a1/policy/rules/x", ""}, {"POST", "a1/policy/simulate", simRead}} {
		call("", r[0], r[1], r[2], 401)
		call("u2", r[0], r[1], r[2], 404) // agente alheio
	}
	if e := rec.es[len(rec.es)-1]; e.Outcome != auditlog.Denied {
		t.Fatalf("tentativa alheia auditada como %+v", e)
	}

	if b := call("u1", "GET", "a1/policy", "", 200); !strings.Contains(b, `"level":"ask","rules":[]`) {
		t.Fatalf("política padrão: %s", b)
	}
	if b := call("u1", "POST", "a1/policy/simulate", simRead, 200); !strings.Contains(b, `"decision":"ask"`) {
		t.Fatalf("simular: %s", b)
	}
	call("u1", "PUT", "a1/policy", `{"level":"full"}`, 400)
	call("u1", "PUT", "a1/policy", `{"level":"workspace"}`, 204)
	if b := call("u1", "POST", "a1/policy/simulate", simRead, 200); !strings.Contains(b, `"decision":"allow"`) {
		t.Fatalf("simular: %s", b)
	}
	call("u1", "POST", "a1/policy/rules", `{"tool":"Bash","scope":"a;b","decision":"allow"}`, 400)
	call("u1", "POST", "a1/policy/rules", `{"tool":"Bash","x":1}`, 400)
	var r Rule
	if err := json.Unmarshal([]byte(call("u1", "POST", "a1/policy/rules", `{"tool":"Read","scope":"src/*","decision":"deny"}`, 201)), &r); err != nil {
		t.Fatal(err)
	}
	if e := rec.es[len(rec.es)-1]; e.Action != "policy.rule.create" || e.Details["scope"] != "src/*" || e.Outcome != auditlog.Success {
		t.Fatalf("auditoria: %+v", e)
	}
	call("u1", "POST", "a1/policy/rules", `{"tool":"Read","scope":"src/*","decision":"allow"}`, 409)
	if b := call("u1", "POST", "a1/policy/simulate", simRead, 200); !strings.Contains(b, r.ID) {
		t.Fatalf("simulação não aponta a regra: %s", b)
	}
	call("u1", "DELETE", "a1/policy/rules/"+r.ID, "", 204)
	call("u1", "DELETE", "a1/policy/rules/"+r.ID, "", 404)

	for i := range MaxRules {
		if err := svc.repo.AddRule(ctx, Rule{ID: strconv.Itoa(i), AgentID: "a1", Tool: "Read", Scope: strconv.Itoa(i), Decision: Ask}); err != nil {
			t.Fatal(err)
		}
	}
	call("u1", "POST", "a1/policy/rules", `{"tool":"Read","decision":"allow"}`, 409)

	// Banco fora: a decisão nega.
	_ = d.Close()
	if v, err := svc.Decide(ctx, "a1", "Read", json.RawMessage(`{"file_path":"x"}`)); err == nil || v.Decision != Deny {
		t.Fatalf("falha de leitura: %+v %v", v, err)
	}
}

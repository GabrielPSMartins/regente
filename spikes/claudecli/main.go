// Command claudecli é o spike da Fase 0: prova que Go → `claude -p` → eventos
// stream-json funciona com a assinatura. Código DESCARTÁVEL; nada aqui é
// importado por internal/.
//
// Regras seguidas mesmo no spike:
//   - nunca lê arquivos de credencial; o status de login vem de `claude auth status`;
//   - processos com argumentos em lista, sem shell;
//   - ambiente limpo (allowlist) e diretório de trabalho isolado e vazio;
//   - grupo de processos próprio, para cancelamento e timeout.
//
// Uso (a partir da raiz do repositório):
//
//	go run ./spikes/claudecli -scenario check
//	go run ./spikes/claudecli -scenario basic
//	go run ./spikes/claudecli -scenario resume
//	go run ./spikes/claudecli -scenario mcp
//	go run ./spikes/claudecli -scenario perm-allow
//	go run ./spikes/claudecli -scenario perm-deny
//	go run ./spikes/claudecli -scenario cancel
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// envAllowlist: únicas variáveis repassadas ao processo `claude`.
// HOME é necessário para o CLI achar o próprio login (o spike não o lê).
var envAllowlist = []string{"HOME", "PATH", "LANG", "LC_ALL", "USER", "LOGNAME", "TMPDIR", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"}

const model = "haiku"

// leakQuestion mede se CLAUDE.md/memória de fora do workspace vazaram para o contexto.
const leakQuestion = "Sem usar ferramentas: você tem alguma informação sobre um projeto chamado Regente no seu contexto? Responda só sim ou não."

type paths struct {
	root, out, work, golden, mcpBin string
}

func main() {
	scenario := flag.String("scenario", "check", "check|basic|resume|mcp|perm-allow|perm-deny|cancel|multi|schema|sysfile|budget|prompts-none|allowed-vs-prompt|disallow-mcp|mem-settings|mem-env|restricted|safe-mode")
	timeout := flag.Duration("timeout", 120*time.Second, "tempo máximo por execução")
	flag.Parse()

	if err := run(*scenario, *timeout); err != nil {
		fmt.Fprintln(os.Stderr, "erro:", err)
		os.Exit(1)
	}
}

func run(scenario string, timeout time.Duration) error {
	claude, err := exec.LookPath("claude")
	if err != nil {
		return fmt.Errorf("binário claude não encontrado no PATH: %w", err)
	}
	p, err := setupPaths()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	switch scenario {
	case "check":
		return check(ctx, claude, p)
	case "basic":
		return stream(ctx, claude, p, "basic", baseArgs("Responda apenas: ok", "--tools", ""), runOpts{})
	case "resume":
		sid, err := lastSession(p)
		if err != nil {
			return err
		}
		return stream(ctx, claude, p, "resume",
			baseArgs("Qual foi a minha mensagem anterior? Responda em no máximo 8 palavras.", "--tools", "", "--resume", sid), runOpts{})
	case "mcp":
		cfg, err := writeMCPConfig(p, "deny")
		if err != nil {
			return err
		}
		return stream(ctx, claude, p, "mcp", baseArgs("Use a ferramenta echo com o texto 'oi' e responda só com o resultado.",
			"--tools", "", "--mcp-config", cfg, "--strict-mcp-config", "--allowedTools", "mcp__spike__echo"), runOpts{})
	case "perm-allow", "perm-deny":
		decision := strings.TrimPrefix(scenario, "perm-")
		cfg, err := writeMCPConfig(p, decision)
		if err != nil {
			return err
		}
		_ = os.Remove(filepath.Join(p.work, "ola.txt"))
		err = stream(ctx, claude, p, scenario, baseArgs("Crie o arquivo ola.txt contendo apenas a palavra oi. Não faça mais nada.",
			"--tools", "Write", "--mcp-config", cfg, "--strict-mcp-config",
			"--permission-prompt-tool", "mcp__spike__approve"), runOpts{})
		_, statErr := os.Stat(filepath.Join(p.work, "ola.txt"))
		fmt.Printf("\narquivo ola.txt criado no workdir? %v\n", statErr == nil)
		return err
	case "cancel":
		return stream(ctx, claude, p, "cancel",
			baseArgs("Conte de 1 até 300, um número por linha, sem mais nada.", "--tools", ""), runOpts{mode: "cancel-after-first-delta"})
	case "multi":
		// --input-format stream-json: duas mensagens no MESMO processo.
		return stream(ctx, claude, p, "multi", append(streamArgs("--tools", ""), "--input-format", "stream-json"), runOpts{stdin: []string{
			userMsg("Guarde o número 42. Responda apenas: guardado"),
			userMsg("Qual número eu pedi para guardar? Responda só o número."),
		}})
	case "schema":
		// --json-schema com --output-format json (saída única, não stream).
		args := []string{"-p", "--output-format", "json", "--model", model, "--setting-sources", "project", "--tools", "",
			"--json-schema", `{"type":"object","properties":{"capital":{"type":"string"},"pais":{"type":"string"}},"required":["capital","pais"]}`,
			"--", "Qual a capital do Brasil?"}
		return stream(ctx, claude, p, "schema", args, runOpts{})
	case "sysfile":
		// --append-system-prompt-file (fora do --help) + --effort low.
		f := filepath.Join(p.out, "system-extra.txt")
		if err := os.WriteFile(f, []byte("Termine TODA resposta com a palavra REGENTE em maiúsculas.\n"), 0o600); err != nil {
			return err
		}
		return stream(ctx, claude, p, "sysfile", baseArgs("Diga oi.", "--tools", "", "--append-system-prompt-file", f, "--effort", "low"), runOpts{})
	case "budget":
		// --max-budget-usd com assinatura: o teto (minúsculo) é respeitado?
		return stream(ctx, claude, p, "budget", baseArgs("Responda apenas: ok", "--tools", "", "--max-budget-usd", "0.0001"), runOpts{})
	case "prompts-none":
		// --permission-prompts none: sem aprovador, toda ação que pediria permissão é negada.
		_ = os.Remove(filepath.Join(p.work, "ola.txt"))
		err := stream(ctx, claude, p, "prompts-none", baseArgs("Crie o arquivo ola.txt contendo apenas a palavra oi. Não faça mais nada.",
			"--tools", "Write", "--permission-prompts", "none"), runOpts{})
		_, statErr := os.Stat(filepath.Join(p.work, "ola.txt"))
		fmt.Printf("\narquivo ola.txt criado no workdir? %v\n", statErr == nil)
		return err
	case "allowed-vs-prompt":
		// Write em --allowedTools E aprovador que NEGA: o allowedTools pula o aprovador?
		cfg, err := writeMCPConfig(p, "deny")
		if err != nil {
			return err
		}
		_ = os.Remove(filepath.Join(p.work, "ola.txt"))
		err = stream(ctx, claude, p, "allowed-vs-prompt", baseArgs("Crie o arquivo ola.txt contendo apenas a palavra oi. Não faça mais nada.",
			"--tools", "Write", "--allowedTools", "Write", "--mcp-config", cfg, "--strict-mcp-config",
			"--permission-prompt-tool", "mcp__spike__approve"), runOpts{})
		_, statErr := os.Stat(filepath.Join(p.work, "ola.txt"))
		fmt.Printf("\narquivo ola.txt criado no workdir? %v (true = allowedTools pulou o aprovador)\n", statErr == nil)
		return err
	case "disallow-mcp":
		// --disallowedTools remove uma ferramenta MCP da lista vista pelo modelo?
		cfg, err := writeMCPConfig(p, "deny")
		if err != nil {
			return err
		}
		return stream(ctx, claude, p, "disallow-mcp", baseArgs("Responda apenas: ok", "--tools", "", "--mcp-config", cfg, "--strict-mcp-config",
			"--disallowedTools", "mcp__spike__approve"), runOpts{})
	case "mem-settings":
		return stream(ctx, claude, p, "mem-settings", baseArgs(leakQuestion, "--tools", "", "--settings", `{"autoMemoryEnabled":false}`), runOpts{})
	case "mem-env":
		return stream(ctx, claude, p, "mem-env", baseArgs(leakQuestion, "--tools", ""), runOpts{env: []string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1"}})
	case "restricted":
		return stream(ctx, claude, p, "restricted", baseArgs(leakQuestion, "--tools", "", "--restricted"), runOpts{})
	case "safe-mode":
		return stream(ctx, claude, p, "safe-mode", baseArgs(leakQuestion, "--tools", "", "--safe-mode"), runOpts{})
	default:
		return fmt.Errorf("cenário desconhecido: %q", scenario)
	}
}

func baseArgs(prompt string, extra ...string) []string {
	// "--" separa o prompt das flags: um prompt começando com "-" não vira flag.
	return append(streamArgs(extra...), "--", prompt)
}

// streamArgs: flags comuns de saída stream-json, sem prompt (para --input-format stream-json).
func streamArgs(extra ...string) []string {
	args := []string{
		"-p",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		"--model", model,
		// Só configurações do projeto (workdir vazio): não carrega hooks e
		// plugins do usuário nem .mcp.json de outro lugar.
		"--setting-sources", "project",
	}
	return append(args, extra...)
}

func setupPaths() (paths, error) {
	root, err := os.Getwd()
	if err != nil {
		return paths{}, err
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return paths{}, errors.New("rode a partir da raiz do repositório")
	}
	p := paths{
		root:   root,
		out:    filepath.Join(root, "spikes", "claudecli", "out"),
		work:   filepath.Join(root, "spikes", "claudecli", "workdir"),
		golden: filepath.Join(root, "testdata", "stream-json"),
	}
	p.mcpBin = filepath.Join(p.out, "mcpserver")
	for _, d := range []string{p.out, p.work, p.golden} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return paths{}, err
		}
	}
	return p, nil
}

// cleanEnv monta o ambiente do processo a partir da allowlist.
func cleanEnv() []string {
	env := make([]string, 0, len(envAllowlist))
	for _, k := range envAllowlist {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func command(ctx context.Context, claude, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, claude, args...) //nolint:gosec // G204: binário resolvido por LookPath, argumentos em lista, sem shell
	cmd.Dir = dir
	cmd.Env = cleanEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// No timeout do contexto, mata o GRUPO inteiro (claude + servidores MCP filhos).
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// check: versão e status de login, só executando o CLI (nunca lendo credenciais).
func check(ctx context.Context, claude string, p paths) error {
	out, err := command(ctx, claude, p.work, "--version").Output()
	if err != nil {
		return fmt.Errorf("claude --version: %w", err)
	}
	fmt.Printf("versão: %s", out)

	cmd := command(ctx, claude, p.work, "auth", "status", "--json")
	out, err = cmd.Output()
	fmt.Printf("claude auth status --json (exit=%d)\n", cmd.ProcessState.ExitCode())
	var st map[string]any
	if jerr := json.Unmarshal(out, &st); jerr != nil {
		return fmt.Errorf("saída de auth status não é JSON (não exibida por segurança): %w", jerr)
	}
	printAuthStatus(st)
	if err != nil {
		return fmt.Errorf("claude auth status: %w", err)
	}
	return nil
}

// authShown: únicos campos de `auth status` exibidos; o resto (e-mail, ids de
// organização etc.) é redigido.
var authShown = map[string]bool{"loggedIn": true, "authMethod": true, "apiProvider": true, "subscriptionType": true}

func printAuthStatus(st map[string]any) {
	keys := make([]string, 0, len(st))
	for k := range st {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := any("<redigido>")
		if authShown[k] {
			v = st[k]
		}
		fmt.Printf("  %s = %v\n", k, v)
	}
}

// runOpts ajusta uma execução do spike.
type runOpts struct {
	mode  string   // "cancel-after-first-delta" para o cenário de cancelamento
	env   []string // variáveis extras (além da allowlist), explícitas por cenário
	stdin []string // mensagens stream-json; uma é enviada a cada `result` recebido
}

// stream executa o claude, lê stdout linha a linha, grava a saída bruta e resume os eventos.
func stream(ctx context.Context, claude string, p paths, name string, args []string, opts runOpts) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	mode := opts.mode

	if len(opts.env) > 0 {
		fmt.Printf("env extra: %v\n", opts.env)
	}
	fmt.Printf("$ claude %s\n\n", quoteArgs(args))
	cmd := command(ctx, claude, p.work, args...)
	cmd.Env = append(cmd.Env, opts.env...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stdin io.WriteCloser
	pending := opts.stdin
	if len(pending) > 0 {
		if stdin, err = cmd.StdinPipe(); err != nil {
			return err
		}
	}
	// sendNext envia a próxima mensagem pelo stdin ou fecha o stdin quando acabam.
	sendNext := func() {
		if stdin == nil {
			return
		}
		if len(pending) == 0 {
			_ = stdin.Close()
			stdin = nil
			return
		}
		fmt.Printf(">> stdin: %s\n", pending[0])
		_, _ = io.WriteString(stdin, pending[0]+"\n")
		pending = pending[1:]
	}
	errFile, err := os.OpenFile(filepath.Join(p.out, name+".stderr"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //nolint:gosec // G304: caminho do spike
	if err != nil {
		return err
	}
	defer errFile.Close()
	cmd.Stderr = errFile

	rawPath := filepath.Join(p.golden, "local-"+name+".jsonl")                  // local-* é ignorado pelo git
	raw, err := os.OpenFile(rawPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //nolint:gosec // G304: caminho do spike
	if err != nil {
		return err
	}
	defer raw.Close()

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("iniciar claude: %w", err)
	}
	pgid := cmd.Process.Pid
	sendNext()

	counts := map[string]int{}
	var firstDelta time.Duration
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 256*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if _, err := raw.Write(append(line, '\n')); err != nil {
			return err
		}
		var ev map[string]any
		if err := json.Unmarshal(line, &ev); err != nil {
			counts["<linha não-JSON>"]++
			continue
		}
		key := str(ev["type"])
		if st := str(ev["subtype"]); st != "" {
			key += "/" + st
		}
		if key == "stream_event" {
			if inner, ok := ev["event"].(map[string]any); ok {
				key += ":" + str(inner["type"])
				if d, ok := inner["delta"].(map[string]any); ok {
					key += "(" + str(d["type"]) + ")"
					if str(d["type"]) == "text_delta" && firstDelta == 0 {
						firstDelta = time.Since(start)
						if mode == "cancel-after-first-delta" {
							fmt.Printf("primeiro text_delta em %s: matando o grupo de processos %d\n", firstDelta, pgid)
							_ = syscall.Kill(-pgid, syscall.SIGTERM)
						}
					}
				}
			}
		}
		counts[key]++
		switch str(ev["type"]) {
		case "system":
			switch str(ev["subtype"]) {
			case "init":
				fmt.Printf("init: session_id=%s model=%v permissionMode=%v apiKeySource=%v\n      tools=%v\n      mcp_servers=%v\n      memory_paths=%v\n      plugins=%d skills=%d\n",
					str(ev["session_id"]), ev["model"], ev["permissionMode"], ev["apiKeySource"], ev["tools"], ev["mcp_servers"],
					ev["memory_paths"], lenOf(ev["plugins"]), lenOf(ev["skills"]))
			case "status", "thinking_tokens":
			default:
				fmt.Printf("system/%s: %s\n", str(ev["subtype"]), truncJSON(ev, 400))
			}
		case "result":
			printResult(p, ev)
			sendNext()
		}
	}
	scanErr := sc.Err()
	waitErr := cmd.Wait()
	fmt.Printf("\nduração=%s primeiro_text_delta=%s exit=%d\n", time.Since(start).Round(time.Millisecond), firstDelta, cmd.ProcessState.ExitCode())
	printCounts(counts)
	fmt.Printf("saída bruta: %s\nstderr: %s\n", rawPath, errFile.Name())

	if mode == "cancel-after-first-delta" {
		alive := syscall.Kill(-pgid, 0) == nil
		fmt.Printf("grupo de processos %d ainda vivo após Wait? %v\n", pgid, alive)
		return nil
	}
	if scanErr != nil {
		return scanErr
	}
	return waitErr
}

func printResult(p paths, ev map[string]any) {
	keys := make([]string, 0, len(ev))
	for k := range ev {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Printf("\nresult: campos=%v\n", keys)
	for _, k := range []string{"subtype", "is_error", "session_id", "num_turns", "duration_ms", "duration_api_ms", "total_cost_usd", "stop_reason", "terminal_reason", "permission_denials", "errors", "structured_output", "result"} {
		if v, ok := ev[k]; ok {
			fmt.Printf("  %s = %v\n", k, v)
		}
	}
	if u, err := json.Marshal(ev["usage"]); err == nil {
		fmt.Printf("  usage = %s\n", u)
	}
	if u, err := json.Marshal(ev["modelUsage"]); err == nil {
		fmt.Printf("  modelUsage = %s\n", u)
	}
	if sid := str(ev["session_id"]); sid != "" {
		_ = os.WriteFile(filepath.Join(p.out, "last-session"), []byte(sid), 0o600)
	}
}

func printCounts(c map[string]int) {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Println("eventos recebidos:")
	for _, k := range keys {
		fmt.Printf("  %4d  %s\n", c[k], k)
	}
}

func lastSession(p paths) (string, error) {
	b, err := os.ReadFile(filepath.Join(p.out, "last-session"))
	if err != nil {
		return "", errors.New("rode o cenário basic antes (sem last-session)")
	}
	return strings.TrimSpace(string(b)), nil
}

// writeMCPConfig grava um mcp-config mínimo (0600) apontando para o servidor do spike.
func writeMCPConfig(p paths, decision string) (string, error) {
	if _, err := os.Stat(p.mcpBin); err != nil {
		return "", fmt.Errorf("compile o servidor antes: go build -o %s ./spikes/claudecli/mcpserver", p.mcpBin)
	}
	cfg := map[string]any{"mcpServers": map[string]any{
		"spike": map[string]any{
			"type":    "stdio",
			"command": p.mcpBin,
			"args":    []string{},
			"env": map[string]string{
				"SPIKE_DECISION": decision,
				"SPIKE_MCP_LOG":  filepath.Join(p.out, "mcp-"+decision+".log"),
			},
		},
	}}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(p.out, "mcp-config-"+decision+".json")
	return path, os.WriteFile(path, b, 0o600)
}

func lenOf(v any) int {
	l, _ := v.([]any)
	return len(l)
}

func truncJSON(v any, n int) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "<erro>"
	}
	if len(b) > n {
		return string(b[:n]) + "…"
	}
	return string(b)
}

// userMsg monta uma mensagem de usuário no formato de entrada stream-json.
func userMsg(text string) string {
	b, _ := json.Marshal(map[string]any{
		"type":    "user",
		"message": map[string]any{"role": "user", "content": text},
	})
	return string(b)
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func quoteArgs(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " '\"") {
			q[i] = fmt.Sprintf("%q", a)
		} else {
			q[i] = a
		}
	}
	return strings.Join(q, " ")
}

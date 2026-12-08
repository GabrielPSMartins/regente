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

type paths struct {
	root, out, work, golden, mcpBin string
}

func main() {
	scenario := flag.String("scenario", "check", "check|basic|resume|mcp|perm-allow|perm-deny|cancel")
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
		return stream(ctx, claude, p, "basic", baseArgs("Responda apenas: ok", "--tools", ""), "")
	case "resume":
		sid, err := lastSession(p)
		if err != nil {
			return err
		}
		return stream(ctx, claude, p, "resume",
			baseArgs("Qual foi a minha mensagem anterior? Responda em no máximo 8 palavras.", "--tools", "", "--resume", sid), "")
	case "mcp":
		cfg, err := writeMCPConfig(p, "deny")
		if err != nil {
			return err
		}
		return stream(ctx, claude, p, "mcp", baseArgs("Use a ferramenta echo com o texto 'oi' e responda só com o resultado.",
			"--tools", "", "--mcp-config", cfg, "--strict-mcp-config", "--allowedTools", "mcp__spike__echo"), "")
	case "perm-allow", "perm-deny":
		decision := strings.TrimPrefix(scenario, "perm-")
		cfg, err := writeMCPConfig(p, decision)
		if err != nil {
			return err
		}
		_ = os.Remove(filepath.Join(p.work, "ola.txt"))
		err = stream(ctx, claude, p, scenario, baseArgs("Crie o arquivo ola.txt contendo apenas a palavra oi. Não faça mais nada.",
			"--tools", "Write", "--mcp-config", cfg, "--strict-mcp-config",
			"--permission-prompt-tool", "mcp__spike__approve"), "")
		_, statErr := os.Stat(filepath.Join(p.work, "ola.txt"))
		fmt.Printf("\narquivo ola.txt criado no workdir? %v\n", statErr == nil)
		return err
	case "cancel":
		return stream(ctx, claude, p, "cancel",
			baseArgs("Conte de 1 até 300, um número por linha, sem mais nada.", "--tools", ""), "cancel-after-first-delta")
	default:
		return fmt.Errorf("cenário desconhecido: %q", scenario)
	}
}

func baseArgs(prompt string, extra ...string) []string {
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
	args = append(args, extra...)
	// "--" separa o prompt das flags: um prompt começando com "-" não vira flag.
	return append(args, "--", prompt)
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

// stream executa o claude, lê stdout linha a linha, grava a saída bruta e resume os eventos.
func stream(ctx context.Context, claude string, p paths, name string, args []string, mode string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	fmt.Printf("$ claude %s\n\n", quoteArgs(args))
	cmd := command(ctx, claude, p.work, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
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
			if str(ev["subtype"]) == "init" {
				fmt.Printf("init: session_id=%s model=%v tools=%v mcp_servers=%v\n",
					str(ev["session_id"]), ev["model"], ev["tools"], ev["mcp_servers"])
			}
		case "result":
			printResult(p, ev)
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
	for _, k := range []string{"subtype", "is_error", "session_id", "num_turns", "duration_ms", "duration_api_ms", "total_cost_usd", "stop_reason", "permission_denials", "result"} {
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

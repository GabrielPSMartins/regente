package claudecli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GabrielPSMartins/regente/internal/runtime"
)

// maxLine é o maior evento stream-json aceito (o system/init passa de 20 KiB;
// tool_use com arquivos grandes pode ser maior).
const maxLine = 16 << 20

// DefaultKillGrace é a espera entre SIGTERM e SIGKILL no cancelamento.
const DefaultKillGrace = 5 * time.Second

// Validação de tudo que vira argumento: um valor começando com "-" seria
// lido como flag. O módulo agents já valida; aqui é defesa em profundidade.
var (
	modelArg   = regexp.MustCompile(`^(fable|opus|sonnet|haiku|claude-[a-z0-9][a-z0-9.-]{2,62})$`)
	toolArg    = regexp.MustCompile(`^[A-Z][A-Za-z]{1,40}$`)
	sessionArg = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

func validEffort(e string) bool {
	switch e {
	case "", "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

// Executor roda agentes com o CLI oficial `claude -p`, logado na máquina do
// dono (ADR-002, ADR-014). Nunca lê nem repassa credenciais: o CLI usa o
// próprio login a partir do HOME.
type Executor struct {
	bin       string
	selfBin   string
	env       []string
	tmpDir    string
	killGrace time.Duration
	log       *slog.Logger
}

var _ runtime.AgentExecutor = (*Executor)(nil)

// Options configuram o Executor.
type Options struct {
	Bin       string              // caminho absoluto do claude (vazio: procura no PATH)
	SelfBin   string              // binário do Regente, que o CLI inicia como aprovador
	Getenv    func(string) string // fonte do HOME, PATH e LANG repassados
	TmpDir    string              // onde ficam os arquivos temporários de instruções (0700)
	KillGrace time.Duration
	Log       *slog.Logger
}

// New valida o ambiente e cria o Executor.
func New(o Options) (*Executor, error) {
	bin := o.Bin
	if bin == "" {
		p, err := exec.LookPath("claude")
		if err != nil {
			return nil, fmt.Errorf("claudecli: CLI claude não encontrado no PATH: %w", err)
		}
		bin = p
	}
	if !filepath.IsAbs(bin) {
		abs, err := filepath.Abs(bin)
		if err != nil {
			return nil, err
		}
		bin = abs
	}
	if err := os.MkdirAll(o.TmpDir, 0o700); err != nil {
		return nil, fmt.Errorf("claudecli: criar diretório temporário: %w", err)
	}
	if o.KillGrace <= 0 {
		o.KillGrace = DefaultKillGrace
	}
	return &Executor{bin: bin, selfBin: o.SelfBin, env: cleanEnv(o.Getenv), tmpDir: o.TmpDir, killGrace: o.KillGrace, log: o.Log}, nil
}

// cleanEnv monta o ambiente do processo a partir de uma allowlist (regra 2).
// Nada de ANTHROPIC_API_KEY, tokens ou variáveis do Regente.
func cleanEnv(getenv func(string) string) []string {
	env := []string{
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
		// Segunda camada: o git >= 2.38 não aceita o workspace como repositório
		// "bare". Versões antigas ignoram; a trava é a política (ADR-021).
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.bareRepository", "GIT_CONFIG_VALUE_0=explicit",
	}
	for _, k := range []string{"HOME", "PATH", "LANG"} {
		if v := getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// Name identifica o executor na auditoria.
func (*Executor) Name() string { return "claudecli" }

// Args monta a linha de comando (sem o prompt, que vai por stdin). Invocação
// validada no spike (docs/spikes/claudecli.md §11 e §12): modo restrito e sem
// memória. Sem ferramentas, também sem MCP; com elas, mcpConfig aponta para o
// aprovador e toda ferramenta entra em permissions.ask, senão leituras e
// comandos "seguros" rodariam sem consultar a política.
func Args(spec runtime.RunSpec, instructionsFile, mcpConfig string) ([]string, error) {
	var bad []string
	if !modelArg.MatchString(spec.Model) {
		bad = append(bad, "modelo")
	}
	if !validEffort(spec.Effort) {
		bad = append(bad, "esforço")
	}
	if spec.ResumeSessionID != "" && !sessionArg.MatchString(spec.ResumeSessionID) {
		bad = append(bad, "session_id")
	}
	if spec.MaxTurns < 0 || spec.MaxTurns > 100 {
		bad = append(bad, "max_turns")
	}
	if slices.ContainsFunc(spec.Tools, func(t string) bool { return !toolArg.MatchString(t) }) || (len(spec.Tools) > 0) != (mcpConfig != "") {
		bad = append(bad, "ferramentas")
	}
	if len(bad) > 0 {
		return nil, fmt.Errorf("claudecli: argumentos inválidos: %s", strings.Join(bad, ", "))
	}
	args := []string{
		"-p",
		"--output-format", "stream-json", "--verbose", "--include-partial-messages",
		"--restricted", "--strict-mcp-config",
		"--model", spec.Model,
	}
	if len(spec.Tools) == 0 {
		args = append(args, "--mcp-config", `{"mcpServers":{}}`, "--tools", "", "--permission-prompts", "none",
			"--settings", `{"autoMemoryEnabled":false}`)
	} else {
		settings, err := json.Marshal(map[string]any{"autoMemoryEnabled": false, "permissions": map[string]any{"ask": spec.Tools}})
		if err != nil {
			return nil, err
		}
		args = append(args, "--mcp-config", mcpConfig, "--tools", strings.Join(spec.Tools, ","),
			"--permission-prompt-tool", permissionTool, "--settings", string(settings))
	}
	if spec.Effort != "" {
		args = append(args, "--effort", spec.Effort)
	}
	if spec.MaxTurns > 0 {
		args = append(args, "--max-turns", strconv.Itoa(spec.MaxTurns))
	}
	if instructionsFile != "" {
		args = append(args, "--append-system-prompt-file", instructionsFile)
	}
	if spec.ResumeSessionID != "" {
		args = append(args, "--resume", spec.ResumeSessionID)
	}
	return args, nil
}

// expectFor é o que o system/init pode conter: só o que foi pedido.
func expectFor(spec runtime.RunSpec) *Expectation {
	x := &Expectation{Tools: append([]string{}, spec.Tools...), MCPServers: []string{}}
	if len(spec.Tools) > 0 {
		x.MCPServers = append(x.MCPServers, mcpServerName)
		x.Tools = append(x.Tools, permissionTool)
	}
	if slices.Contains(spec.Tools, "Bash") {
		x.Tools = append(x.Tools, "Yield") // o CLI acrescenta junto com o Bash; só espera tarefas em segundo plano
	}
	return x
}

// Execute implementa runtime.AgentExecutor.
func (e *Executor) Execute(ctx context.Context, spec runtime.RunSpec, emit runtime.Emit) runtime.RunFinished {
	start := time.Now()
	fail := func(msg string) runtime.RunFinished {
		return runtime.RunFinished{Status: runtime.StatusFailed, Error: msg, DurationMS: time.Since(start).Milliseconds()}
	}

	instr, cleanup, err := e.writeInstructions(spec)
	if err != nil {
		e.log.ErrorContext(ctx, "claudecli: instruções", "run_id", spec.RunID, "err", err)
		return fail("não foi possível preparar as instruções do agente")
	}
	defer cleanup()
	mcpConfig := ""
	if len(spec.Tools) > 0 {
		br, err := e.startBridge(ctx, spec.Authorize)
		if err != nil {
			e.log.ErrorContext(ctx, "claudecli: aprovador", "run_id", spec.RunID, "err", err)
			return fail("não foi possível preparar as permissões do agente")
		}
		defer br.close()
		mcpConfig = br.config
	}
	args, err := Args(spec, instr, mcpConfig)
	if err != nil {
		return fail(err.Error())
	}

	pctx, kill := context.WithCancel(ctx) // separado de ctx: matar por saída inválida não é "cancelada"
	defer kill()
	cmd := exec.CommandContext(pctx, e.bin, args...) //nolint:gosec // G204: binário fixado no New, argumentos em lista e validados por Args (regra 2)
	cmd.Dir = spec.Workspace
	cmd.Env = e.env
	cmd.Stdin = strings.NewReader(spec.Prompt) // nunca na linha de comando (/proc/<pid>/cmdline)
	setProcessGroup(cmd)
	cmd.Cancel = func() error { return terminateGroup(cmd) } // SIGTERM no grupo inteiro
	cmd.WaitDelay = e.killGrace                              // depois disso, SIGKILL e pipes fechados
	stderr := &tailBuffer{max: 4 << 10}
	cmd.Stderr = stderr
	// Pipe próprio, e não StdoutPipe: assim dá para esperar o processo em
	// paralelo e não ficar preso a um neto que herdou o stdout.
	stdout, stdoutW, err := os.Pipe()
	if err != nil {
		return fail("não foi possível iniciar o claude")
	}
	defer func() { _ = stdout.Close() }()
	cmd.Stdout = stdoutW
	err = cmd.Start()
	_ = stdoutW.Close() // a ponta de escrita fica só com o filho
	if err != nil {
		e.log.ErrorContext(ctx, "claudecli: iniciar", "run_id", spec.RunID, "err", err)
		return fail("não foi possível iniciar o claude")
	}
	defer killGroup(cmd) // derruba os netos do mesmo grupo (quem usa setsid escapa, ADR-021)
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		killGroup(cmd)
		_ = stdout.SetReadDeadline(time.Now().Add(e.killGrace)) // o que já foi escrito ainda é lido
		exited <- err
	}()

	p := NewParser(expectFor(spec))
	parseErr := e.consume(stdout, p, emit)
	if parseErr != nil {
		// Saída inválida ou capacidade não autorizada: derruba o processo já.
		kill() // SIGTERM e, depois de killGrace, SIGKILL
	}
	waitErr := <-exited

	res := runtime.RunFinished{Status: runtime.StatusFailed, SessionID: p.SessionID()}
	if fin := p.Finished(); fin != nil {
		res = *fin
	}
	switch {
	case parseErr != nil:
		e.log.ErrorContext(ctx, "claudecli: saída rejeitada", "run_id", spec.RunID, "err", parseErr)
		res.Status, res.Error = runtime.StatusFailed, parseErr.Error()
	case ctx.Err() != nil:
		res.Status = runtime.StatusCancelled
	case p.Finished() == nil:
		e.log.WarnContext(ctx, "claudecli: terminou sem result", "run_id", spec.RunID,
			"exit", exitCode(waitErr), "stderr", stderr.String())
		res.Error = fmt.Sprintf("o claude terminou sem resultado (código %d)", exitCode(waitErr))
	}
	if res.DurationMS == 0 {
		res.DurationMS = time.Since(start).Milliseconds()
	}
	return res
}

// consume lê stdout linha a linha e emite os eventos. Continua drenando
// depois de um erro? Não: para na hora, e o chamador mata o processo.
func (e *Executor) consume(r io.Reader, p *Parser, emit runtime.Emit) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	for sc.Scan() {
		if len(sc.Bytes()) == 0 {
			continue
		}
		evs, err := p.Feed(sc.Bytes())
		if err != nil {
			return err
		}
		for _, ev := range evs {
			emit(ev)
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, os.ErrClosed) && !errors.Is(err, os.ErrDeadlineExceeded) {
		return fmt.Errorf("ler saída do claude: %w", err)
	}
	return nil
}

// writeInstructions grava as instruções num arquivo 0600 fora do workspace,
// apagado no fim da execução.
func (e *Executor) writeInstructions(spec runtime.RunSpec) (string, func(), error) {
	if strings.TrimSpace(spec.Instructions) == "" {
		return "", func() {}, nil
	}
	f, err := os.CreateTemp(e.tmpDir, "instr-*.md") // CreateTemp usa 0600
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.Remove(f.Name()) }
	if _, err := f.WriteString(spec.Instructions); err != nil {
		_ = f.Close()
		cleanup()
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return f.Name(), cleanup, nil
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

// tailBuffer guarda só o fim do stderr (diagnóstico em log local).
type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

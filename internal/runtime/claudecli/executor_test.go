package claudecli

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/runtime"
	"github.com/GabrielPSMartins/regente/internal/runtime/executortest"
)

// O binário de teste faz o papel do `claude` quando FAKE_CLAUDE_MODE está
// definido: assim os testes exercitam processo, stdin, sinais e parser sem
// consumir assinatura.
func TestMain(m *testing.M) {
	if mode := os.Getenv("FAKE_CLAUDE_MODE"); mode != "" {
		os.Exit(fakeClaude(mode))
	}
	os.Exit(m.Run())
}

func fakeClaude(mode string) int {
	stdin, _ := readAll(os.Stdin)
	if rec := os.Getenv("FAKE_CLAUDE_RECORD"); rec != "" {
		instr := ""
		if i := slices.Index(os.Args, "--append-system-prompt-file"); i > 0 {
			b, _ := os.ReadFile(os.Args[i+1]) //nolint:gosec // G703: modo falso do teste lê o arquivo que o próprio executor criou
			instr = string(b)
		}
		cwd, _ := os.Getwd()
		b, _ := json.Marshal(map[string]any{"args": os.Args[1:], "stdin": stdin, "env": os.Environ(), "instr": instr, "cwd": cwd})
		_ = os.WriteFile(rec, b, 0o600) //nolint:gosec // G703: caminho temporário do teste
	}
	replay := func(name string) {
		b, err := os.ReadFile(filepath.Join(os.Getenv("FAKE_CLAUDE_GOLDEN"), name)) //nolint:gosec // G304: golden file do repositório
		if err != nil {
			panic(err)
		}
		_, _ = os.Stdout.Write(b)
	}
	switch mode {
	case "basic":
		replay("basic.jsonl")
	case "multi":
		replay("multi.jsonl")
	case "tool":
		fakeToolCall()
	case "stubborn": // saída inválida e ignora o SIGTERM
		signal.Ignore(syscall.SIGTERM)
		fmt.Println("isto não é json")
		time.Sleep(time.Minute)
	case "orphan": // termina normalmente, mas deixa um filho com o stdout aberto
		c := exec.Command("setsid", "sleep", "20") //nolint:noctx // o teste mede se o executor espera por ele
		c.Stdout = os.Stdout
		_ = c.Start()
		time.Sleep(100 * time.Millisecond) // o setsid precisa sair do grupo antes do fim
		replay("basic.jsonl")
	case "garbage":
		fmt.Println("isto não é json")
		time.Sleep(time.Minute) // o executor deve matar
	case "noresult":
		fmt.Fprintln(os.Stderr, "erro simulado no stderr")
		return 3
	case "slow", "ignore-term", "grandchild":
		if mode == "ignore-term" {
			signal.Ignore(syscall.SIGTERM)
		}
		if mode == "grandchild" {
			// Um neto que ignora SIGTERM: só o SIGKILL no grupo o derruba.
			c := exec.Command(os.Args[0]) //nolint:gosec,noctx // G204: o próprio binário de teste
			c.Env = []string{"FAKE_CLAUDE_MODE=sleeper", "FAKE_CLAUDE_PIDFILE=" + os.Getenv("FAKE_CLAUDE_PIDFILE")}
			_ = c.Start()
			for range 500 { // só transmite depois que o neto existe de fato
				if _, err := os.Stat(os.Getenv("FAKE_CLAUDE_PIDFILE")); err == nil { //nolint:gosec // G703: caminho temporário do teste
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		fmt.Println(`{"type":"system","subtype":"init","session_id":"11111111-2222-3333-4444-555555555555","model":"claude-haiku-5-5","tools":[],"mcp_servers":[]}`)
		for i := 0; ; i++ {
			fmt.Printf(`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"%d "}}}`+"\n", i)
			time.Sleep(20 * time.Millisecond)
		}
	case "sleeper":
		signal.Ignore(syscall.SIGTERM)
		_ = os.WriteFile(os.Getenv("FAKE_CLAUDE_PIDFILE"), []byte(strconv.Itoa(os.Getpid())), 0o600) //nolint:gosec // G703: caminho temporário do teste
		time.Sleep(time.Minute)
	}
	return 0
}

func readAll(f *os.File) (string, error) {
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := f.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String(), nil //nolint:nilerr // EOF encerra a leitura
		}
	}
}

func newTestExecutor(t *testing.T, mode string, extraEnv ...string) (*Executor, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	golden, _ := filepath.Abs(v)
	e, err := New(Options{
		Bin: self, TmpDir: filepath.Join(t.TempDir(), "tmp"), KillGrace: 300 * time.Millisecond,
		Getenv: func(k string) string {
			return map[string]string{"HOME": "/home/teste", "PATH": "/usr/bin", "LANG": "C.UTF-8", "ANTHROPIC_API_KEY": "sk-nao-pode-vazar"}[k]
		},
		Log: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(t.TempDir(), "record.json")
	// Variáveis do modo falso entram só nos testes (o ambiente real é a allowlist).
	e.env = append(e.env, "FAKE_CLAUDE_MODE="+mode, "FAKE_CLAUDE_GOLDEN="+golden, "FAKE_CLAUDE_RECORD="+rec)
	e.env = append(e.env, extraEnv...)
	return e, rec
}

func spec(t *testing.T) runtime.RunSpec {
	return runtime.RunSpec{RunID: "r1", Model: "haiku", Prompt: "Diga oi.", Workspace: t.TempDir(), MaxTurns: 5}
}

func TestExecuteBasic(t *testing.T) {
	e, rec := newTestExecutor(t, "basic")
	s := spec(t)
	s.Instructions = "Você é um revisor."
	s.Effort = "low"
	r := &executortest.Recorder{}
	res := e.Execute(context.Background(), s, r.Emit)
	if res.Status != runtime.StatusCompleted || res.Result == "" || res.SessionID == "" {
		t.Fatalf("resultado: %+v", res)
	}
	evs := r.Snapshot()
	if evs[0].Kind != runtime.KindRunStarted || text(evs) != res.Result {
		t.Fatalf("eventos: %+v", evs)
	}

	var got struct {
		Args  []string `json:"args"`
		Stdin string   `json:"stdin"`
		Env   []string `json:"env"`
		Instr string   `json:"instr"`
		Cwd   string   `json:"cwd"`
	}
	b, err := os.ReadFile(rec) //nolint:gosec // G304: caminho temporário do teste
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(b, &got)
	if got.Stdin != "Diga oi." || slices.Contains(got.Args, "Diga oi.") {
		t.Fatalf("prompt deve ir só por stdin: args=%v stdin=%q", got.Args, got.Stdin)
	}
	if got.Instr != "Você é um revisor." || got.Cwd != s.Workspace {
		t.Fatalf("instruções %q, cwd %q", got.Instr, got.Cwd)
	}
	for _, kv := range got.Env {
		if strings.HasPrefix(kv, "ANTHROPIC_API_KEY") {
			t.Fatal("variável fora da allowlist vazou para o processo")
		}
	}
	if !slices.Contains(got.Env, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1") || !slices.Contains(got.Env, "HOME=/home/teste") {
		t.Fatalf("ambiente: %v", got.Env)
	}
	files, _ := os.ReadDir(e.tmpDir)
	if len(files) != 0 {
		t.Fatal("arquivo de instruções não foi apagado")
	}
}

func TestArgs(t *testing.T) {
	s := runtime.RunSpec{Model: "opus", Effort: "high", MaxTurns: 7, ResumeSessionID: "8ad2211f-03a7-4dc2-ab11-69e89c889fff"}
	args, err := Args(s, "/tmp/i.md", "")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"--restricted", "--strict-mcp-config", "--permission-prompts none", "--model opus",
		"--effort high", "--max-turns 7", "--append-system-prompt-file /tmp/i.md", "--resume 8ad2211f"} {
		if !strings.Contains(joined, want) {
			t.Errorf("sem %q: %s", want, joined)
		}
	}
	if i := slices.Index(args, "--tools"); i < 0 || args[i+1] != "" {
		t.Fatal("--tools deve ser vazio")
	}
	for _, forbidden := range []string{"--allowedTools", "--allowed-tools", "--bare", "--dangerously-skip-permissions"} {
		if slices.Contains(args, forbidden) {
			t.Fatalf("flag proibida %s", forbidden)
		}
	}
	for _, bad := range []runtime.RunSpec{
		{Model: "--dangerously-skip-permissions"}, {Model: "opus", Effort: "-x"},
		{Model: "opus", ResumeSessionID: "--fork-session"}, {Model: "opus", MaxTurns: 1000},
	} {
		if _, err := Args(bad, "", ""); err == nil {
			t.Errorf("aceitou %+v", bad)
		}
	}
}

func TestUnauthorizedCapabilityKillsRun(t *testing.T) {
	e, _ := newTestExecutor(t, "multi")
	res := e.Execute(context.Background(), spec(t), (&executortest.Recorder{}).Emit)
	if res.Status != runtime.StatusFailed || !strings.Contains(res.Error, "não autorizada") {
		t.Fatalf("conectores deveriam abortar: %+v", res)
	}
}

func TestGarbageAndNoResult(t *testing.T) {
	e, _ := newTestExecutor(t, "garbage")
	start := time.Now()
	if res := e.Execute(context.Background(), spec(t), (&executortest.Recorder{}).Emit); res.Status != runtime.StatusFailed {
		t.Fatalf("saída inválida: %+v", res)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("não matou o processo com saída inválida")
	}
	e, _ = newTestExecutor(t, "noresult")
	res := e.Execute(context.Background(), spec(t), (&executortest.Recorder{}).Emit)
	if res.Status != runtime.StatusFailed || !strings.Contains(res.Error, "código 3") || strings.Contains(res.Error, "stderr") {
		t.Fatalf("sem result: %+v", res)
	}
}

func cancelAfterStart(t *testing.T, e *Executor) (runtime.RunFinished, time.Duration) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &executortest.Recorder{}
	done := make(chan runtime.RunFinished, 1)
	go func() { done <- e.Execute(ctx, spec(t), r.Emit) }()
	for len(r.Snapshot()) < 3 {
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	cancel()
	select {
	case res := <-done:
		return res, time.Since(start)
	case <-time.After(10 * time.Second):
		t.Fatal("Execute não voltou após cancelar")
	}
	return runtime.RunFinished{}, 0
}

func TestRejectedOutputEscalatesToSIGKILL(t *testing.T) {
	e, _ := newTestExecutor(t, "stubborn")
	start := time.Now()
	res := e.Execute(context.Background(), spec(t), (&executortest.Recorder{}).Emit)
	if res.Status != runtime.StatusFailed || time.Since(start) > 10*time.Second {
		t.Fatalf("%+v em %v", res, time.Since(start))
	}
}

func TestOrphanHoldingStdoutDoesNotBlock(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("sem setsid")
	}
	e, _ := newTestExecutor(t, "orphan", "PATH="+os.Getenv("PATH"))
	start := time.Now()
	res := e.Execute(context.Background(), spec(t), (&executortest.Recorder{}).Emit)
	if res.Status != runtime.StatusCompleted || time.Since(start) > 10*time.Second {
		t.Fatalf("%+v em %v", res, time.Since(start))
	}
}

func TestCancelTerminatesProcess(t *testing.T) {
	e, _ := newTestExecutor(t, "slow")
	res, took := cancelAfterStart(t, e)
	if res.Status != runtime.StatusCancelled || res.SessionID == "" || took > 2*time.Second {
		t.Fatalf("cancelamento: %+v em %v", res, took)
	}
}

func TestCancelEscalatesToSIGKILL(t *testing.T) {
	e, _ := newTestExecutor(t, "ignore-term")
	res, took := cancelAfterStart(t, e)
	if res.Status != runtime.StatusCancelled || took > 3*time.Second {
		t.Fatalf("processo que ignora SIGTERM: %+v em %v", res, took)
	}
}

func TestCancelKillsGrandchildren(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "neto.pid")
	e, _ := newTestExecutor(t, "grandchild", "FAKE_CLAUDE_PIDFILE="+pidfile)
	cancelAfterStart(t, e)
	var pid int
	for range 100 {
		if b, err := os.ReadFile(pidfile); err == nil { //nolint:gosec // G304: caminho temporário do teste
			pid, _ = strconv.Atoi(string(b))
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("neto não registrou o pid")
	}
	for range 100 {
		if syscall.Kill(pid, 0) != nil {
			return // morreu
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatal("processo neto sobreviveu ao cancelamento")
}

func TestNewRequiresBinary(t *testing.T) {
	if _, err := New(Options{Bin: "", TmpDir: t.TempDir(), Getenv: func(string) string { return "" }, Log: slog.New(slog.DiscardHandler)}); err == nil {
		t.Skip("há um claude no PATH desta máquina; o caso de ausência não se aplica")
	}
}

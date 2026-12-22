package claudecli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/runtime"
	"github.com/GabrielPSMartins/regente/internal/runtime/executortest"
)

// fakeToolCall faz o papel do claude com o servidor MCP: lê o mcp-config, pede
// permissão pela ponte e põe a resposta no result.
func fakeToolCall() {
	i := slices.Index(os.Args, "--mcp-config")
	raw, err := os.ReadFile(os.Args[i+1]) //nolint:gosec // G703: arquivo criado pelo próprio executor
	var cfg struct {
		MCPServers map[string]struct {
			Args []string
			Env  map[string]string
		} `json:"mcpServers"`
	}
	if err != nil || json.Unmarshal(raw, &cfg) != nil {
		panic("mcp-config ilegível")
	}
	fi, _ := os.Stat(os.Args[i+1]) //nolint:gosec // G703: idem
	env := cfg.MCPServers["regente"].Env
	const sid = "11111111-2222-3333-4444-555555555555"
	fmt.Println(`{"type":"system","subtype":"init","session_id":"` + sid + `","model":"claude-haiku-5-5","tools":["Bash","Yield"],"mcp_servers":[{"name":"regente"}]}`)
	p, err := AskBridge(context.Background(), env[EnvSocket], env[EnvToken], "Bash", json.RawMessage(`{"command":"ls"}`))
	_, bad := AskBridge(context.Background(), env[EnvSocket], "token errado", "Bash", json.RawMessage(`{}`))
	out, _ := json.Marshal(fmt.Sprintf("allow=%v input=%s err=%v intruso=%v modo=%o args=%v", p.Allow, p.Input, err, bad != nil, fi.Mode().Perm(), cfg.MCPServers["regente"].Args))
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"session_id":"` + sid + `","result":` + string(out) + `}`)
}

func toolSpec(t *testing.T, auth runtime.Authorize) runtime.RunSpec {
	t.Helper()
	s := spec(t)
	s.Tools, s.Authorize = []string{"Bash"}, auth
	return s
}

func TestBridgeEndToEnd(t *testing.T) {
	e, _ := newTestExecutor(t, "tool")
	e.selfBin = "/usr/bin/regente"
	calls := 0
	res := e.Execute(context.Background(), toolSpec(t, func(_ context.Context, tool string, in json.RawMessage) runtime.Permission {
		calls++
		return runtime.Permission{Allow: tool == "Bash" && string(in) == `{"command":"ls"}`, Input: json.RawMessage(`{"command":"ls -a"}`)}
	}), (&executortest.Recorder{}).Emit)
	if want := `allow=true input={"command":"ls -a"} err=<nil> intruso=true modo=600 args=[mcp permission]`; res.Result != want || calls != 1 {
		t.Fatalf("%+v (%d chamadas)", res, calls)
	}
	if files, _ := os.ReadDir(e.tmpDir); len(files) != 0 {
		t.Fatalf("sobraram arquivos: %v", files)
	}
}

func TestBridgePanicDenies(t *testing.T) {
	e, _ := newTestExecutor(t, "tool")
	e.selfBin = "/usr/bin/regente"
	res := e.Execute(context.Background(), toolSpec(t, func(context.Context, string, json.RawMessage) runtime.Permission { panic("x") }),
		(&executortest.Recorder{}).Emit)
	if !strings.HasPrefix(res.Result, "allow=false") {
		t.Fatalf("%+v", res)
	}
}

// Cancelar a execução, ou o cliente sumir, solta quem espera pela pessoa.
func TestBridgeReleasesWaiters(t *testing.T) {
	waiting := func(started chan<- struct{}, ended chan<- error) runtime.Authorize {
		return func(ctx context.Context, _ string, _ json.RawMessage) runtime.Permission {
			started <- struct{}{}
			<-ctx.Done()
			ended <- ctx.Err()
			return runtime.Permission{Allow: true}
		}
	}
	t.Run("execução cancelada", func(t *testing.T) {
		e, _ := newTestExecutor(t, "tool")
		e.selfBin = "/usr/bin/regente"
		started, ended := make(chan struct{}, 1), make(chan error, 1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan runtime.RunFinished, 1)
		go func() { done <- e.Execute(ctx, toolSpec(t, waiting(started, ended)), (&executortest.Recorder{}).Emit) }()
		<-started
		cancel()
		select {
		case res := <-done:
			if res.Status != runtime.StatusCancelled || !errors.Is(<-ended, context.Canceled) {
				t.Fatalf("%+v", res)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Execute preso")
		}
	})
	t.Run("cliente some", func(t *testing.T) {
		e, _ := newTestExecutor(t, "tool")
		e.selfBin = "/usr/bin/regente"
		started, ended := make(chan struct{}, 1), make(chan error, 1)
		b, err := e.startBridge(context.Background(), waiting(started, ended))
		if err != nil {
			t.Fatal(err)
		}
		defer b.close()
		cctx, cancel := context.WithCancel(context.Background())
		go func() { <-started; cancel() }()
		if _, err := AskBridge(cctx, filepath.Join(b.dir, "s"), b.token, "Bash", json.RawMessage(`{}`)); err == nil {
			t.Fatal("cliente cancelado recebeu resposta")
		}
		select {
		case err := <-ended:
			if err == nil {
				t.Fatal("solto sem motivo")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("o pedido continuou esperando")
		}
	})
}

func TestBridgeLongTmpDir(t *testing.T) {
	e, _ := newTestExecutor(t, "tool")
	e.tmpDir = filepath.Join(t.TempDir(), strings.Repeat("x", 120))
	if err := os.MkdirAll(e.tmpDir, 0o700); err != nil {
		t.Fatal(err)
	}
	e.selfBin = "/usr/bin/regente"
	b, err := e.startBridge(context.Background(), func(context.Context, string, json.RawMessage) runtime.Permission { return runtime.Permission{} })
	if err != nil {
		t.Fatal(err)
	}
	b.close()
	if _, err := os.Stat(b.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("diretório da ponte não foi apagado: %v", err)
	}
}

func TestToolArgs(t *testing.T) {
	s := runtime.RunSpec{Model: "haiku", Tools: []string{"Read", "Bash"}}
	args, err := Args(s, "", "/tmp/m.json")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"--restricted --strict-mcp-config", "--mcp-config /tmp/m.json", "--tools Read,Bash",
		"--permission-prompt-tool mcp__regente__permission_prompt", `"ask":["Read","Bash"]`} {
		if !strings.Contains(joined, want) {
			t.Errorf("sem %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "--permission-prompts") || strings.Contains(joined, "allowedTools") {
		t.Errorf("flag indevida: %s", joined)
	}
	for name, bad := range map[string]struct {
		tools []string
		cfg   string
	}{"sem aprovador": {[]string{"Bash"}, ""}, "aprovador sem ferramentas": {nil, "/tmp/m.json"}, "flag": {[]string{"--x"}, "/m"}, "vírgula": {[]string{"Read,Bash"}, "/m"}, "default": {[]string{"default"}, "/m"}} {
		if _, err := Args(runtime.RunSpec{Model: "haiku", Tools: bad.tools}, "", bad.cfg); err == nil {
			t.Errorf("%s: aceitou", name)
		}
	}
	e, _ := newTestExecutor(t, "tool") // sem SelfBin e sem Authorize
	if res := e.Execute(context.Background(), toolSpec(t, nil), (&executortest.Recorder{}).Emit); res.Status != runtime.StatusFailed {
		t.Fatalf("executou sem aprovador: %+v", res)
	}
}

package claudecli

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GabrielPSMartins/regente/internal/runtime"
)

// parseFile alimenta o parser com um golden file inteiro.
func parseFile(t *testing.T, path string, expect *Expectation) ([]runtime.Event, *Parser, error) {
	t.Helper()
	f, err := os.Open(path) //nolint:gosec // G304: golden file do repositório
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p := NewParser(expect)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	var evs []runtime.Event
	for sc.Scan() {
		out, err := p.Feed(sc.Bytes())
		if err != nil {
			return evs, p, err
		}
		evs = append(evs, out...)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return evs, p, nil
}

func goldenDirs(t *testing.T) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join("..", "..", "..", "testdata", "stream-json", "v*"))
	if err != nil || len(dirs) == 0 {
		t.Fatalf("sem golden files: %v", err)
	}
	return dirs
}

func text(evs []runtime.Event) string {
	var b strings.Builder
	for _, e := range evs {
		if e.Kind == runtime.KindTextDelta {
			b.WriteString(e.Text)
		}
	}
	return b.String()
}

func count(evs []runtime.Event, k runtime.Kind) int {
	n := 0
	for _, e := range evs {
		if e.Kind == k {
			n++
		}
	}
	return n
}

// Todo golden file, de toda versão, precisa ser lido sem erro e respeitar o
// formato básico (spike §9 item 5).
func TestAllGoldenFiles(t *testing.T) {
	for _, dir := range goldenDirs(t) {
		files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		for _, path := range files {
			t.Run(filepath.Base(dir)+"/"+filepath.Base(path), func(t *testing.T) {
				evs, p, err := parseFile(t, path, nil)
				if err != nil {
					t.Fatal(err)
				}
				if count(evs, runtime.KindRunStarted) > 1 {
					t.Fatal("mais de um run_started")
				}
				if len(evs) > 0 && evs[0].Kind != runtime.KindRunStarted {
					t.Fatalf("primeiro evento %s", evs[0].Kind)
				}
				fin := p.Finished()
				if fin == nil {
					switch filepath.Base(path) {
					case "cancel.jsonl", "approver-missing.jsonl": // o CLI sai sem result
					default:
						t.Fatal("sem result")
					}
					return
				}
				if p.SessionID() != fin.SessionID {
					t.Fatalf("sessão do init %q != do result %q", p.SessionID(), fin.SessionID)
				}
			})
		}
	}
}

const v = "../../../testdata/stream-json/v2.1.340/"

func TestBasicTextAndUsage(t *testing.T) {
	evs, p, err := parseFile(t, v+"basic.jsonl", &Expectation{Tools: []string{}, MCPServers: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	fin := p.Finished()
	if fin.Status != runtime.StatusCompleted || text(evs) != fin.Result || fin.Result == "" {
		t.Fatalf("texto %q vs result %q (%s)", text(evs), fin.Result, fin.Status)
	}
	if fin.Usage.OutputTokens != 4 || fin.Usage.CacheCreationTokens != 5859 || fin.CostUSD <= 0 || fin.NumTurns != 1 {
		t.Fatalf("uso: %+v custo %v turnos %d", fin.Usage, fin.CostUSD, fin.NumTurns)
	}
	if evs[0].Started.CLIVersion != "2.1.340" || evs[0].Started.Model == "" {
		t.Fatalf("started: %+v", evs[0].Started)
	}
	if count(evs, runtime.KindRateLimit) != 1 {
		t.Fatal("rate_limit_event não mapeado")
	}

}

// Os golden files têm as janelas zeradas pela sanitização; aqui os valores
// são distintos. O orçamento depende do resetsAt de cada janela (ADR-018).
func TestRateLimitWindows(t *testing.T) {
	evs, err := NewParser(nil).Feed([]byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":100,
		"unifiedWindows":{"five_hour":{"utilization":0.67,"resetsAt":100},"seven_day":{"utilization":0.61}}}}`))
	if err != nil || len(evs) != 1 {
		t.Fatalf("%v %v", evs, err)
	}
	rl := evs[0].RateLimit
	if rl.FiveHour != 0.67 || rl.SevenDay != 0.61 || rl.FiveHourResetsAt.Unix() != 100 || !rl.SevenDayResetsAt.IsZero() {
		t.Fatalf("janelas: %+v", rl)
	}
}

func TestToolCallsAndDenials(t *testing.T) {
	evs, _, err := parseFile(t, v+"perm-deny.jsonl", nil)
	if err != nil {
		t.Fatal(err)
	}
	var started, finished *runtime.ToolCall
	for _, e := range evs {
		switch e.Kind {
		case runtime.KindToolCallStarted:
			if started == nil {
				started = e.Tool
			}
		case runtime.KindToolCallFinished:
			if finished == nil {
				finished = e.Tool
			}
		}
	}
	if started == nil || started.Name != "Write" || !strings.Contains(started.Input, "file_path") {
		t.Fatalf("tool_call_started: %+v", started)
	}
	if finished == nil || finished.ID != started.ID || !finished.IsError || finished.Output == "" {
		t.Fatalf("tool_call_finished: %+v", finished)
	}

	evs, p, err := parseFile(t, v+"restricted-resume-deny.jsonl", &Expectation{Tools: []string{"Write"}, MCPServers: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if count(evs, runtime.KindPermissionDenied) != 1 || p.Finished().Status != runtime.StatusCompleted {
		t.Fatalf("permission_denied: %d", count(evs, runtime.KindPermissionDenied))
	}
}

func TestErrorResultIsFailed(t *testing.T) {
	_, p, err := parseFile(t, v+"budget.jsonl", nil)
	if err != nil {
		t.Fatal(err)
	}
	fin := p.Finished()
	if fin.Status != runtime.StatusFailed || !strings.Contains(fin.Error, "error_max_budget_usd") {
		t.Fatalf("budget: %+v", fin)
	}
	if fin.Usage.OutputTokens == 0 {
		t.Fatal("uso deveria vir de modelUsage quando usage está zerado")
	}
}

// Sem --strict-mcp-config, os conectores do claude.ai entram no segundo init
// (spike §10.1). O parser precisa abortar.
func TestUnexpectedCapabilitiesAbort(t *testing.T) {
	_, _, err := parseFile(t, v+"multi.jsonl", &Expectation{Tools: []string{}, MCPServers: []string{}})
	if !errors.Is(err, ErrUnexpectedCapability) {
		t.Fatalf("conectores inesperados não abortaram: %v", err)
	}
	if _, _, err := parseFile(t, v+"canary-restricted.jsonl", &Expectation{Tools: []string{}, MCPServers: []string{}}); err != nil {
		t.Fatalf("modo restrito deveria passar: %v", err)
	}
	if _, _, err := parseFile(t, v+"mcp.jsonl", &Expectation{Tools: []string{}, MCPServers: []string{}}); !errors.Is(err, ErrUnexpectedCapability) {
		t.Fatalf("servidor MCP não pedido deveria abortar: %v", err)
	}
}

func TestCancelHasNoResult(t *testing.T) {
	evs, p, err := parseFile(t, v+"cancel.jsonl", nil)
	if err != nil || p.Finished() != nil || text(evs) == "" {
		t.Fatalf("cancel: err=%v fin=%v texto=%q", err, p.Finished(), text(evs))
	}
}

func TestStrictOnRequiredFields(t *testing.T) {
	for _, bad := range []string{
		`não é json`,
		`{"subtype":"init"}`,
		`{"type":"system","subtype":"init"}`,
		`{"type":"result","subtype":"success"}`,
	} {
		if _, err := NewParser(nil).Feed([]byte(bad)); err == nil {
			t.Errorf("aceitou %s", bad)
		}
	}
	// Tipos e campos novos são ignorados.
	if evs, err := NewParser(nil).Feed([]byte(`{"type":"algo_novo","x":1}`)); err != nil || len(evs) != 0 {
		t.Fatalf("tipo novo: %v %v", evs, err)
	}
}

func FuzzFeed(f *testing.F) {
	for _, s := range []string{`{"type":"system","subtype":"init","session_id":"s","tools":[]}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"oi"}}}`,
		`{"type":"result","subtype":"success","session_id":"s","result":"x"}`, `{"type":"user","message":{"content":"x"}}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(_ *testing.T, b []byte) {
		_, _ = NewParser(&Expectation{Tools: []string{}, MCPServers: []string{}}).Feed(b) // não pode dar panic
	})
}

func TestTruncateKeepsUTF8(t *testing.T) {
	s := truncate(strings.Repeat("ç", 10), 5)
	if !strings.HasSuffix(s, "…") || strings.ContainsRune(s, '�') || len(s) > 5+len("…") {
		t.Fatalf("%q", s)
	}
}

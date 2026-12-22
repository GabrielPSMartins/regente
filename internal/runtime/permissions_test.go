package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/eventbus"
	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/runtime"
	"github.com/GabrielPSMartins/regente/internal/runtime/fake"
)

// policyStub responde um veredito por chamada, na ordem; o último se repete.
type policyStub struct {
	vs  []runtime.Verdict
	err error
	n   int
}

func (p *policyStub) Check(_ context.Context, _, _ string, input json.RawMessage) (runtime.Verdict, error) {
	v := p.vs[min(p.n, len(p.vs)-1)]
	p.n++
	if v.Input == nil {
		v.Input = input
	}
	return v, p.err
}

type approverStub struct {
	ok  bool
	err error
	got []runtime.ApprovalRequest
}

func (a *approverStub) Ask(_ context.Context, r runtime.ApprovalRequest, notify func(runtime.ApprovalInfo)) (bool, string, error) {
	a.got = append(a.got, r)
	notify(runtime.ApprovalInfo{ID: "ap1", Tool: r.Tool, Status: "pending"})
	return a.ok, "resposta da pessoa", a.err
}

type failingAudit struct{ recorder }

func (f *failingAudit) Record(ctx context.Context, e auditlog.Entry) error {
	if e.Action == "tool.authorize" {
		return errors.New("auditoria fora")
	}
	return f.recorder.Record(ctx, e)
}

func TestAuthorize(t *testing.T) {
	ask, allow := runtime.Verdict{Decision: "ask", Reason: "pergunta"}, runtime.Verdict{Decision: "allow", Reason: "regra"}
	const bash = `/tool Bash {"command":"ls"}`
	for name, tc := range map[string]struct {
		prompt   string
		verdicts []runtime.Verdict
		polErr   error
		approver approverStub
		badAudit bool
		want     string // trecho da resposta do fake
		asked    int
	}{
		"política libera":               {bash, []runtime.Verdict{allow}, nil, approverStub{}, false, `executaria Bash {"command":"ls"}`, 0},
		"usa a entrada da política":     {bash, []runtime.Verdict{{Decision: "allow", Input: json.RawMessage(`{"command":"fixo"}`)}}, nil, approverStub{}, false, `{"command":"fixo"}`, 0},
		"política nega":                 {bash, []runtime.Verdict{{Decision: "deny", Reason: "proibido"}}, nil, approverStub{}, false, "negado: proibido", 0},
		"veredito vazio nega":           {bash, []runtime.Verdict{{}}, nil, approverStub{}, false, "negado", 0},
		"política com erro":             {bash, []runtime.Verdict{allow}, errors.New("x"), approverStub{}, false, "negado: erro ao avaliar", 0},
		"ferramenta não listada":        {`/tool Write {"file_path":"x"}`, []runtime.Verdict{allow}, nil, approverStub{}, false, "negado: ferramenta não liberada", 0},
		"pessoa aprova":                 {bash, []runtime.Verdict{ask}, nil, approverStub{ok: true}, false, "executaria Bash", 1},
		"pessoa nega":                   {bash, []runtime.Verdict{ask}, nil, approverStub{}, false, "negado: resposta da pessoa", 1},
		"aprovador falha":               {bash, []runtime.Verdict{ask}, nil, approverStub{ok: true, err: errors.New("x")}, false, "negado", 1},
		"regra nega na espera":          {bash, []runtime.Verdict{ask, {Decision: "deny"}}, nil, approverStub{ok: true}, false, "negado: a política ou o caminho mudou", 1},
		"caminho muda na espera":        {bash, []runtime.Verdict{ask, {Decision: "ask", Input: json.RawMessage(`{"outro":1}`)}}, nil, approverStub{ok: true}, false, "negado: a política ou o caminho mudou", 1},
		"link do padrão muda na espera": {bash, []runtime.Verdict{{Decision: "ask", Target: "src"}, {Decision: "ask", Target: "secrets"}}, nil, approverStub{ok: true}, false, "negado: a política ou o caminho mudou", 1},
		"sem auditoria":                 {bash, []runtime.Verdict{allow}, nil, approverStub{}, true, "negado: falha ao registrar", 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fixture{bus: eventbus.New[runtime.Event](1024), audit: &recorder{}}
			var audit auditlog.Logger = f.audit
			if tc.badAudit {
				audit = &failingAudit{}
			}
			f.svc = runtime.NewService(runtime.Config{WorkspaceRoot: filepath.Join(t.TempDir(), "ws")},
				agentsStub{"a1": {ID: "a1", Owner: "gabriel", Model: "haiku", MaxTurns: 5, MaxDuration: time.Minute, Tools: []string{"Bash"}}},
				runtime.LocalRunner{UserID: "gabriel", Executor: fake.Executor{}}, &gate{},
				runtime.Permissions{Policy: &policyStub{vs: tc.verdicts, err: tc.polErr}, Approver: &tc.approver},
				f.bus, audit, slog.New(slog.DiscardHandler))
			t.Cleanup(func() { _ = f.svc.Close(context.Background()) })

			run, evs := collect(t, f, runtime.StartRequest{UserID: "gabriel", AgentID: "a1", Prompt: tc.prompt})
			if res := run.Result().Result; !strings.Contains(res, tc.want) {
				t.Fatalf("resposta %q, queria %q", res, tc.want)
			}
			denied, approvals := 0, 0
			for i, ev := range evs {
				if ev.Seq != i+1 {
					t.Fatalf("seq fora de ordem: %+v", ev)
				}
				switch ev.Kind {
				case runtime.KindPermissionDenied:
					denied++
				case runtime.KindApproval:
					approvals++
				}
			}
			wantDenied := 0
			if strings.HasPrefix(tc.want, "negado") {
				wantDenied = 1
			}
			if denied != wantDenied || approvals != tc.asked || len(tc.approver.got) != tc.asked {
				t.Fatalf("negações %d, avisos %d, pedidos %d", denied, approvals, len(tc.approver.got))
			}
			if tc.badAudit {
				return
			}
			es := f.audit.find("tool.authorize")
			if len(es) != 1 || (es[0].Outcome == auditlog.Success) != (wantDenied == 0) || (es[0].Details["approval_id"] == "ap1") != (tc.asked == 1) {
				t.Fatalf("auditoria: %+v", es)
			}
		})
	}
}

package agents

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/db"
	"github.com/GabrielPSMartins/regente/migrations"
)

type recorder struct {
	mu sync.Mutex
	es []auditlog.Entry
}

func (r *recorder) Record(_ context.Context, e auditlog.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.es = append(r.es, e)
	return nil
}

func (r *recorder) last() auditlog.Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.es[len(r.es)-1]
}

func setup(t *testing.T) (*Service, *recorder) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, db.Options{Path: filepath.Join(t.TempDir(), "r.db"), Migrations: migrations.FS})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, u := range []string{"u1", "u2"} { // owner é chave estrangeira para users
		if _, err := d.Write.ExecContext(ctx, `INSERT INTO users (id, username, password_hash, role, totp_nonce, totp_secret, created_at, updated_at)
			VALUES (?, ?, 'x', 'member', zeroblob(12), x'00', '', '')`, u, u); err != nil {
			t.Fatal(err)
		}
	}
	rec := &recorder{}
	return NewService(NewSQLiteRepository(d), busy{}, rec), rec
}

func TestSpecValidation(t *testing.T) {
	ok, err := Spec{Name: "  Revisor  "}.normalize()
	if err != nil || ok.Name != "Revisor" || ok.Model != DefaultModel || ok.MaxTurns != DefaultMaxTurns || ok.MaxDurationS != 900 {
		t.Fatalf("padrões: %+v %v", ok, err)
	}
	for _, s := range []Spec{
		{Name: "a", Model: "opus"}, {Name: "a", Model: "haiku", Effort: "max"},
		{Name: "a", Model: "claude-opus-5-5"}, {Name: "Análise de código 🚀"},
	} {
		if _, err := s.normalize(); err != nil {
			t.Errorf("válido recusado %+v: %v", s, err)
		}
	}
	for name, s := range map[string]Spec{
		"nome vazio":       {Name: "  "},
		"nome longo":       {Name: strings.Repeat("a", 65)},
		"controle":         {Name: "a\x1b[31m"},
		"modelo":           {Name: "a", Model: "gpt-4"},
		"modelo injeção":   {Name: "a", Model: "opus --dangerously-skip-permissions"},
		"esforço":          {Name: "a", Effort: "turbo"},
		"turnos":           {Name: "a", MaxTurns: 101},
		"duração curta":    {Name: "a", MaxDurationS: 10},
		"duração longa":    {Name: "a", MaxDurationS: 99999},
		"instruções":       {Name: "a", Instructions: strings.Repeat("x", MaxInstructionsLen+1)},
		"utf-8 inválido":   {Name: "a", Instructions: "\xff"},
		"descrição grande": {Name: "a", Description: strings.Repeat("d", 501)},
	} {
		var ve *ValidationError
		if _, err := s.normalize(); !errors.As(err, &ve) {
			t.Errorf("%s: deveria falhar: %v", name, err)
		}
	}
	_, err = Spec{Name: "", Model: "x", Effort: "y"}.normalize()
	var ve *ValidationError
	if !errors.As(err, &ve) || len(ve.Problems) != 3 {
		t.Fatalf("deveria listar todos os problemas: %v", err)
	}
}

func TestCRUDAndOwnership(t *testing.T) {
	s, rec := setup(t)
	ctx := context.Background()
	a, err := s.Create(ctx, "u1", Spec{Name: "Revisor", Model: "haiku", Instructions: "Revise código.", MaxDurationS: 120})
	if err != nil {
		t.Fatal(err)
	}
	if e := rec.last(); e.Action != "agent.create" || e.Target != "agent:"+a.ID || e.Outcome != auditlog.Success {
		t.Fatalf("auditoria: %+v", e)
	}
	got, err := s.Get(ctx, "u1", a.ID)
	if err != nil || got.MaxDuration != 2*time.Minute || got.Instructions != "Revise código." {
		t.Fatalf("Get: %+v %v", got, err)
	}
	if _, err := s.Create(ctx, "u1", Spec{Name: "Revisor"}); !errors.Is(err, ErrNameConflict) {
		t.Fatalf("nome repetido: %v", err)
	}
	if _, err := s.Create(ctx, "u2", Spec{Name: "Revisor"}); err != nil {
		t.Fatalf("mesmo nome para outra pessoa: %v", err)
	}

	for name, op := range map[string]func() error{
		"get":    func() error { _, err := s.Get(ctx, "u2", a.ID); return err },
		"update": func() error { _, err := s.Update(ctx, "u2", a.ID, Spec{Name: "x"}); return err },
		"delete": func() error { return s.Delete(ctx, "u2", a.ID) },
	} {
		if err := op(); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s por outra pessoa: %v", name, err)
		}
	}
	if e := rec.last(); e.Outcome != auditlog.Denied {
		t.Fatalf("negação não auditada: %+v", e)
	}

	up, err := s.Update(ctx, "u1", a.ID, Spec{Name: "Revisor", Model: "opus", Instructions: "novas"})
	if err != nil || up.Model != "opus" || up.MaxDuration != DefaultMaxDuration {
		t.Fatalf("Update: %+v %v", up, err)
	}
	if d := rec.last().Details; d["model"] != "haiku → opus" || d["instructions"] != "alteradas" {
		t.Fatalf("diff na auditoria: %v", d)
	}
	if strings.Contains(rec.last().Details["instructions"], "novas") {
		t.Fatal("conteúdo das instruções na auditoria")
	}

	list, _ := s.List(ctx, "u1")
	if len(list) != 1 {
		t.Fatalf("lista: %d", len(list))
	}
	if err := s.Delete(ctx, "u1", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "u1", a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("após delete: %v", err)
	}
}

type userKey struct{}

func TestHTTP(t *testing.T) {
	s, _ := setup(t)
	mux := http.NewServeMux()
	who := func(ctx context.Context) (string, bool) { u, ok := ctx.Value(userKey{}).(string); return u, ok }
	NewHandler(s, who, slog.New(slog.DiscardHandler)).Register(mux, func(h http.Handler) http.Handler { return h })

	do := func(user, method, url, body string) *httptest.ResponseRecorder {
		ctx := context.Background()
		if user != "" {
			ctx = context.WithValue(ctx, userKey{}, user)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, method, url, strings.NewReader(body)))
		return rec
	}

	rec := do("u1", "POST", "/api/agents", `{"name":"Revisor","model":"haiku","max_duration_s":300}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var a struct {
		ID           string `json:"id"`
		MaxDurationS int    `json:"max_duration_s"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &a)
	if a.MaxDurationS != 300 {
		t.Fatalf("max_duration_s: %s", rec.Body)
	}
	if rec := do("u1", "POST", "/api/agents", `{"name":"","model":"gpt"}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), "problems") {
		t.Fatalf("inválido: %d %s", rec.Code, rec.Body)
	}
	if rec := do("u1", "POST", "/api/agents", `{"name":"x","owner":"u2"}`); rec.Code != 400 {
		t.Fatalf("owner no corpo deveria ser recusado: %d", rec.Code)
	}
	if rec := do("u2", "GET", "/api/agents/"+a.ID, ""); rec.Code != 404 {
		t.Fatalf("agente alheio: %d", rec.Code)
	}
	if rec := do("u1", "PUT", "/api/agents/"+a.ID, `{"name":"Revisor 2"}`); rec.Code != 200 {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	if rec := do("u1", "GET", "/api/agents", ""); !strings.Contains(rec.Body.String(), "Revisor 2") {
		t.Fatalf("list: %s", rec.Body)
	}
	if rec := do("", "GET", "/api/agents", ""); rec.Code != 401 {
		t.Fatalf("sem usuário: %d", rec.Code)
	}
	if rec := do("u1", "DELETE", "/api/agents/"+a.ID, ""); rec.Code != 204 {
		t.Fatalf("delete: %d", rec.Code)
	}
}

// busy é um ActiveRuns de teste: agentes marcados estão executando.
type busy map[string]bool

func (b busy) AgentBusy(id string) bool { return b[id] }

func TestDeleteRefusedWhileRunning(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	a, err := s.Create(ctx, "u1", Spec{Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	s.runs = busy{a.ID: true}
	if err := s.Delete(ctx, "u1", a.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("apagou agente em execução: %v", err)
	}
	s.runs = busy{}
	if err := s.Delete(ctx, "u1", a.ID); err != nil {
		t.Fatal(err)
	}
}

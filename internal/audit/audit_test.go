package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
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
	"github.com/GabrielPSMartins/regente/internal/platform/logging"
	"github.com/GabrielPSMartins/regente/migrations"
)

var testKey = bytes.Repeat([]byte{0x42}, 32)

func setup(t *testing.T) (*Service, *db.DB) {
	t.Helper()
	d, err := db.Open(context.Background(), db.Options{Path: filepath.Join(t.TempDir(), "r.db"), Migrations: migrations.FS})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return NewService(NewSQLiteStore(d), testKey, slog.New(slog.DiscardHandler)), d
}

func entry(i int) auditlog.Entry {
	return auditlog.Entry{Actor: "user:1", Action: "teste.evento", Target: fmt.Sprintf("obj:%d", i), Outcome: auditlog.Success,
		Details: map[string]string{"i": fmt.Sprint(i)}}
}

func record(t *testing.T, s *Service, n int) {
	t.Helper()
	for i := range n {
		if err := s.Record(context.Background(), entry(i)); err != nil {
			t.Fatal(err)
		}
	}
}

func mustVerify(t *testing.T, s *Service) Verification {
	t.Helper()
	v, err := s.Verify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestChainVerifies(t *testing.T) {
	s, _ := setup(t)
	if v := mustVerify(t, s); !v.OK || v.Checked != 0 {
		t.Fatalf("cadeia vazia: %+v", v)
	}
	ctx := logging.WithRequestID(context.Background(), "req-7")
	if err := s.Record(ctx, entry(0)); err != nil {
		t.Fatal(err)
	}
	record(t, s, 9)
	v := mustVerify(t, s)
	if !v.OK || v.Checked != 10 {
		t.Fatalf("verificação: %+v", v)
	}
	evs, _ := s.List(context.Background(), 0, 1)
	if evs[0].RequestID != "req-7" || !bytes.Equal(evs[0].PrevHash, GenesisHash()) {
		t.Fatalf("primeiro evento: %+v", evs[0])
	}
}

func TestConcurrentAppendsStayContiguous(t *testing.T) {
	s, _ := setup(t)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Record(context.Background(), entry(i)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if v := mustVerify(t, s); !v.OK || v.Checked != 40 {
		t.Fatalf("concorrência quebrou a cadeia: %+v", v)
	}
}

func TestTriggersBlockUpdateAndDelete(t *testing.T) {
	s, d := setup(t)
	record(t, s, 1)
	ctx := context.Background()
	for _, q := range []string{`UPDATE audit_events SET actor = 'x'`, `DELETE FROM audit_events`} {
		if _, err := d.Write.ExecContext(ctx, q); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: deveria ser recusado: %v", q, err)
		}
	}
}

// Simula um atacante com acesso ao arquivo: remove os triggers e adultera.
func tamper(t *testing.T, d *db.DB, stmts ...string) {
	t.Helper()
	ctx := context.Background()
	for _, q := range append([]string{`DROP TRIGGER audit_events_no_update`, `DROP TRIGGER audit_events_no_delete`}, stmts...) {
		if _, err := d.Write.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestDetectsTampering(t *testing.T) {
	tests := []struct {
		name     string
		stmts    []string
		firstBad int64
	}{
		{"campo alterado", []string{`UPDATE audit_events SET actor = 'user:2' WHERE seq = 3`}, 3},
		{"details alterado", []string{`UPDATE audit_events SET details = '{"i":"999"}' WHERE seq = 4`}, 4},
		{"evento apagado no meio", []string{`DELETE FROM audit_events WHERE seq = 2`}, 2},
		{"outcome trocado", []string{`UPDATE audit_events SET outcome = 'denied' WHERE seq = 5`}, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d := setup(t)
			record(t, s, 5)
			tamper(t, d, tt.stmts...)
			v := mustVerify(t, s)
			if v.OK || v.FirstBad != tt.firstBad {
				t.Fatalf("esperava falha em %d: %+v", tt.firstBad, v)
			}
		})
	}
}

// Um atacante sem a chave recalcula toda a cadeia com SHA-256 puro: não passa.
func TestRecomputedChainWithoutKeyFails(t *testing.T) {
	s, d := setup(t)
	record(t, s, 3)
	tamper(t, d)
	evs, _ := s.List(context.Background(), 0, 10)
	prev := GenesisHash()
	for _, ev := range evs {
		ev.Actor = "user:atacante"
		ev.PrevHash = prev
		c, _ := canonicalBytes(ev)
		h := sha256.Sum256(append(append([]byte{}, prev...), c...))
		if _, err := d.Write.ExecContext(context.Background(),
			`UPDATE audit_events SET actor = ?, prev_hash = ?, hash = ? WHERE seq = ?`, ev.Actor, prev, h[:], ev.Seq); err != nil {
			t.Fatal(err)
		}
		prev = h[:]
	}
	if v := mustVerify(t, s); v.OK || v.FirstBad != 1 {
		t.Fatalf("cadeia forjada sem a chave passou: %+v", v)
	}
}

func TestWrongKeyFails(t *testing.T) {
	s, d := setup(t)
	record(t, s, 2)
	other := NewService(NewSQLiteStore(d), bytes.Repeat([]byte{1}, 32), s.log)
	if v := mustVerify(t, other); v.OK {
		t.Fatal("verificação com outra chave deveria falhar")
	}
}

func TestSanitizeAndValidate(t *testing.T) {
	s, _ := setup(t)
	ctx := context.Background()
	long := strings.Repeat("é", 400) // 800 bytes, multibyte
	err := s.Record(ctx, auditlog.Entry{Actor: "user:1", Action: "vault.secret.read", Outcome: auditlog.Success,
		Details: map[string]string{"api_key": "sk-123", "github_token": "ghp", "nota": long}})
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := s.List(ctx, 0, 1)
	d := ev[0].Details
	if d["api_key"] != "[REDACTED]" || d["github_token"] != "[REDACTED]" {
		t.Fatalf("segredo não redigido: %v", d)
	}
	if len(d["nota"]) > maxValueLen+len("…") || !strings.HasSuffix(d["nota"], "…") || !json.Valid([]byte(`"`+d["nota"]+`"`)) {
		t.Fatalf("truncamento inválido: %d bytes", len(d["nota"]))
	}

	for _, bad := range []auditlog.Entry{
		{Action: "a.b", Outcome: auditlog.Success},
		{Actor: "x", Action: "Auth Login", Outcome: auditlog.Success},
		{Actor: "x", Action: "a.b", Outcome: "talvez"},
	} {
		if err := s.Record(ctx, bad); err == nil {
			t.Errorf("entrada inválida aceita: %+v", bad)
		}
	}
	if v := mustVerify(t, s); !v.OK || v.Checked != 1 {
		t.Fatalf("entradas inválidas não deveriam entrar na cadeia: %+v", v)
	}
}

func TestCanonicalIsStable(t *testing.T) {
	ev := Event{Seq: 1, Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Actor: "a", Action: "b", Outcome: auditlog.Success,
		Details: map[string]string{"z": "1", "a": "2"}, Version: 1}
	c1, _ := canonicalBytes(ev)
	ev.Details = map[string]string{"a": "2", "z": "1"}
	c2, _ := canonicalBytes(ev)
	want := `{"v":1,"seq":1,"ts":"2026-01-02T03:04:05.000000000Z","actor":"a","action":"b","target":"","outcome":"success","request_id":"","details":{"a":"2","z":"1"}}`
	if string(c1) != want || string(c2) != want {
		t.Fatalf("forma canônica mudou:\n%s\n%s", c1, c2)
	}
}

func TestHTTP(t *testing.T) {
	s, _ := setup(t)
	record(t, s, 5)
	mux := http.NewServeMux()
	guarded := false
	NewHandler(s, s.log).Register(mux, func(h http.Handler) http.Handler {
		guarded = true
		return h
	})
	if !guarded {
		t.Fatal("rotas registradas sem guard")
	}
	get := func(url string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, url, nil))
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return rec.Code, m
	}
	code, page := get("/api/audit?limit=2")
	if code != 200 || count(page) != 2 || page["next"] != float64(2) {
		t.Fatalf("página 1: %d %v", code, page)
	}
	_, page = get("/api/audit?after=4&limit=2")
	if count(page) != 1 || page["next"] != nil {
		t.Fatalf("última página: %v", page)
	}
	if code, _ := get("/api/audit?limit=abc"); code != 400 {
		t.Fatalf("limit inválido: %d", code)
	}
	if code, v := get("/api/audit/verify"); code != 200 || v["ok"] != true || v["checked"] != float64(5) {
		t.Fatalf("verify: %d %v", code, v)
	}
	if code, _ := get("/api/audit"); code != 200 {
		t.Fatal("listagem padrão")
	}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/audit", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE deveria ser 405: %d", rec.Code)
	}
}

func count(page map[string]any) int {
	evs, ok := page["events"].([]any)
	if !ok {
		return -1
	}
	return len(evs)
}

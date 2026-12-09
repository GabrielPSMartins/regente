package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/db"
	"github.com/GabrielPSMartins/regente/internal/platform/secret"
	"github.com/GabrielPSMartins/regente/migrations"
)

const plain = "ghp_valor-super-secreto-123456"

type recorder struct {
	mu      sync.Mutex
	entries []auditlog.Entry
}

func (r *recorder) Record(_ context.Context, e auditlog.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, e)
	return nil
}

func (r *recorder) last() auditlog.Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[len(r.entries)-1]
}

func setup(t *testing.T) (*Service, *db.DB, *recorder) {
	t.Helper()
	d, err := db.Open(context.Background(), db.Options{Path: filepath.Join(t.TempDir(), "r.db"), Migrations: migrations.FS})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	sealer, err := NewSealer(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	return NewService(NewSQLiteRepository(d), sealer, rec), d, rec
}

func TestCreateRevealRoundTrip(t *testing.T) {
	s, d, rec := setup(t)
	ctx := context.Background()
	m, err := s.Create(ctx, "u1", "GITHUB_TOKEN", secret.New(plain))
	if err != nil {
		t.Fatal(err)
	}
	if m.Hint != "…3456" || m.Version != 1 {
		t.Fatalf("meta: %+v", m)
	}
	v, err := s.Reveal(ctx, "u1", m.ID, "teste")
	if err != nil || v.Reveal() != plain {
		t.Fatalf("Reveal: %v", err)
	}
	if e := rec.last(); e.Action != "vault.secret.read" || e.Outcome != auditlog.Success || e.Details["purpose"] != "teste" {
		t.Fatalf("leitura não auditada: %+v", e)
	}

	// O valor não está em claro no banco.
	var ct []byte
	if err := d.Read.QueryRowContext(ctx, `SELECT ciphertext FROM secrets WHERE id = ?`, m.ID).Scan(&ct); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, []byte(plain)) || bytes.Contains(ct, []byte("secreto")) {
		t.Fatal("valor em claro no banco")
	}
}

func TestTamperingIsDetected(t *testing.T) {
	s, d, _ := setup(t)
	ctx := context.Background()
	a, _ := s.Create(ctx, "u1", "A", secret.New("valor-a"))
	b, _ := s.Create(ctx, "u1", "B", secret.New("valor-b"))

	// Troca o ciphertext (e o nonce) de B pelo de A: o AAD impede.
	if _, err := d.Write.ExecContext(ctx, `UPDATE secrets SET nonce = (SELECT nonce FROM secrets WHERE id = ?),
		ciphertext = (SELECT ciphertext FROM secrets WHERE id = ?) WHERE id = ?`, a.ID, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reveal(ctx, "u1", b.ID, "x"); err == nil {
		t.Fatal("ciphertext trocado entre segredos foi aceito")
	}

	// Altera um byte do ciphertext de A.
	if _, err := d.Write.ExecContext(ctx, `UPDATE secrets SET ciphertext = CAST(zeroblob(length(ciphertext)) AS BLOB) WHERE id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reveal(ctx, "u1", a.ID, "x"); err == nil {
		t.Fatal("ciphertext adulterado foi aceito")
	}

	// Muda o dono direto no banco: o AAD inclui o dono, então não decifra.
	c, _ := s.Create(ctx, "u1", "C", secret.New("valor-c"))
	if _, err := d.Write.ExecContext(ctx, `UPDATE secrets SET owner = 'u2' WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reveal(ctx, "u2", c.ID, "x"); err == nil {
		t.Fatal("segredo com dono alterado no banco foi decifrado")
	}
}

func TestOwnership(t *testing.T) {
	s, _, rec := setup(t)
	ctx := context.Background()
	m, _ := s.Create(ctx, "u1", "TOKEN", secret.New("x"))
	for name, op := range map[string]func() error{
		"reveal": func() error { _, err := s.Reveal(ctx, "u2", m.ID, "x"); return err },
		"rotate": func() error { _, err := s.Rotate(ctx, "u2", m.ID, secret.New("y")); return err },
		"delete": func() error { return s.Delete(ctx, "u2", m.ID) },
	} {
		if err := op(); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s por outro usuário: %v", name, err)
		}
		if e := rec.last(); e.Outcome != auditlog.Denied || e.Actor != "user:u2" {
			t.Errorf("%s negado não auditado como denied: %+v", name, e)
		}
	}
	if ms, _ := s.List(ctx, "u2"); len(ms) != 0 {
		t.Fatal("u2 vê segredos de u1")
	}
}

func TestRotateAndDelete(t *testing.T) {
	s, _, _ := setup(t)
	ctx := context.Background()
	m, _ := s.Create(ctx, "u1", "TOKEN", secret.New("antigo-antigo-1"))
	m2, err := s.Rotate(ctx, "u1", m.ID, secret.New("novo-novo-novo-2"))
	if err != nil || m2.Version != 2 || m2.Hint != "…vo-2" {
		t.Fatalf("rotate: %+v %v", m2, err)
	}
	if v, _ := s.Reveal(ctx, "u1", m.ID, "x"); v.Reveal() != "novo-novo-novo-2" {
		t.Fatal("valor não rotacionado")
	}
	if err := s.Delete(ctx, "u1", m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reveal(ctx, "u1", m.ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("após delete: %v", err)
	}
}

func TestValidation(t *testing.T) {
	s, _, rec := setup(t)
	ctx := context.Background()
	for _, tt := range []struct {
		name  string
		value string
		want  error
	}{
		{"github_token", "x", ErrInvalidName},
		{"1TOKEN", "x", ErrInvalidName},
		{"TOKEN", "", ErrEmptyValue},
		{"TOKEN", strings.Repeat("x", MaxValueSize+1), ErrTooLarge},
	} {
		if _, err := s.Create(ctx, "u1", tt.name, secret.New(tt.value)); !errors.Is(err, tt.want) {
			t.Errorf("Create(%q): %v, queria %v", tt.name, err, tt.want)
		}
	}
	if _, err := s.Create(ctx, "u1", "DUP", secret.New("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, "u1", "DUP", secret.New("b")); !errors.Is(err, ErrNameConflict) {
		t.Fatalf("duplicado: %v", err)
	}
	if _, err := s.Create(ctx, "u2", "DUP", secret.New("c")); err != nil {
		t.Fatalf("mesmo nome para outro dono deveria ser permitido: %v", err)
	}
	for _, e := range rec.entries {
		for _, v := range e.Details {
			if strings.Contains(v, "xxxx") {
				t.Fatal("valor apareceu na auditoria")
			}
		}
	}
}

func TestSealerRejectsWrongKey(t *testing.T) {
	a, _ := NewSealer(bytes.Repeat([]byte{1}, 32))
	b, _ := NewSealer(bytes.Repeat([]byte{2}, 32))
	n, ct := a.Seal([]byte("oi"), []byte("aad"))
	if _, err := b.Open(n, ct, []byte("aad")); err == nil {
		t.Fatal("chave errada decifrou")
	}
	if _, err := a.Open(n, ct, []byte("outro")); err == nil {
		t.Fatal("AAD errado decifrou")
	}
	if _, err := NewSealer([]byte("curta")); err == nil {
		t.Fatal("chave curta aceita")
	}
}

func TestHTTPNeverReturnsValue(t *testing.T) {
	s, _, _ := setup(t)
	mux := http.NewServeMux()
	who := func(ctx context.Context) (string, bool) {
		u, ok := ctx.Value(userKey{}).(string)
		return u, ok
	}
	NewHandler(s, who, slog.New(slog.DiscardHandler)).Register(mux, func(h http.Handler) http.Handler { return h })

	do := func(user, method, url, body string) *httptest.ResponseRecorder {
		ctx := context.Background()
		if user != "" {
			ctx = context.WithValue(ctx, userKey{}, user)
		}
		req := httptest.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), plain) || strings.Contains(rec.Body.String(), "ciphertext") {
			t.Fatalf("%s %s vazou o valor: %s", method, url, rec.Body)
		}
		return rec
	}

	rec := do("u1", http.MethodPost, "/api/secrets", fmt.Sprintf(`{"name":"GITHUB_TOKEN","value":%q}`, plain))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var m Meta
	_ = json.Unmarshal(rec.Body.Bytes(), &m)

	if rec := do("u1", http.MethodGet, "/api/secrets", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "GITHUB_TOKEN") {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := do("u1", http.MethodGet, "/api/secrets/"+m.ID, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("não deveria existir GET de um segredo: %d", rec.Code)
	}
	if rec := do("u2", http.MethodDelete, "/api/secrets/"+m.ID, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("segredo alheio deveria responder 404: %d", rec.Code)
	}
	if rec := do("u1", http.MethodPut, "/api/secrets/"+m.ID, `{"value":"novo-valor-123456"}`); rec.Code != 200 {
		t.Fatalf("rotate: %d %s", rec.Code, rec.Body)
	}
	if rec := do("u1", http.MethodPost, "/api/secrets", `{"name":"X","value":"v","extra":1}`); rec.Code != 400 {
		t.Fatalf("campo desconhecido: %d", rec.Code)
	}
	if rec := do("", http.MethodGet, "/api/secrets", ""); rec.Code != 401 {
		t.Fatalf("sem usuário: %d", rec.Code)
	}
	if rec := do("u1", http.MethodDelete, "/api/secrets/"+m.ID, ""); rec.Code != 204 {
		t.Fatalf("delete: %d", rec.Code)
	}
}

type userKey struct{}

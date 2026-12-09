package db

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/GabrielPSMartins/regente/migrations"
)

// tempPath usa espaço e acento no caminho, como em "Área de Trabalho".
func tempPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "Área de dados", "regente.db")
}

func open(t *testing.T, path string) *DB {
	t.Helper()
	d, err := Open(context.Background(), Options{Path: path, Migrations: migrations.FS})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestOpenAppliesMigrationsAndPragmas(t *testing.T) {
	ctx := context.Background()
	d := open(t, tempPath(t))

	if err := d.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Write.ExecContext(ctx, `INSERT INTO app_meta(key, value) VALUES ('install_id', 'abc')`); err != nil {
		t.Fatalf("tabela da migração ausente: %v", err)
	}
	var v string
	if err := d.Read.QueryRowContext(ctx, `SELECT value FROM app_meta WHERE key = 'install_id'`).Scan(&v); err != nil || v != "abc" {
		t.Fatalf("leitura pelo pool de leitura: %q, %v", v, err)
	}
}

func TestReadPoolCannotWrite(t *testing.T) {
	d := open(t, tempPath(t))
	_, err := d.Read.ExecContext(context.Background(), `INSERT INTO app_meta(key, value) VALUES ('x', 'y')`)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "readonly") {
		t.Fatalf("pool de leitura escreveu ou erro inesperado: %v", err)
	}
}

func TestFilePermissions(t *testing.T) {
	path := tempPath(t)
	// Diretório pré-existente com permissões abertas deve ser fechado.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // G301: testa justamente o ajuste para 0700
		t.Fatal(err)
	}
	open(t, path)
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Mode().Perm(); got != want {
			t.Errorf("%s: permissões %o, queria %o", filepath.Base(p), got, want)
		}
	}
}

func TestReopenIsIdempotent(t *testing.T) {
	path := tempPath(t)
	d := open(t, path)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	open(t, path) // migrações já aplicadas: não deve falhar
}

func TestConcurrentWritesSerialize(t *testing.T) {
	ctx := context.Background()
	d := open(t, tempPath(t))
	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := d.Write.ExecContext(ctx, `INSERT INTO app_meta(key, value) VALUES (?, 'v')`, fmt.Sprintf("k%d", i))
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("escrita concorrente falhou: %v", err)
		}
	}
}

func TestRejectsBadPaths(t *testing.T) {
	for _, p := range []string{"relativo.db", "/tmp/a?b.db", "/tmp/a#b.db"} {
		if _, err := Open(context.Background(), Options{Path: p}); err == nil {
			t.Errorf("Open(%q) deveria falhar", p)
		}
	}
}

func TestBrokenMigrationFails(t *testing.T) {
	bad := fstest.MapFS{"00001_bad.sql": {Data: []byte("-- +goose Up\nCREATE TABLE (;\n")}}
	_, err := Open(context.Background(), Options{Path: tempPath(t), Migrations: bad})
	if err == nil {
		t.Fatal("migração inválida deveria falhar o Open")
	}
}

func TestMeta(t *testing.T) {
	ctx := context.Background()
	d := open(t, tempPath(t))
	if _, ok, err := d.Meta(ctx, "x"); ok || err != nil {
		t.Fatalf("chave inexistente: ok=%v err=%v", ok, err)
	}
	for _, v := range []string{"1", "2"} {
		if err := d.SetMeta(ctx, "x", v); err != nil {
			t.Fatal(err)
		}
		if got, ok, err := d.Meta(ctx, "x"); !ok || err != nil || got != v {
			t.Fatalf("Meta = %q %v %v, queria %q", got, ok, err, v)
		}
	}
}

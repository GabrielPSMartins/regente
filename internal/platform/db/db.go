// Package db abre o SQLite do Regente (ADR-004): modo WAL, um pool de
// escrita com uma única conexão e um pool de leitura somente-leitura
// (query_only), com migrações goose aplicadas na abertura.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // registra o driver "sqlite"
)

// DefaultReadConns é o tamanho padrão do pool de leitura.
const DefaultReadConns = 4

// Options configura Open.
type Options struct {
	Path       string // caminho absoluto do arquivo .db
	ReadConns  int    // conexões de leitura; <= 0 usa DefaultReadConns
	Migrations fs.FS  // arquivos .sql do goose na raiz; nil = não migra
}

// DB agrupa os dois pools. Write serializa escritas (SQLite tem um escritor
// por vez); Read nunca escreve (PRAGMA query_only).
type DB struct {
	Write *sql.DB
	Read  *sql.DB
}

// Open cria o diretório (0700) e o arquivo (0600) se necessário, abre os
// pools, confere os PRAGMAs e aplica as migrações pendentes.
func Open(ctx context.Context, opts Options) (*DB, error) {
	if err := prepareFile(opts.Path); err != nil {
		return nil, err
	}
	readConns := opts.ReadConns
	if readConns <= 0 {
		readConns = DefaultReadConns
	}

	write, err := openPool(opts.Path, 1, false)
	if err != nil {
		return nil, err
	}
	read, err := openPool(opts.Path, readConns, true)
	if err != nil {
		return nil, errors.Join(err, write.Close())
	}
	d := &DB{Write: write, Read: read}

	if err := d.verifyPragmas(ctx); err != nil {
		return nil, errors.Join(err, d.Close())
	}
	if opts.Migrations != nil {
		if err := migrate(ctx, write, opts.Migrations); err != nil {
			return nil, errors.Join(err, d.Close())
		}
	}
	return d, nil
}

// Ping verifica os dois pools (usado pelo /readyz).
func (d *DB) Ping(ctx context.Context) error {
	if err := d.Write.PingContext(ctx); err != nil {
		return fmt.Errorf("db escrita: %w", err)
	}
	if err := d.Read.PingContext(ctx); err != nil {
		return fmt.Errorf("db leitura: %w", err)
	}
	return nil
}

// Meta lê um valor de app_meta. ok=false se a chave não existe.
func (d *DB) Meta(ctx context.Context, key string) (value string, ok bool, err error) {
	err = d.Read.QueryRowContext(ctx, `SELECT value FROM app_meta WHERE key = ?`, key).Scan(&value)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", false, nil
	case err != nil:
		return "", false, fmt.Errorf("db: ler app_meta: %w", err)
	}
	return value, true, nil
}

// SetMeta grava (ou atualiza) um valor em app_meta.
func (d *DB) SetMeta(ctx context.Context, key, value string) error {
	_, err := d.Write.ExecContext(ctx, `INSERT INTO app_meta(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`, key, value)
	if err != nil {
		return fmt.Errorf("db: gravar app_meta: %w", err)
	}
	return nil
}

// Close fecha os dois pools.
func (d *DB) Close() error {
	return errors.Join(d.Read.Close(), d.Write.Close())
}

// prepareFile garante diretório 0700 e arquivo 0600 antes que o SQLite crie
// o arquivo com a umask do processo.
func prepareFile(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("db: o caminho precisa ser absoluto")
	}
	if strings.ContainsAny(path, "?#") {
		return errors.New("db: o caminho não pode conter '?' nem '#'")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("db: criar diretório: %w", err)
	}
	if err := tightenPerm(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // G304: caminho vem da configuração validada
	if err != nil {
		return fmt.Errorf("db: criar arquivo: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("db: fechar arquivo: %w", err)
	}
	return tightenPerm(path, 0o600)
}

// tightenPerm remove permissões de grupo e outros, se houver.
func tightenPerm(path string, want os.FileMode) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("db: stat: %w", err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, want); err != nil {
			return fmt.Errorf("db: ajustar permissões: %w", err)
		}
	}
	return nil
}

// dsn monta o nome para o driver modernc: nome de arquivo simples (não URI),
// cuja query é consumida pelo driver. Os PRAGMAs valem para cada conexão nova.
func dsn(path string, readOnly bool) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	if readOnly {
		q.Add("_pragma", "query_only(1)")
	} else {
		q.Set("_txlock", "immediate") // evita SQLITE_BUSY ao promover leitura para escrita
	}
	return path + "?" + q.Encode()
}

func openPool(path string, conns int, readOnly bool) (*sql.DB, error) {
	pool, err := sql.Open("sqlite", dsn(path, readOnly))
	if err != nil {
		return nil, fmt.Errorf("db: abrir: %w", err)
	}
	pool.SetMaxOpenConns(conns)
	pool.SetMaxIdleConns(conns)
	pool.SetConnMaxIdleTime(5 * time.Minute)
	return pool, nil
}

// verifyPragmas falha cedo se a configuração esperada não estiver ativa.
func (d *DB) verifyPragmas(ctx context.Context) error {
	checks := []struct {
		pool   *sql.DB
		pragma string
		want   string
	}{
		{d.Write, "journal_mode", "wal"},
		{d.Write, "foreign_keys", "1"},
		{d.Read, "foreign_keys", "1"},
		{d.Read, "query_only", "1"},
		{d.Write, "query_only", "0"},
	}
	for _, c := range checks {
		var got string
		if err := c.pool.QueryRowContext(ctx, "PRAGMA "+c.pragma).Scan(&got); err != nil {
			return fmt.Errorf("db: ler PRAGMA %s: %w", c.pragma, err)
		}
		if !strings.EqualFold(got, c.want) {
			return fmt.Errorf("db: PRAGMA %s = %q, esperado %q", c.pragma, got, c.want)
		}
	}
	return nil
}

func migrate(ctx context.Context, write *sql.DB, fsys fs.FS) error {
	p, err := goose.NewProvider(goose.DialectSQLite3, write, fsys, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return fmt.Errorf("db: preparar migrações: %w", err)
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("db: aplicar migrações: %w", err)
	}
	return nil
}

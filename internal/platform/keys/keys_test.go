package keys

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

type memMeta map[string]string

func (m memMeta) Meta(_ context.Context, k string) (string, bool, error) {
	v, ok := m[k]
	return v, ok, nil
}

func (m memMeta) SetMeta(_ context.Context, k, v string) error {
	m[k] = v
	return nil
}

func TestBootstrapFileLifecycle(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cfg", "master.key")
	p := FileProvider{Path: path}
	meta := memMeta{}

	k1, err := Bootstrap(ctx, p, meta) // banco novo: cria chave
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	dst, _ := os.Stat(filepath.Dir(path))
	if st.Mode().Perm() != 0o600 || dst.Mode().Perm() != 0o700 {
		t.Fatalf("permissões: arquivo %o, dir %o", st.Mode().Perm(), dst.Mode().Perm())
	}
	if meta[metaKeyID] == "" {
		t.Fatal("impressão digital não gravada")
	}

	k2, err := Bootstrap(ctx, p, meta) // reinício: mesma chave
	if err != nil || !bytes.Equal(k1, k2) {
		t.Fatalf("reinício: %v", err)
	}

	if err := os.Remove(path); err != nil { // chave sumiu
		t.Fatal(err)
	}
	if _, err := Bootstrap(ctx, p, meta); !errors.Is(err, ErrNotFound) {
		t.Fatalf("chave ausente com banco existente deveria falhar com ErrNotFound: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("não deveria ter criado chave nova para banco existente")
	}
}

func TestBootstrapRejectsDifferentKey(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	meta := memMeta{}
	if _, err := Bootstrap(ctx, FileProvider{Path: filepath.Join(dir, "a.key")}, meta); err != nil {
		t.Fatal(err)
	}
	other := FileProvider{Path: filepath.Join(dir, "b.key")}
	if _, err := other.MasterKey(ctx, true); err != nil {
		t.Fatal(err)
	}
	_, err := Bootstrap(ctx, other, meta)
	if err == nil || !strings.Contains(err.Error(), "não é a usada por este banco") {
		t.Fatalf("chave diferente deveria ser recusada: %v", err)
	}
}

func TestFileProviderRejectsOpenPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "master.key")
	p := FileProvider{Path: path}
	if _, err := p.MasterKey(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // G302: testa justamente a recusa de permissão aberta
		t.Fatal(err)
	}
	if _, err := p.MasterKey(context.Background(), false); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("permissão aberta deveria ser recusada: %v", err)
	}
}

func TestFileProviderRejectsGarbage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(path, []byte("curta"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (FileProvider{Path: path}).MasterKey(context.Background(), false); err == nil {
		t.Fatal("conteúdo inválido deveria falhar")
	}
}

// Usa o mock da própria biblioteca: o keyring real da máquina não é tocado.
func TestKeyringProviderWithMock(t *testing.T) {
	keyring.MockInit()
	ctx := context.Background()
	p := KeyringProvider{Service: "regente-teste", User: "k"}
	if _, err := p.MasterKey(ctx, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sem chave e sem permissão de criar: %v", err)
	}
	k1, err := p.MasterKey(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := p.MasterKey(ctx, false)
	if err != nil || !bytes.Equal(k1, k2) {
		t.Fatalf("releitura: %v", err)
	}
}

func TestDeriveSeparatesPurposes(t *testing.T) {
	master := bytes.Repeat([]byte{7}, Size)
	a, _ := Derive(master, PurposeAuditHMAC)
	v, _ := Derive(master, PurposeVaultAES)
	if bytes.Equal(a, v) || bytes.Equal(a, master) || len(a) != Size {
		t.Fatal("subchaves precisam ser distintas entre si e da mestra")
	}
	a2, _ := Derive(master, PurposeAuditHMAC)
	if !bytes.Equal(a, a2) {
		t.Fatal("derivação precisa ser determinística")
	}
	if _, err := Derive([]byte("curta"), PurposeAuditHMAC); err == nil {
		t.Fatal("chave mestra curta deveria falhar")
	}
}

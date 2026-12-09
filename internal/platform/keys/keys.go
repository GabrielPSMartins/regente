// Package keys fornece a chave mestra do Regente (ADR-013) e deriva dela
// subchaves por propósito (HKDF-SHA256). A chave mestra nunca fica no banco e
// nunca é usada diretamente para cifrar ou autenticar.
package keys

import (
	"context"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zalando/go-keyring"
)

// Size é o tamanho da chave mestra e das subchaves, em bytes.
const Size = 32

// Propósitos das subchaves. Mudar um propósito invalida o que foi feito com ele.
const (
	PurposeAuditHMAC = "regente audit hmac v1"
	PurposeVaultAES  = "regente vault aes v1"
	PurposeTOTPAES   = "regente auth totp aes v1"
	purposeKeyID     = "regente key-id v1"
)

// metaKeyID é a chave, em app_meta, da impressão digital da chave mestra.
const metaKeyID = "master_key_id"

// ErrNotFound indica que a chave mestra não existe na origem e criar não foi permitido.
var ErrNotFound = errors.New("chave mestra não encontrada")

// Provider entrega a chave mestra. Com allowCreate, gera e persiste uma nova
// se ainda não existir.
type Provider interface {
	MasterKey(ctx context.Context, allowCreate bool) ([]byte, error)
	Name() string
}

// MetaStore é o pedaço do banco usado para guardar a impressão digital.
type MetaStore interface {
	Meta(ctx context.Context, key string) (string, bool, error)
	SetMeta(ctx context.Context, key, value string) error
}

// Bootstrap obtém a chave mestra e confere a impressão digital gravada no
// banco. Num banco novo, permite criar a chave e grava a impressão digital.
// Num banco existente, exige a mesma chave: se ela sumiu ou mudou, falha em
// vez de seguir e corromper cofre e auditoria.
func Bootstrap(ctx context.Context, p Provider, meta MetaStore) ([]byte, error) {
	stored, has, err := meta.Meta(ctx, metaKeyID)
	if err != nil {
		return nil, fmt.Errorf("ler impressão digital da chave: %w", err)
	}
	key, err := p.MasterKey(ctx, !has)
	if errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("este banco foi criado com uma chave mestra (%s) que não está disponível em %s; restaure o backup da chave: %w",
			stored, p.Name(), err)
	}
	if err != nil {
		return nil, err
	}
	fp, err := Fingerprint(key)
	if err != nil {
		return nil, err
	}
	if !has {
		if err := meta.SetMeta(ctx, metaKeyID, fp); err != nil {
			return nil, fmt.Errorf("gravar impressão digital da chave: %w", err)
		}
		return key, nil
	}
	if fp != stored {
		return nil, fmt.Errorf("a chave mestra em %s (%s) não é a usada por este banco (%s); o Regente não vai subir para não corromper cofre e auditoria",
			p.Name(), fp, stored)
	}
	return key, nil
}

// Derive devolve a subchave de um propósito.
func Derive(master []byte, purpose string) ([]byte, error) {
	if len(master) != Size {
		return nil, fmt.Errorf("chave mestra com %d bytes, esperado %d", len(master), Size)
	}
	return hkdf.Key(sha256.New, master, nil, purpose, Size)
}

// Fingerprint identifica a chave sem revelá-la (16 hex de uma derivação).
func Fingerprint(master []byte) (string, error) {
	k, err := Derive(master, purposeKeyID)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(k[:8]), nil
}

func newKey() []byte {
	k := make([]byte, Size)
	_, _ = rand.Read(k) // crypto/rand.Read nunca falha (Go 1.24+)
	return k
}

func decode(s string) ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(k) != Size {
		return nil, errors.New("chave mestra em formato inválido (esperado base64 de 32 bytes)")
	}
	return k, nil
}

// FileProvider guarda a chave em base64 num arquivo 0600, em diretório 0700.
type FileProvider struct{ Path string }

// Name identifica a origem nas mensagens.
func (p FileProvider) Name() string { return "arquivo " + p.Path }

// MasterKey lê a chave do arquivo, ou a cria se permitido.
func (p FileProvider) MasterKey(_ context.Context, allowCreate bool) ([]byte, error) {
	st, err := os.Stat(p.Path)
	switch {
	case err == nil:
		if st.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("%s: permissões %o abertas demais; use chmod 600", p.Path, st.Mode().Perm())
		}
		b, err := os.ReadFile(p.Path)
		if err != nil {
			return nil, fmt.Errorf("ler chave mestra: %w", err)
		}
		return decode(string(b))
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("verificar chave mestra: %w", err)
	case !allowCreate:
		return nil, ErrNotFound
	}

	if err := os.MkdirAll(filepath.Dir(p.Path), 0o700); err != nil {
		return nil, fmt.Errorf("criar diretório da chave: %w", err)
	}
	key := newKey()
	// O_EXCL: nunca sobrescreve uma chave que apareceu entre o Stat e aqui.
	f, err := os.OpenFile(p.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("criar chave mestra: %w", err)
	}
	_, werr := f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n")
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		return nil, fmt.Errorf("gravar chave mestra: %w", err)
	}
	return key, nil
}

// KeyringProvider guarda a chave no keyring do SO (Secret Service no Linux).
type KeyringProvider struct{ Service, User string }

// DefaultKeyring é o item usado pelo Regente no keyring.
func DefaultKeyring() KeyringProvider {
	return KeyringProvider{Service: "regente", User: "master-key"}
}

// Name identifica a origem nas mensagens.
func (p KeyringProvider) Name() string {
	return "keyring do sistema (" + p.Service + "/" + p.User + ")"
}

// MasterKey lê a chave do keyring, ou a cria se permitido.
func (p KeyringProvider) MasterKey(_ context.Context, allowCreate bool) ([]byte, error) {
	v, err := keyring.Get(p.Service, p.User)
	switch {
	case err == nil:
		return decode(v)
	case !errors.Is(err, keyring.ErrNotFound):
		return nil, fmt.Errorf("keyring indisponível (%w); em máquina sem keyring use REGENTE_KEY_SOURCE=file", err)
	case !allowCreate:
		return nil, ErrNotFound
	}
	key := newKey()
	if err := keyring.Set(p.Service, p.User, base64.StdEncoding.EncodeToString(key)); err != nil {
		return nil, fmt.Errorf("gravar chave no keyring: %w", err)
	}
	return key, nil
}

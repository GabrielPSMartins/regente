package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// Erros de domínio.
var (
	ErrNotFound     = errors.New("segredo não encontrado")
	ErrInvalidName  = errors.New("nome inválido: use MAIÚSCULAS, dígitos e _ (ex.: GITHUB_TOKEN), até 64 caracteres")
	ErrEmptyValue   = errors.New("valor vazio")
	ErrTooLarge     = errors.New("valor maior que 16 KiB")
	ErrNameConflict = errors.New("já existe um segredo com esse nome")
	ErrForbidden    = errors.New("segredo pertence a outra pessoa")
)

// MaxValueSize limita o tamanho de um segredo.
const MaxValueSize = 16 << 10

var namePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

// Meta são os metadados de um segredo: tudo que pode sair pela API.
type Meta struct {
	ID        string    `json:"id"`
	Owner     string    `json:"owner"`
	Name      string    `json:"name"`
	Version   int       `json:"version"`
	Hint      string    `json:"hint,omitempty"` // "…abcd" ou vazio
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Record é o que fica no banco: metadados e ciphertext.
type Record struct {
	Meta
	Nonce      []byte
	Ciphertext []byte
}

func validateName(name string) error {
	if !namePattern.MatchString(name) {
		return ErrInvalidName
	}
	return nil
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read nunca falha (Go 1.24+)
	return hex.EncodeToString(b[:])
}

// Sealer cifra e decifra com AES-256-GCM. O AAD amarra o ciphertext ao seu
// contexto (ex.: id e versão do segredo, id do usuário): um ciphertext
// copiado para outro lugar no banco não decifra.
type Sealer struct{ aead cipher.AEAD }

// NewSealer cria o Sealer com a subchave do cofre (keys.PurposeVaultAES).
func NewSealer(key []byte) (*Sealer, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("chave do cofre com %d bytes, esperado 32", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

// Seal cifra plaintext com um nonce aleatório novo.
func (s *Sealer) Seal(plaintext, aad []byte) (nonce, ciphertext []byte) {
	nonce = make([]byte, s.aead.NonceSize())
	_, _ = rand.Read(nonce) // crypto/rand.Read nunca falha (Go 1.24+)
	return nonce, s.aead.Seal(nil, nonce, plaintext, aad)
}

// Open decifra e autentica. Falha se o ciphertext, o nonce ou o AAD mudaram.
func (s *Sealer) Open(nonce, ciphertext, aad []byte) ([]byte, error) {
	if len(nonce) != s.aead.NonceSize() {
		return nil, errors.New("nonce com tamanho inválido")
	}
	pt, err := s.aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, errors.New("falha de autenticação ao decifrar (dado adulterado ou chave errada)")
	}
	return pt, nil
}

// secretAAD amarra o ciphertext ao id, ao dono, ao nome e à versão do segredo.
func secretAAD(m Meta) []byte {
	return []byte("regente-vault|v1|" + m.ID + "|" + m.Owner + "|" + m.Name + "|" + strconv.Itoa(m.Version))
}

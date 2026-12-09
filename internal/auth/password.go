package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Parâmetros do argon2id (ADR-011, perfil da RFC 9106 com memória reduzida).
type argonParams struct {
	Memory  uint32 // KiB
	Time    uint32
	Threads uint8
	SaltLen uint32
	KeyLen  uint32
}

// defaultArgon é o perfil usado em hashes novos. É função, e não var de
// pacote, para não haver estado global mutável (regra 3).
func defaultArgon() argonParams {
	return argonParams{Memory: 64 * 1024, Time: 3, Threads: 2, SaltLen: 16, KeyLen: 32}
}

// Limites de senha.
const (
	MinPasswordLen = 12
	MaxPasswordLen = 256
)

// ErrWeakPassword indica senha fora dos limites de tamanho.
var ErrWeakPassword = fmt.Errorf("a senha precisa ter entre %d e %d caracteres", MinPasswordLen, MaxPasswordLen)

func checkPasswordPolicy(pw string) error {
	if n := len([]rune(pw)); n < MinPasswordLen || len(pw) > MaxPasswordLen {
		return ErrWeakPassword
	}
	return nil
}

// hashPassword devolve o hash em formato PHC:
// $argon2id$v=19$m=65536,t=3,p=2$<salt b64>$<hash b64>
func hashPassword(pw string, p argonParams) string {
	salt := make([]byte, p.SaltLen)
	_, _ = rand.Read(salt) // crypto/rand.Read nunca falha (Go 1.24+)
	key := argon2.IDKey([]byte(pw), salt, p.Time, p.Memory, p.Threads, p.KeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.Memory, p.Time, p.Threads, b64.EncodeToString(salt), b64.EncodeToString(key))
}

// verifyPassword compara em tempo constante. needsRehash indica que o hash
// usa parâmetros mais fracos que target (o perfil atual).
func verifyPassword(pw, encoded string, target argonParams) (ok, needsRehash bool, err error) {
	p, salt, key, err := parsePHC(encoded)
	if err != nil {
		return false, false, err
	}
	got := argon2.IDKey([]byte(pw), salt, p.Time, p.Memory, p.Threads, uint32(len(key))) //nolint:gosec // G115: len(key) é pequeno, validado no parse
	ok = subtle.ConstantTimeCompare(got, key) == 1
	needsRehash = p.Memory < target.Memory || p.Time < target.Time || p.Threads < target.Threads
	return ok, needsRehash, nil
}

var errBadHash = errors.New("hash de senha em formato inválido")

func parsePHC(s string) (argonParams, []byte, []byte, error) {
	parts := strings.Split(s, "$")
	// ["", "argon2id", "v=19", "m=..,t=..,p=..", salt, hash]
	if len(parts) != 6 || parts[1] != "argon2id" {
		return argonParams{}, nil, nil, errBadHash
	}
	var v int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &v); err != nil || v != argon2.Version {
		return argonParams{}, nil, nil, errBadHash
	}
	var p argonParams
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.Memory, &p.Time, &p.Threads); err != nil {
		return argonParams{}, nil, nil, errBadHash
	}
	if p.Memory < 8*1024 || p.Memory > 1024*1024 || p.Time < 1 || p.Time > 10 || p.Threads < 1 {
		return argonParams{}, nil, nil, errBadHash // limita custo vindo do banco (evita DoS por hash adulterado)
	}
	b64 := base64.RawStdEncoding
	salt, err1 := b64.DecodeString(parts[4])
	key, err2 := b64.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(salt) < 8 || len(key) < 16 || len(key) > 64 {
		return argonParams{}, nil, nil, errBadHash
	}
	return p, salt, key, nil
}

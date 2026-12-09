// Package secret define Secret, um valor sensível que nunca aparece em log,
// erro, JSON ou fmt. O valor só sai por Reveal(), que deve ser chamado apenas
// no ponto exato de uso (por exemplo, ao montar o ambiente de um processo).
package secret

import (
	"fmt"
	"io"
	"log/slog"
	"regexp"
)

// Redacted é o texto exibido no lugar de qualquer segredo.
const Redacted = "[REDACTED]"

// Secret guarda um valor sensível. É uma struct com campo não exportado, e não
// um string, para impedir conversões acidentais. O valor zero é um segredo vazio.
type Secret struct {
	v string
}

// New cria um Secret.
func New(v string) Secret { return Secret{v: v} }

// Reveal devolve o valor real. Use só no ponto de uso, nunca para log ou resposta.
func (s Secret) Reveal() string { return s.v }

// IsZero informa se o segredo está vazio.
func (s Secret) IsZero() bool { return s.v == "" }

// Hint devolve os 4 últimos caracteres ("…abcd") para identificação na UI,
// ou vazio se o segredo for curto demais para isso ser seguro (< 12 caracteres).
func (s Secret) Hint() string {
	r := []rune(s.v)
	if len(r) < 12 {
		return ""
	}
	return "…" + string(r[len(r)-4:])
}

// String implementa fmt.Stringer.
func (s Secret) String() string { return Redacted }

// GoString implementa fmt.GoStringer (%#v).
func (s Secret) GoString() string { return "secret.Secret{" + Redacted + "}" }

// Format implementa fmt.Formatter: todos os verbos (%s, %v, %+v, %q, %x...) são redigidos.
func (s Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, Redacted) }

// LogValue implementa slog.LogValuer.
func (s Secret) LogValue() slog.Value { return slog.StringValue(Redacted) }

// MarshalJSON implementa json.Marshaler.
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + Redacted + `"`), nil }

// MarshalText implementa encoding.TextMarshaler.
func (s Secret) MarshalText() ([]byte, error) { return []byte(Redacted), nil }

// sensitiveKey casa nomes de campo que provavelmente carregam segredo.
var sensitiveKey = regexp.MustCompile(`(?i)(pass(word|wd)?|secret|token|api[_-]?key|authorization|cookie|credential|session[_-]?id|totp|otp|private[_-]?key)`)

// LooksSensitive informa se um nome de campo (chave de log, de auditoria,
// de JSON) sugere conteúdo sensível. É defesa em profundidade: o mecanismo
// principal é o tipo Secret.
func LooksSensitive(key string) bool { return sensitiveKey.MatchString(key) }

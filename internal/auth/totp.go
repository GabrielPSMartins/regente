package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // G505: a RFC 6238 e os apps autenticadores usam HMAC-SHA1; HMAC-SHA1 segue seguro como MAC
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"time"
)

// Parâmetros do TOTP (RFC 6238), compatíveis com qualquer app autenticador.
const (
	totpPeriod    = 30 * time.Second
	totpDigits    = 6
	totpSecretLen = 20 // 160 bits, como recomendado pela RFC 4226
	totpSkew      = 1  // aceita o passo anterior e o seguinte (relógio dessincronizado)
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func newTOTPSecret() []byte {
	s := make([]byte, totpSecretLen)
	_, _ = rand.Read(s) // crypto/rand.Read nunca falha (Go 1.24+)
	return s
}

// totpStep é o contador de tempo T da RFC 6238.
func totpStep(t time.Time) int64 { return t.Unix() / int64(totpPeriod/time.Second) }

// hotp implementa a RFC 4226 (truncamento dinâmico).
func hotp(secret []byte, counter int64, digits int) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(counter)) //nolint:gosec // G115: contador de tempo é positivo
	m := hmac.New(sha1.New, secret)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for range digits {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, code%mod)
}

// verifyTOTP confere o código na janela ±totpSkew e devolve o passo aceito.
// Passos <= lastStep são recusados (anti-replay): cada código vale uma vez.
func verifyTOTP(secret []byte, code string, now time.Time, lastStep int64) (int64, bool) {
	if len(code) != totpDigits {
		return 0, false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	cur := totpStep(now)
	matched, found := int64(0), false
	for d := int64(-totpSkew); d <= totpSkew; d++ {
		step := cur + d
		// Percorre todos os passos sem sair cedo (tempo constante na janela).
		if subtle.ConstantTimeCompare([]byte(hotp(secret, step, totpDigits)), []byte(code)) == 1 && step > lastStep {
			matched, found = step, true
		}
	}
	return matched, found
}

// totpURI monta o otpauth:// lido pelos apps autenticadores (o QR).
func totpURI(issuer, account string, secret []byte) string {
	v := url.Values{}
	v.Set("secret", b32.EncodeToString(secret))
	v.Set("issuer", issuer)
	v.Set("algorithm", "SHA1")
	v.Set("digits", fmt.Sprint(totpDigits))
	v.Set("period", fmt.Sprint(int(totpPeriod/time.Second)))
	return "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + v.Encode()
}

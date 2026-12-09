package auth

import (
	"strings"
	"testing"
	"time"
)

// Vetores oficiais da RFC 6238, apêndice B (SHA-1, 8 dígitos).
func TestHOTPMatchesRFC6238Vectors(t *testing.T) {
	secret := []byte("12345678901234567890")
	for unix, want := range map[int64]string{
		59:          "94287082",
		1111111109:  "07081804",
		1111111111:  "14050471",
		1234567890:  "89005924",
		2000000000:  "69279037",
		20000000000: "65353130",
	} {
		if got := hotp(secret, totpStep(time.Unix(unix, 0)), 8); got != want {
			t.Errorf("T=%d: %s, queria %s", unix, got, want)
		}
	}
}

func TestVerifyTOTPWindowAndReplay(t *testing.T) {
	secret := newTOTPSecret()
	now := time.Unix(1_800_000_000, 0)
	step := totpStep(now)
	code := hotp(secret, step, totpDigits)

	got, ok := verifyTOTP(secret, code, now, 0)
	if !ok || got != step {
		t.Fatal("código atual recusado")
	}
	if _, ok := verifyTOTP(secret, code, now, got); ok {
		t.Fatal("replay do mesmo código aceito")
	}
	if _, ok := verifyTOTP(secret, hotp(secret, step-1, totpDigits), now, 0); !ok {
		t.Fatal("passo anterior (relógio atrasado) recusado")
	}
	if _, ok := verifyTOTP(secret, hotp(secret, step+1, totpDigits), now, 0); !ok {
		t.Fatal("passo seguinte (relógio adiantado) recusado")
	}
	if _, ok := verifyTOTP(secret, hotp(secret, step-2, totpDigits), now, 0); ok {
		t.Fatal("código fora da janela aceito")
	}
	for _, bad := range []string{"", "12345", "1234567", "12a456", "１２３４５６"} {
		if _, ok := verifyTOTP(secret, bad, now, 0); ok {
			t.Errorf("formato inválido aceito: %q", bad)
		}
	}
}

func FuzzVerifyTOTP(f *testing.F) {
	secret := []byte("12345678901234567890")
	for _, s := range []string{"123456", "", "abcdef", "000000", "9999999"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, code string) {
		step, ok := verifyTOTP(secret, code, time.Unix(1_800_000_000, 0), 0)
		if ok && (len(code) != totpDigits || step <= 0) {
			t.Fatalf("aceitou %q com passo %d", code, step)
		}
	})
}

func TestTOTPURI(t *testing.T) {
	u := totpURI("Regente", "gabriel", []byte("12345678901234567890"))
	for _, want := range []string{"otpauth://totp/Regente:gabriel?", "secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", "issuer=Regente", "digits=6", "period=30"} {
		if !strings.Contains(u, want) {
			t.Errorf("URI sem %q: %s", want, u)
		}
	}
}

func TestPasswordHashing(t *testing.T) {
	p := argonParams{Memory: 8 * 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32} // leve para o teste
	h := hashPassword("senha muito boa", p)
	if !strings.HasPrefix(h, "$argon2id$v=19$m=8192,t=1,p=1$") {
		t.Fatalf("formato PHC: %s", h)
	}
	if h == hashPassword("senha muito boa", p) {
		t.Fatal("salt não é aleatório")
	}
	ok, rehash, err := verifyPassword("senha muito boa", h, defaultArgon())
	if err != nil || !ok || !rehash {
		t.Fatalf("verify: ok=%v rehash=%v err=%v", ok, rehash, err)
	}
	if ok, _, _ := verifyPassword("senha muito boA", h, p); ok {
		t.Fatal("senha errada aceita")
	}
	for _, bad := range []string{"", "$argon2i$v=19$m=8192,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA",
		"$argon2id$v=19$m=99999999,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA", "$argon2id$v=19$m=8192,t=1,p=1$!!$!!"} {
		if _, _, err := verifyPassword("x", bad, p); err == nil {
			t.Errorf("hash inválido aceito: %q", bad)
		}
	}
}

func TestPasswordPolicy(t *testing.T) {
	if checkPasswordPolicy("curta") == nil || checkPasswordPolicy(strings.Repeat("a", 300)) == nil {
		t.Fatal("limites não aplicados")
	}
	if checkPasswordPolicy("açaí com granola") != nil {
		t.Fatal("senha válida recusada")
	}
}

func TestLimiterProgressiveLockout(t *testing.T) {
	now := time.Unix(0, 0)
	l := newLimiter(func() time.Time { return now })
	for range freeFailures - 1 {
		l.fail("ip:1")
	}
	if ok, _ := l.allow("ip:1"); !ok {
		t.Fatal("bloqueou antes do limite")
	}
	l.fail("ip:1")
	if ok, wait := l.allow("ip:1", "user:x"); ok || wait != time.Second {
		t.Fatalf("primeiro bloqueio: ok=%v wait=%v", ok, wait)
	}
	l.fail("ip:1")
	if _, wait := l.allow("ip:1"); wait != 2*time.Second {
		t.Fatalf("segundo bloqueio deveria dobrar: %v", wait)
	}
	for range 30 {
		l.fail("ip:1")
	}
	if _, wait := l.allow("ip:1"); wait != maxLockout {
		t.Fatalf("teto do bloqueio: %v", wait)
	}
	now = now.Add(maxLockout + time.Second)
	if ok, _ := l.allow("ip:1"); !ok {
		t.Fatal("não liberou após o bloqueio")
	}
	l.success("ip:1")
	if _, ok := l.m["ip:1"]; ok {
		t.Fatal("sucesso não zerou")
	}
}

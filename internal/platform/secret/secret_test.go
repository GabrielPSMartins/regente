package secret

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

const value = "sk-super-secreto-1234"

func TestNeverLeaks(t *testing.T) {
	s := New(value)
	wrapper := struct {
		Name  string
		Token Secret
	}{"x", s}

	outputs := map[string]string{}
	for _, verb := range []string{"%s", "%v", "%+v", "%#v", "%q", "%x", "%X", "%T"} {
		outputs["fmt "+verb] = fmt.Sprintf(verb, s)
		outputs["fmt struct "+verb] = fmt.Sprintf(verb, wrapper)
	}
	outputs["fmt ptr"] = fmt.Sprintf("%v", &s)
	outputs["erro"] = fmt.Errorf("falhou com %v", s).Error()
	outputs["errors.New"] = errors.New("x " + s.String()).Error()

	j, err := json.Marshal(wrapper)
	if err != nil {
		t.Fatal(err)
	}
	outputs["json"] = string(j)

	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	log.Info("evento", "token", s, "obj", wrapper)
	tlog := slog.New(slog.NewTextHandler(&buf, nil))
	tlog.Info("evento", slog.Any("token", s))
	outputs["slog"] = buf.String()

	for name, out := range outputs {
		if strings.Contains(out, value) || strings.Contains(out, "secreto") || strings.Contains(out, fmt.Sprintf("%x", value)) {
			t.Errorf("%s vazou o segredo: %s", name, out)
		}
	}
}

func TestRevealAndHint(t *testing.T) {
	s := New(value)
	if s.Reveal() != value {
		t.Fatal("Reveal não devolve o valor")
	}
	if got := s.Hint(); got != "…1234" {
		t.Fatalf("Hint = %q", got)
	}
	if New("curto").Hint() != "" {
		t.Fatal("Hint não deve expor segredos curtos")
	}
	if !(Secret{}).IsZero() || s.IsZero() {
		t.Fatal("IsZero incorreto")
	}
}

func TestLooksSensitive(t *testing.T) {
	for k, want := range map[string]bool{
		"password": true, "api_key": true, "GITHUB_TOKEN": true, "totp_code": true, "Cookie": true,
		"usuario": false, "action": false, "path": false,
	} {
		if LooksSensitive(k) != want {
			t.Errorf("LooksSensitive(%q) = %v", k, !want)
		}
	}
}

package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/GabrielPSMartins/regente/internal/platform/secret"
)

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("log não é JSON: %v: %s", err, b)
	}
	return m
}

func TestContextIDs(t *testing.T) {
	var buf bytes.Buffer
	log := New(&buf, slog.LevelInfo, "json").With("comp", "teste")
	ctx := WithRunID(WithRequestID(context.Background(), "req-1"), "run-9")
	log.InfoContext(ctx, "olá")

	m := decode(t, buf.Bytes())
	if m[KeyRequestID] != "req-1" || m[KeyRunID] != "run-9" || m["comp"] != "teste" {
		t.Fatalf("campos ausentes: %v", m)
	}
}

func TestNoIDsWithoutContext(t *testing.T) {
	var buf bytes.Buffer
	New(&buf, slog.LevelInfo, "json").Info("olá")
	m := decode(t, buf.Bytes())
	if _, ok := m[KeyRequestID]; ok {
		t.Fatalf("request_id não deveria existir: %v", m)
	}
}

func TestRedaction(t *testing.T) {
	var buf bytes.Buffer
	log := New(&buf, slog.LevelDebug, "json")
	log.Info("x",
		"password", "hunter2",
		"api_key", "abc",
		"Authorization", "Bearer zzz",
		"github_token", "ghp_x",
		"cofre", secret.New("valor-cofre"),
		"usuario", "gabriel",
	)
	out := buf.String()
	for _, leaked := range []string{"hunter2", "abc", "Bearer zzz", "ghp_x", "valor-cofre"} {
		if strings.Contains(out, leaked) {
			t.Errorf("vazou %q: %s", leaked, out)
		}
	}
	if !strings.Contains(out, `"usuario":"gabriel"`) {
		t.Errorf("redigiu demais: %s", out)
	}
}

func TestLevelAndTextFormat(t *testing.T) {
	var buf bytes.Buffer
	log := New(&buf, slog.LevelWarn, "text")
	log.Info("ignorado")
	log.Warn("aviso", "token", "t")
	out := buf.String()
	if strings.Contains(out, "ignorado") || !strings.Contains(out, "aviso") || !strings.Contains(out, "token="+secret.Redacted) {
		t.Fatalf("saída inesperada: %s", out)
	}
}

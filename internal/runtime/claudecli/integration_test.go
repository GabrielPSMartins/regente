//go:build integration

// Teste de contrato contra o `claude` real. CONSOME A ASSINATURA de quem roda
// (4 chamadas curtas com haiku). Nunca roda no CI:
//
//	go test -tags integration -run TestIntegration -count=1 ./internal/runtime/claudecli/
package claudecli

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/GabrielPSMartins/regente/internal/runtime"
	"github.com/GabrielPSMartins/regente/internal/runtime/executortest"
)

func TestIntegrationContract(t *testing.T) {
	ws := t.TempDir() // fora de qualquer repositório (CLAUDE.md alheio, spike §10.1)
	executortest.Run(t, func(t *testing.T) runtime.AgentExecutor {
		e, err := New(Options{
			TmpDir: filepath.Join(t.TempDir(), "tmp"), Getenv: os.Getenv,
			Log: slog.New(slog.NewTextHandler(os.Stderr, nil)),
		})
		if err != nil {
			t.Fatal(err)
		}
		return e
	},
		runtime.RunSpec{RunID: "it", Model: "haiku", Effort: "low", MaxTurns: 3, Workspace: ws,
			Instructions: "Responda sempre em português, em no máximo uma frase."},
		executortest.Prompts{
			Short: "Diga apenas: oi.",
			Slow:  "Escreva os números de 1 a 300 por extenso, um por linha, sem comentários.",
		},
		3*time.Minute)
}

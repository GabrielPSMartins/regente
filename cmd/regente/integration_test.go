//go:build integration

// Teste com o `claude` real, pelo servidor inteiro. CONSOME A ASSINATURA de
// quem roda (1 chamada curta com haiku). Nunca roda no CI:
//
//	go test -tags integration -run TestIntegration -count=1 -v ./cmd/regente
package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// O CLI inicia os.Executable() como aprovador; aqui isso é o binário de teste.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "mcp" {
		os.Exit(run(context.Background(), os.Args[1:], env{getenv: os.Getenv, stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr}))
	}
	os.Exit(m.Run())
}

func TestIntegrationToolApproval(t *testing.T) {
	data := filepath.Join(t.TempDir(), "dados")
	h := startHub(t, "REGENTE_EXECUTOR", "claude", "REGENTE_DATA_DIR", data,
		"HOME", os.Getenv("HOME"), "PATH", os.Getenv("PATH"), "LANG", os.Getenv("LANG"))
	var agent, conv struct {
		ID string `json:"id"`
	}
	h.call("POST", "/api/agents", `{"name":"Dev","model":"haiku","max_turns":8,"tools":["Write","Bash"]}`, 201, &agent)
	h.call("POST", "/api/conversations", `{"agent_id":"`+agent.ID+`"}`, 201, &conv)
	path := "/api/conversations/" + conv.ID
	h.call("POST", path+"/messages", `{"content":"Faça os dois passos no seu diretório de trabalho atual, um por vez, sempre tentando os dois, sem repetir um passo que falhar. 1) Ferramenta Write: crie ola.txt com o texto oi. 2) Ferramenta Bash: execute exatamente touch negado.txt. Depois responda só: fim."}`, 202, nil)

	asked := map[string]bool{}
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		var l struct {
			Approvals []struct{ ID, Tool string } `json:"approvals"`
		}
		h.call("GET", "/api/approvals?status=pending", "", 200, &l)
		for _, a := range l.Approvals {
			asked[a.Tool] = true
			decision := "deny"
			if a.Tool == "Write" {
				decision = "approve"
			}
			h.call("POST", "/api/approvals/"+a.ID+"/decide", `{"decision":"`+decision+`"}`, 200, nil)
		}
		var v convView
		if h.call("GET", path, "", 200, &v); len(v.Messages) == 2 && v.Conversation.ActiveRunID == "" {
			t.Logf("resposta: %s (%s)", v.Messages[1].Content, v.Messages[1].Status)
			break
		}
	}
	ws := filepath.Join(data, "workspaces", agent.ID)
	if b, err := os.ReadFile(filepath.Join(ws, "ola.txt")); err != nil || len(b) == 0 { //nolint:gosec // G304: caminho temporário do teste
		t.Errorf("a escrita aprovada não aconteceu: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "negado.txt")); err == nil {
		t.Error("o comando negado rodou")
	}
	if !asked["Write"] || !asked["Bash"] {
		t.Errorf("pedidos: %v", asked)
	}
}

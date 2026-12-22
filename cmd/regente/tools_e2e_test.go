package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestToolApprovalEndToEnd cobre o "pronto quando" da Fase 4 com o executor
// fake: o agente pede um comando, a aprovação aparece na API, a pessoa decide
// e a execução segue.
func TestToolApprovalEndToEnd(t *testing.T) {
	h := startHub(t)
	var agent, conv struct {
		ID string `json:"id"`
	}
	h.call("POST", "/api/agents", `{"name":"X","model":"haiku","tools":["Tudo"]}`, 400, nil)
	h.call("POST", "/api/agents", `{"name":"Dev","model":"haiku","tools":["Bash","Read"]}`, 201, &agent)
	h.call("POST", "/api/conversations", `{"agent_id":"`+agent.ID+`"}`, 201, &conv)
	path := "/api/conversations/" + conv.ID

	send := func(tool, input string) {
		t.Helper()
		h.call("POST", path+"/messages", `{"content":"/tool `+tool+` `+strings.ReplaceAll(input, `"`, `\"`)+`"}`, 202, nil)
	}
	type approval struct {
		ID            string  `json:"id"`
		Tool          string  `json:"tool"`
		RememberScope *string `json:"remember_scope"`
		Input         struct {
			Command  string `json:"command"`
			FilePath string `json:"file_path"`
		} `json:"input"`
	}
	pending := func() approval {
		t.Helper()
		var l struct {
			Approvals []approval `json:"approvals"`
		}
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if h.call("GET", "/api/approvals?status=pending", "", 200, &l); len(l.Approvals) == 1 {
				var a approval
				h.call("GET", "/api/approvals/"+l.Approvals[0].ID, "", 200, &a)
				return a
			}
		}
		t.Fatal("a aprovação não apareceu")
		return approval{}
	}
	reply := func(n int, want string) {
		t.Helper()
		v := h.waitMessages(path, n)
		if got := v.Messages[n-1].Content; !strings.Contains(got, want) {
			t.Fatalf("resposta %q, queria %q", got, want)
		}
	}

	// 1. Aprova e lembra: a segunda vez não pergunta.
	send("Bash", `{"command":"go test ./..."}`)
	a := pending()
	if a.Tool != "Bash" || a.Input.Command != "go test ./..." || a.RememberScope == nil || *a.RememberScope != "go test ./..." {
		t.Fatalf("pedido: %+v", a)
	}
	h.call("POST", "/api/approvals/"+a.ID+"/decide", `{"decision":"approve","remember":true}`, 200, nil)
	reply(2, "executaria Bash")
	send("Bash", `{"command":"go test ./..."}`)
	reply(4, "executaria Bash")

	// 2. Nega: o agente recebe a negação e segue.
	send("Bash", `{"command":"rm -rf x; ls"}`)
	if a = pending(); a.RememberScope != nil {
		t.Fatalf("comando composto não pode ser lembrado: %+v", a)
	}
	h.call("POST", "/api/approvals/"+a.ID+"/decide", `{"decision":"deny"}`, 200, nil)
	reply(6, "negado por uma pessoa")

	// 3. O pedido mostra o caminho real; fora do workspace nem pergunta.
	send("Read", `{"file_path":"src/a.go"}`)
	if a = pending(); !strings.HasSuffix(a.Input.FilePath, "/workspaces/"+agent.ID+"/src/a.go") {
		t.Fatalf("caminho não resolvido: %+v", a)
	}
	h.call("POST", "/api/approvals/"+a.ID+"/decide", `{"decision":"approve"}`, 200, nil)
	reply(8, "executaria Read")
	send("Read", `{"file_path":"/etc/passwd"}`)
	reply(10, "caminho fora do workspace")
	send("Write", `{"file_path":"x"}`)
	reply(12, "ferramenta não liberada")

	// 4. Cancelar a execução encerra o pedido.
	send("Bash", `{"command":"ls"}`)
	a = pending()
	h.call("POST", path+"/cancel", "", 202, nil)
	h.waitMessages(path, 14)
	h.call("POST", "/api/approvals/"+a.ID+"/decide", `{"decision":"approve"}`, 409, nil)
}

func TestMCPCommandIsInternal(t *testing.T) {
	for _, tc := range []struct {
		args []string
		vars map[string]string
		want int
	}{
		{[]string{"mcp"}, nil, exitUsage},
		{[]string{"mcp", "permission"}, nil, exitUsage},
		{[]string{"mcp", "permission"}, map[string]string{"REGENTE_MCP_SOCKET": "/nao/existe", "REGENTE_MCP_TOKEN": "x"}, exitOK},
	} {
		e, out, _ := testEnv(tc.vars)
		e.stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"permission_prompt","arguments":{"tool_name":"Bash","input":{}}}}` + "\n")
		if code := run(context.Background(), tc.args, e); code != tc.want {
			t.Fatalf("%v: código %d", tc.args, code)
		}
		if b := out.String(); tc.want == exitOK && !strings.Contains(b, `\"deny\"`) {
			t.Fatalf("Hub fora do ar deveria negar: %s", b)
		}
	}
}

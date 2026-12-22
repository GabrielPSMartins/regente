package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestServePermission(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	release := make(chan struct{})
	served := make(chan error, 1)
	go func() {
		served <- ServePermission(context.Background(), inR, outW, func(ctx context.Context, tool string, in json.RawMessage) Decision {
			switch tool {
			case "Lenta":
				select {
				case <-release:
				case <-ctx.Done():
				}
				return Decision{Message: "tarde"}
			case "SemEntrada":
				return Decision{Allow: true}
			}
			return Decision{Allow: tool == "Read", Input: in, Message: "não pode"}
		})
	}()
	sc := bufio.NewScanner(outR)
	recv := func() string {
		t.Helper()
		if !sc.Scan() {
			t.Fatal("servidor fechou")
		}
		return sc.Text()
	}
	send := func(s string) { _, _ = io.WriteString(inW, s+"\n") }
	call := func(id, tool string) {
		send(`{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"permission_prompt","arguments":{"tool_name":"` + tool + `","input":{"file_path":"/w/x"},"tool_use_id":"t"}}}`)
	}

	send("lixo")
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`) // sem id: sem resposta
	send(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	if s := recv(); !strings.Contains(s, `"id":0`) || !strings.Contains(s, "2025-11-25") {
		t.Fatal(s)
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if s := recv(); !strings.Contains(s, "permission_prompt") {
		t.Fatal(s)
	}
	call("2", "Lenta") // não pode travar as próximas
	call("3", "Read")
	if s := recv(); !strings.Contains(s, `"id":3`) || !strings.Contains(s, `\"behavior\":\"allow\",\"updatedInput\":{\"file_path\":\"/w/x\"}`) {
		t.Fatal(s)
	}
	call("4", "Bash")
	if s := recv(); !strings.Contains(s, `\"behavior\":\"deny\"`) || !strings.Contains(s, "não pode") {
		t.Fatal(s)
	}
	call("5", "SemEntrada") // allow sem entrada avaliada vira negação
	if s := recv(); !strings.Contains(s, `\"behavior\":\"deny\"`) {
		t.Fatal(s)
	}
	for _, bad := range []string{`"method":"tools/call","params":{"name":"outra"}`, `"method":"tools/call"`, `"method":"resources/list"`} {
		send(`{"jsonrpc":"2.0","id":6,` + bad + `}`)
		if s := recv(); !strings.Contains(s, `"error"`) {
			t.Fatal(s)
		}
	}
	close(release)
	if s := recv(); !strings.Contains(s, `"id":2`) {
		t.Fatal(s)
	}
	call("7", "Read")
	recv()
	_ = inW.Close()
	select {
	case err := <-served:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("não encerrou com a entrada fechada")
	}
}

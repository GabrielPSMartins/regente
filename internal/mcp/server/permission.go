package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// maxMessage é a maior mensagem aceita (Write leva o arquivo inteiro).
const maxMessage = 16 << 20

// Decision é a resposta a um pedido de permissão do Claude Code.
type Decision struct {
	Allow   bool
	Input   json.RawMessage // entrada a executar no lugar da original
	Message string          // motivo da negação, que o modelo lê
}

// Decide responde a um pedido. Pode bloquear e é chamada em paralelo.
type Decide func(ctx context.Context, tool string, input json.RawMessage) Decision

type (
	request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	response struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result,omitempty"`
		Error   *rpcError       `json:"error,omitempty"`
	}
	rpcError struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
)

// ServePermission atende, por stdio, um servidor MCP só com a ferramenta
// permission_prompt, até in fechar. O formato foi conferido no spike
// (docs/spikes/claudecli.md §12). Só o necessário do protocolo, sem
// biblioteca: o servidor completo é da Fase 6.
func ServePermission(ctx context.Context, in io.Reader, out io.Writer, decide Decide) error {
	ctx, cancel := context.WithCancel(ctx)
	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		enc = json.NewEncoder(out)
	)
	defer wg.Wait()
	defer cancel() // in fechou: o CLI saiu e ninguém espera as respostas
	send := func(r response) {
		mu.Lock()
		defer mu.Unlock()
		r.JSONRPC = "2.0"
		_ = enc.Encode(r) // falha de escrita: o CLI saiu, e a leitura encerra o laço
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64<<10), maxMessage)
	for sc.Scan() {
		var req request
		if json.Unmarshal(sc.Bytes(), &req) != nil || len(req.ID) == 0 {
			continue // linha inválida ou notificação: não há a quem responder
		}
		if req.Method != "tools/call" {
			res, rerr := describe(req)
			send(response{ID: req.ID, Result: res, Error: rerr})
			continue
		}
		wg.Add(1)
		go func() { // em paralelo: uma aprovação pendente não trava as outras
			defer wg.Done()
			res, rerr := call(ctx, req.Params, decide)
			send(response{ID: req.ID, Result: res, Error: rerr})
		}()
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("mcp: ler pedido: %w", err)
	}
	return nil
}

func describe(req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "regente", "version": "1"},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": []any{map[string]any{
			"name": "permission_prompt", "description": "Uso interno: decide permissões de ferramentas.",
			"inputSchema": map[string]any{"type": "object", "required": []string{"tool_name", "input"}, "properties": map[string]any{
				"tool_name": map[string]any{"type": "string"}, "input": map[string]any{"type": "object"}, "tool_use_id": map[string]any{"type": "string"},
			}},
		}}}, nil
	}
	return nil, &rpcError{Code: -32601, Message: "método não suportado"}
}

func call(ctx context.Context, params json.RawMessage, decide Decide) (any, *rpcError) {
	var p struct {
		Name      string `json:"name"`
		Arguments struct {
			Tool  string          `json:"tool_name"`
			Input json.RawMessage `json:"input"`
		} `json:"arguments"`
	}
	if json.Unmarshal(params, &p) != nil || p.Name != "permission_prompt" {
		return nil, &rpcError{Code: -32602, Message: "parâmetros inválidos"}
	}
	d := decide(ctx, p.Arguments.Tool, p.Arguments.Input)
	answer := map[string]any{"behavior": "deny", "message": "Negado pelo Regente: " + d.Message}
	if d.Allow && len(d.Input) > 0 {
		answer = map[string]any{"behavior": "allow", "updatedInput": d.Input}
	}
	b, err := json.Marshal(answer)
	if err != nil {
		return nil, &rpcError{Code: -32603, Message: "erro interno"}
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": string(b)}}}, nil
}

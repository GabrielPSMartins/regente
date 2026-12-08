// Command mcpserver é um servidor MCP mínimo, por stdio, usado só pelo spike
// claudecli. Código descartável: escrito à mão com a stdlib para não antecipar
// a escolha de biblioteca MCP (ADR-006).
//
// Ferramentas:
//   - echo: devolve o texto recebido (teste de --mcp-config e --allowedTools);
//   - approve: alvo do --permission-prompt-tool; responde allow ou deny
//     conforme a variável SPIKE_DECISION.
//
// Toda mensagem recebida é anexada ao arquivo em SPIKE_MCP_LOG, para
// documentar o formato que o Claude Code envia.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type server struct {
	out      *json.Encoder
	log      io.Writer
	decision string
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mcpserver:", err)
		os.Exit(1)
	}
}

func run() error {
	logW := io.Discard
	if p := os.Getenv("SPIKE_MCP_LOG"); p != "" {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // G304: caminho definido pelo próprio spike
		if err != nil {
			return fmt.Errorf("abrir log: %w", err)
		}
		defer f.Close()
		logW = f
	}
	s := &server{out: json.NewEncoder(os.Stdout), log: logW, decision: os.Getenv("SPIKE_DECISION")}
	return s.serve(os.Stdin)
}

func (s *server) serve(in io.Reader) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		_, _ = fmt.Fprintf(s.log, "%s\n", line)
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			continue // linha inválida: ignorada (spike)
		}
		if len(req.ID) == 0 {
			continue // notificação: não exige resposta
		}
		result, rerr := s.handle(req)
		resp := response{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rerr}
		if err := s.out.Encode(resp); err != nil {
			return fmt.Errorf("escrever resposta: %w", err)
		}
	}
	return sc.Err()
}

func (s *server) handle(req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return map[string]any{
			"protocolVersion": p.ProtocolVersion, // ecoa a versão pedida pelo cliente
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "regente-spike", "version": "0.0.1"},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": []any{
			map[string]any{
				"name":        "echo",
				"description": "Devolve o texto recebido.",
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"text": map[string]any{"type": "string"}},
					"required":   []string{"text"},
				},
			},
			map[string]any{
				"name":        "approve",
				"description": "Decide pedidos de permissão do Claude Code (spike).",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"tool_name":   map[string]any{"type": "string"},
						"input":       map[string]any{"type": "object"},
						"tool_use_id": map[string]any{"type": "string"},
					},
				},
			},
		}}, nil
	case "tools/call":
		return s.call(req.Params)
	default:
		return nil, &rpcError{Code: -32601, Message: "método não suportado: " + req.Method}
	}
}

func (s *server) call(raw json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &rpcError{Code: -32602, Message: "parâmetros inválidos"}
	}
	switch p.Name {
	case "echo":
		txt, _ := p.Arguments["text"].(string)
		return textResult(txt), nil
	case "approve":
		var decision map[string]any
		if s.decision == "allow" {
			decision = map[string]any{"behavior": "allow", "updatedInput": p.Arguments["input"]}
		} else { // deny-by-default: qualquer valor diferente de "allow" nega
			decision = map[string]any{"behavior": "deny", "message": "negado pelo servidor MCP do spike"}
		}
		b, err := json.Marshal(decision)
		if err != nil {
			return nil, &rpcError{Code: -32603, Message: "falha ao serializar decisão"}
		}
		return textResult(string(b)), nil
	default:
		return nil, &rpcError{Code: -32602, Message: "ferramenta desconhecida"}
	}
}

func textResult(s string) map[string]any {
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": s}}}
}

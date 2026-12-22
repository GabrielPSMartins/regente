package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/GabrielPSMartins/regente/internal/mcp/server"
	"github.com/GabrielPSMartins/regente/internal/runtime/claudecli"
)

// mcpCommand é iniciado pelo CLI claude, não por pessoas: repassa pedidos de
// permissão ao Hub. Não abre banco nem chave mestra.
func mcpCommand(ctx context.Context, args []string, e env) error {
	socket, token := e.getenv(claudecli.EnvSocket), e.getenv(claudecli.EnvToken)
	if len(args) != 1 || args[0] != "permission" || socket == "" || token == "" {
		_, _ = fmt.Fprintln(e.stderr, "regente mcp permission: uso interno, iniciado pelo Regente durante uma execução")
		return errUsage
	}
	return server.ServePermission(ctx, e.stdin, e.stdout, func(ctx context.Context, tool string, input json.RawMessage) server.Decision {
		p, err := claudecli.AskBridge(ctx, socket, token, tool, input)
		if err != nil {
			return server.Decision{Message: "não foi possível consultar o Regente"}
		}
		return server.Decision{Allow: p.Allow, Input: p.Input, Message: p.Reason}
	})
}

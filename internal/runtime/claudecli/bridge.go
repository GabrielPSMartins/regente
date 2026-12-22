package claudecli

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/GabrielPSMartins/regente/internal/runtime"
)

// O CLI pede permissão a um servidor MCP que ele mesmo inicia (`regente mcp
// permission`). Esse processo repassa cada pedido ao Hub por um socket Unix
// que só existe durante a execução (ADR-021).

// Nomes do servidor e das variáveis que ele recebe pelo mcp-config.
const (
	mcpServerName  = "regente"
	permissionTool = "mcp__" + mcpServerName + "__permission_prompt"
	EnvSocket      = "REGENTE_MCP_SOCKET"
	EnvToken       = "REGENTE_MCP_TOKEN" //nolint:gosec // G101: nome da variável, não um segredo
)

// maxSocketPath: o kernel aceita 108 bytes (104 no macOS), com o terminador.
const maxSocketPath = 100

type bridgeRequest struct {
	Token string          `json:"token"`
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
}

type bridge struct {
	dir, config, token string
	ln                 net.Listener
	auth               runtime.Authorize
	cancel             context.CancelFunc
	wg                 sync.WaitGroup
}

// startBridge abre o socket e grava o mcp-config, ambos num diretório 0700.
func (e *Executor) startBridge(ctx context.Context, auth runtime.Authorize) (_ *bridge, err error) {
	if auth == nil || e.selfBin == "" {
		return nil, errors.New("claudecli: ferramentas exigem um aprovador")
	}
	dir, err := os.MkdirTemp(e.tmpDir, "mcp-*") // MkdirTemp usa 0700
	if err == nil && len(filepath.Join(dir, "s")) > maxSocketPath {
		_ = os.RemoveAll(dir)
		dir, err = os.MkdirTemp("", "regente-*")
	}
	if err != nil {
		return nil, err
	}
	b := &bridge{dir: dir, config: filepath.Join(dir, "mcp.json"), token: rand.Text(), auth: auth}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	sock := filepath.Join(dir, "s")
	cfg, err := json.Marshal(map[string]any{"mcpServers": map[string]any{mcpServerName: map[string]any{
		"command": e.selfBin, "args": []string{"mcp", "permission"},
		"env": map[string]string{EnvSocket: sock, EnvToken: b.token},
	}}})
	if err != nil {
		return nil, err
	}
	// Em arquivo, e não na linha de comando, que outros usuários podem ler.
	if err = os.WriteFile(b.config, cfg, 0o600); err != nil {
		return nil, err
	}
	var lc net.ListenConfig
	if b.ln, err = lc.Listen(ctx, "unix", sock); err != nil {
		return nil, err
	}
	bctx, cancel := context.WithCancel(ctx)
	b.cancel = cancel
	b.wg.Add(1)
	go b.serve(bctx)
	return b, nil
}

// close nega o que estiver esperando e só volta quando ninguém mais usa auth.
func (b *bridge) close() {
	b.cancel()
	_ = b.ln.Close()
	b.wg.Wait()
	_ = os.RemoveAll(b.dir)
}

func (b *bridge) serve(ctx context.Context) {
	defer b.wg.Done()
	for {
		c, err := b.ln.Accept()
		if err != nil {
			return
		}
		b.wg.Add(1)
		go func() {
			defer b.wg.Done()
			b.handle(ctx, c)
		}()
	}
}

func (b *bridge) handle(ctx context.Context, c net.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	defer func() { _ = c.Close() }()

	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(io.LimitReader(c, maxLine))
	line, err := r.ReadBytes('\n')
	var req bridgeRequest
	if err != nil || json.Unmarshal(line, &req) != nil || subtle.ConstantTimeCompare([]byte(req.Token), []byte(b.token)) != 1 {
		return // fechar sem resposta: o cliente nega
	}
	_ = c.SetReadDeadline(time.Time{})
	b.wg.Add(1)
	go func() { // se quem perguntou morrer, ninguém mais espera a resposta
		defer b.wg.Done()
		_, _ = r.ReadByte()
		cancel()
	}()
	res := b.authorize(ctx, req)
	_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = encode(c, res)
}

// authorize isola panics: um defeito aqui nega a ação e não derruba o Hub.
func (b *bridge) authorize(ctx context.Context, req bridgeRequest) (p runtime.Permission) {
	defer func() {
		if recover() != nil {
			p = runtime.Permission{Reason: "erro interno"}
		}
	}()
	return b.auth(ctx, req.Tool, req.Input)
}

// AskBridge é o lado do cliente, usado por `regente mcp permission`. Qualquer
// erro deve virar negação.
func AskBridge(ctx context.Context, socket, token, tool string, input json.RawMessage) (runtime.Permission, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return runtime.Permission{}, fmt.Errorf("falar com o Regente: %w", err)
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if err := encode(c, bridgeRequest{Token: token, Tool: tool, Input: input}); err != nil {
		return runtime.Permission{}, err
	}
	var p runtime.Permission
	if err := json.NewDecoder(io.LimitReader(c, maxLine)).Decode(&p); err != nil {
		return runtime.Permission{}, fmt.Errorf("resposta do Regente: %w", err)
	}
	return p, nil
}

func encode(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false) // <, > e & ocupariam 6 bytes cada e estourariam maxLine
	return enc.Encode(v)
}

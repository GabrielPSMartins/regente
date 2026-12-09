package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
	"rsc.io/qr"

	"github.com/GabrielPSMartins/regente/internal/auth"
	"github.com/GabrielPSMartins/regente/internal/platform/config"
	"github.com/GabrielPSMartins/regente/internal/platform/logging"
	"github.com/GabrielPSMartins/regente/internal/platform/secret"
)

const adminUsage = `uso: regente admin <comando> [flags] [-- flags do serve]

comandos:
  create-user   cria um usuário (senha sem eco + TOTP pelo QR)

A configuração (diretório de dados, chave mestra) vem das mesmas variáveis
REGENTE_* do serve, ou de flags do serve depois de "--".
`

// admin roda comandos locais de administração. Não existe cadastro pela
// web: criar usuário exige acesso ao terminal da máquina do Hub (ADR-011).
func admin(ctx context.Context, args []string, e env) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "help" {
		_, _ = io.WriteString(e.stderr, adminUsage)
		if len(args) == 0 {
			return errUsage
		}
		return flag.ErrHelp
	}
	switch args[0] {
	case "create-user":
		return createUser(ctx, args[1:], e)
	default:
		_, _ = fmt.Fprintf(e.stderr, "regente admin: comando desconhecido %q\n\n%s", args[0], adminUsage)
		return errUsage
	}
}

func createUser(ctx context.Context, args []string, e env) error {
	fs := flag.NewFlagSet("admin create-user", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	username := fs.String("username", "", "nome do usuário (a-z, 0-9, . _ -)")
	role := fs.String("role", string(auth.RoleMember), "admin|member")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errUsage
	}
	cfg, err := config.Load(fs.Args(), e.getenv, e.stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		_, _ = fmt.Fprintln(e.stderr, "regente: configuração inválida:\n"+err.Error())
		return errUsage
	}

	log := logging.New(e.stderr, cfg.LogLevel, cfg.LogFormat)
	c, err := openCore(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer c.close()

	enr, err := c.auth.NewEnrollment(strings.ToLower(*username))
	if err != nil {
		return err
	}
	if !auth.Role(*role).Valid() {
		return auth.ErrInvalidRole
	}

	pw, err := e.readPassword(fmt.Sprintf("Senha para %s (mínimo %d caracteres): ", enr.Username, auth.MinPasswordLen))
	if err != nil {
		return err
	}
	again, err := e.readPassword("Repita a senha: ")
	if err != nil {
		return err
	}
	if pw != again {
		return errors.New("as senhas não conferem")
	}

	out := e.stdout
	_, _ = fmt.Fprintln(out, "\nEscaneie o QR no app autenticador (Aegis, 2FAS, Google Authenticator...):")
	if err := printQR(out, enr.URI); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, "Sem câmera? Cadastre manualmente esta URI (não compartilhe):")
	_, _ = fmt.Fprintln(out, enr.URI)
	_, _ = fmt.Fprint(out, "\nCódigo de 6 dígitos mostrado no app: ")
	code, err := bufio.NewReader(e.stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}

	id, err := c.auth.CreateUser(ctx, enr, secret.New(pw), auth.Role(*role), strings.TrimSpace(code))
	clear(enr.Secret)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "\nUsuário %q criado (papel %s, id %s).\n", id.Username, id.Role, id.ID)
	return nil
}

// printQR desenha o QR com cores ANSI explícitas (fundo branco e preto), o
// que funciona em terminais com tema claro ou escuro. Dois espaços por módulo
// deixam o código quadrado.
func printQR(w io.Writer, text string) error {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return fmt.Errorf("gerar QR: %w", err)
	}
	const (
		white = "\x1b[47m  "
		black = "\x1b[40m  "
		reset = "\x1b[0m"
		quiet = 2 // margem obrigatória ao redor do código
	)
	var b strings.Builder
	for y := -quiet; y < code.Size+quiet; y++ {
		for x := -quiet; x < code.Size+quiet; x++ {
			if x >= 0 && y >= 0 && x < code.Size && y < code.Size && code.Black(x, y) {
				b.WriteString(black)
			} else {
				b.WriteString(white)
			}
		}
		b.WriteString(reset + "\n")
	}
	_, err = io.WriteString(w, b.String())
	return err
}

// terminalPassword lê a senha sem eco. Recusa entrada que não seja um
// terminal, para a senha não acabar em histórico ou arquivo por engano.
func terminalPassword(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("a senha precisa ser digitada num terminal interativo")
	}
	_, _ = fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(fd)
	_, _ = fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("ler senha: %w", err)
	}
	return string(b), nil
}

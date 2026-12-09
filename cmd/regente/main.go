package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/GabrielPSMartins/regente/internal/audit"
	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/config"
	"github.com/GabrielPSMartins/regente/internal/platform/db"
	"github.com/GabrielPSMartins/regente/internal/platform/httpserver"
	"github.com/GabrielPSMartins/regente/internal/platform/keys"
	"github.com/GabrielPSMartins/regente/internal/platform/logging"
	"github.com/GabrielPSMartins/regente/migrations"
)

// Códigos de saída.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

const usage = `uso: regente <comando> [flags]

comandos:
  serve     sobe o Hub (HTTP em 127.0.0.1 por padrão)
  version   mostra a versão do binário
  help      mostra esta ajuda

"regente <comando> -h" mostra as flags do comando.
`

// env agrupa o que o processo recebe do mundo externo, para que run seja
// testável sem tocar no ambiente global.
type env struct {
	getenv         func(string) string
	stdout, stderr io.Writer
	ready          func(net.Addr) // opcional: avisado quando o HTTP está no ar
}

func main() {
	// Primeiro SIGINT/SIGTERM: encerramento gracioso. Depois que o contexto é
	// cancelado, stop() restaura o comportamento padrão, então um segundo
	// Ctrl+C encerra na hora.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop()
	}()
	code := run(ctx, os.Args[1:], env{getenv: os.Getenv, stdout: os.Stdout, stderr: os.Stderr})
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, e env) int {
	if len(args) == 0 {
		_, _ = io.WriteString(e.stderr, usage)
		return exitUsage
	}
	switch cmd, rest := args[0], args[1:]; cmd {
	case "serve":
		err := serve(ctx, rest, e)
		switch {
		case err == nil:
			return exitOK
		case errors.Is(err, flag.ErrHelp):
			return exitOK
		case errors.Is(err, errUsage):
			return exitUsage
		default:
			_, _ = fmt.Fprintln(e.stderr, "regente:", err)
			return exitError
		}
	case "version":
		_, _ = fmt.Fprintln(e.stdout, version())
		return exitOK
	case "help", "-h", "--help":
		_, _ = io.WriteString(e.stdout, usage)
		return exitOK
	default:
		_, _ = fmt.Fprintf(e.stderr, "regente: comando desconhecido %q\n\n%s", cmd, usage)
		return exitUsage
	}
}

var errUsage = errors.New("configuração inválida")

// auditVerifyInterval é o intervalo da verificação periódica da cadeia.
const auditVerifyInterval = 6 * time.Hour

func keyProvider(cfg config.Config) keys.Provider {
	if cfg.KeySource == config.KeySourceFile {
		return keys.FileProvider{Path: cfg.KeyFile}
	}
	return keys.DefaultKeyring()
}

// serve é o composition root do Hub: monta as dependências na ordem e as
// encerra na ordem inversa.
func serve(ctx context.Context, args []string, e env) error {
	cfg, err := config.Load(args, e.getenv, e.stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		_, _ = fmt.Fprintln(e.stderr, "regente: configuração inválida:\n"+err.Error())
		return errUsage
	}

	log := logging.New(e.stderr, cfg.LogLevel, cfg.LogFormat)
	log.InfoContext(ctx, "iniciando regente", "version", version(), "data_dir", cfg.DataDir, "addr", cfg.Addr)
	if cfg.AllowRemote {
		log.WarnContext(ctx, "bind fora do loopback habilitado: use apenas atrás do Tailscale", "allowed_hosts", cfg.AllowedHosts)
	}

	database, err := db.Open(ctx, db.Options{Path: cfg.DBPath(), Migrations: migrations.FS})
	if err != nil {
		return err
	}
	defer func() {
		if cerr := database.Close(); cerr != nil {
			log.Error("fechar banco", "err", cerr)
		}
	}()

	master, err := keys.Bootstrap(ctx, keyProvider(cfg), database)
	if err != nil {
		return err
	}
	auditKey, err := keys.Derive(master, keys.PurposeAuditHMAC)
	if err != nil {
		return err
	}
	clear(master) // a mestra só é necessária para derivar subchaves

	auditSvc := audit.NewService(audit.NewSQLiteStore(database), auditKey, log)
	if err := auditSvc.Record(ctx, auditlog.Entry{Actor: "system", Action: "system.start", Outcome: auditlog.Success,
		Details: map[string]string{"version": version(), "key_source": cfg.KeySource}}); err != nil {
		return err
	}
	defer func() {
		// Contexto próprio: o ctx principal já foi cancelado no encerramento.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := auditSvc.Record(sctx, auditlog.Entry{Actor: "system", Action: "system.stop", Outcome: auditlog.Success}); err != nil {
			log.Error("auditar encerramento", "err", err)
		}
	}()
	go auditSvc.RunVerifier(ctx, auditVerifyInterval)

	mux := http.NewServeMux()
	httpserver.RegisterHealth(mux, map[string]httpserver.Check{"db": database.Ping}, log)

	handler := httpserver.Chain(mux,
		httpserver.RequestID(),
		httpserver.Recover(log),
		httpserver.AccessLog(log),
		httpserver.SecurityHeaders(),
		httpserver.AllowedHosts(cfg.AllowedHosts, log),
	)
	return httpserver.Serve(ctx, httpserver.New(cfg.Addr, handler, log), httpserver.ShutdownTimeout, log, e.ready)
}

// version monta "módulo versão (commit[-dirty])" a partir do build info.
func version() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "regente (desconhecida)"
	}
	rev, dirty := "", ""
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "-dirty"
			}
		}
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if rev == "" {
		return "regente " + bi.Main.Version
	}
	return fmt.Sprintf("regente %s (%s%s)", bi.Main.Version, rev, dirty)
}

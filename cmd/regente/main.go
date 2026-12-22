package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	rtdebug "runtime/debug"
	"syscall"
	"time"

	"github.com/GabrielPSMartins/regente/internal/agents"
	"github.com/GabrielPSMartins/regente/internal/approvals"
	"github.com/GabrielPSMartins/regente/internal/audit"
	"github.com/GabrielPSMartins/regente/internal/auth"
	"github.com/GabrielPSMartins/regente/internal/budget"
	"github.com/GabrielPSMartins/regente/internal/conversations"
	"github.com/GabrielPSMartins/regente/internal/eventbus"
	"github.com/GabrielPSMartins/regente/internal/platform/auditlog"
	"github.com/GabrielPSMartins/regente/internal/platform/config"
	"github.com/GabrielPSMartins/regente/internal/platform/db"
	"github.com/GabrielPSMartins/regente/internal/platform/httpserver"
	"github.com/GabrielPSMartins/regente/internal/platform/keys"
	"github.com/GabrielPSMartins/regente/internal/platform/logging"
	"github.com/GabrielPSMartins/regente/internal/policy"
	"github.com/GabrielPSMartins/regente/internal/runtime"
	"github.com/GabrielPSMartins/regente/internal/runtime/claudecli"
	"github.com/GabrielPSMartins/regente/internal/runtime/fake"
	"github.com/GabrielPSMartins/regente/internal/vault"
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
  admin     administração local (admin create-user)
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
	stdin          io.Reader      // entrada do admin (código TOTP)
	readPassword   func(prompt string) (string, error)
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
	code := run(ctx, os.Args[1:], env{
		getenv: os.Getenv, stdout: os.Stdout, stderr: os.Stderr,
		stdin: os.Stdin, readPassword: terminalPassword,
	})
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
	case "admin":
		err := admin(ctx, rest, e)
		switch {
		case err == nil, errors.Is(err, flag.ErrHelp):
			return exitOK
		case errors.Is(err, errUsage):
			return exitUsage
		default:
			_, _ = fmt.Fprintln(e.stderr, "regente:", err)
			return exitError
		}
	case "mcp":
		switch err := mcpCommand(ctx, rest, e); {
		case err == nil:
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

// sessionSweepInterval é o intervalo da limpeza de sessões expiradas.
const sessionSweepInterval = 30 * time.Minute

// eventBufferSize é a fila por assinante do bus; quem enche é desconectado.
const eventBufferSize = 256

// runtimeShutdownTimeout limita a espera por execuções no encerramento.
const runtimeShutdownTimeout = 15 * time.Second

// currentUserID adapta auth.IdentityFrom ao formato que cofre e agentes
// esperam, sem que importem auth (ADR-001).
func currentUserID(ctx context.Context) (string, bool) {
	id, ok := auth.IdentityFrom(ctx)
	return id.ID, ok
}

// core são as dependências comuns a serve e admin.
type core struct {
	db          *db.DB
	audit       *audit.Service
	auth        *auth.Service
	vaultSealer *vault.Sealer
	log         *slog.Logger
}

// openCore abre o banco, valida a chave mestra e deriva as subchaves. A
// mestra é apagada da memória logo depois da derivação.
func openCore(ctx context.Context, cfg config.Config, log *slog.Logger) (*core, error) {
	database, err := db.Open(ctx, db.Options{Path: cfg.DBPath(), Migrations: migrations.FS})
	if err != nil {
		return nil, err
	}
	c := &core{db: database, log: log}
	if err := c.init(ctx, cfg); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func (c *core) init(ctx context.Context, cfg config.Config) error {
	master, err := keys.Bootstrap(ctx, keyProvider(cfg), c.db)
	if err != nil {
		return err
	}
	defer clear(master)
	sub := map[string][]byte{}
	for _, p := range []string{keys.PurposeAuditHMAC, keys.PurposeVaultAES, keys.PurposeTOTPAES} {
		if sub[p], err = keys.Derive(master, p); err != nil {
			return err
		}
	}
	if c.vaultSealer, err = vault.NewSealer(sub[keys.PurposeVaultAES]); err != nil {
		return err
	}
	totpSealer, err := vault.NewSealer(sub[keys.PurposeTOTPAES])
	if err != nil {
		return err
	}
	c.audit = audit.NewService(audit.NewSQLiteStore(c.db), sub[keys.PurposeAuditHMAC], c.log)
	authRepo := auth.NewSQLiteRepository(c.db)
	c.auth = auth.NewService(authRepo, authRepo, totpSealer, c.audit, c.log)
	return nil
}

func (c *core) close() {
	if err := c.db.Close(); err != nil {
		c.log.Error("fechar banco", "err", err)
	}
}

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

	c, err := openCore(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer c.close()

	if err := c.audit.Record(ctx, auditlog.Entry{Actor: "system", Action: "system.start", Outcome: auditlog.Success,
		Details: map[string]string{"version": version(), "key_source": cfg.KeySource}}); err != nil {
		return err
	}
	defer func() {
		// Contexto próprio: o ctx principal já foi cancelado no encerramento.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := c.audit.Record(sctx, auditlog.Entry{Actor: "system", Action: "system.stop", Outcome: auditlog.Success}); err != nil {
			log.Error("auditar encerramento", "err", err)
		}
	}()
	go c.audit.RunVerifier(ctx, auditVerifyInterval)
	go c.auth.RunJanitor(ctx, sessionSweepInterval)

	vaultSvc := vault.NewService(vault.NewSQLiteRepository(c.db), c.vaultSealer, c.audit)
	authHTTP := auth.NewHandler(c.auth, log)

	mux := http.NewServeMux()
	httpserver.RegisterHealth(mux, map[string]httpserver.Check{"db": c.db.Ping}, log)
	authHTTP.Register(mux)
	audit.NewHandler(c.audit, log).Register(mux, authHTTP.ProtectAdmin)
	vault.NewHandler(vaultSvc, currentUserID, log).Register(mux, authHTTP.Protect)
	agentRuns := &runsForAgents{}
	agentsSvc := agents.NewService(agents.NewSQLiteRepository(c.db), agentRuns, c.audit)
	agents.NewHandler(agentsSvc, currentUserID, log).Register(mux, authHTTP.Protect)

	policySvc := policy.NewService(policy.NewSQLiteRepository(c.db), agentsForPolicy{agentsSvc},
		policy.DirWorkspaces{Dir: cfg.WorkspacesDir()}, c.audit, log)
	policy.NewHandler(policySvc, currentUserID, log).Register(mux, authHTTP.Protect)

	approvalsSvc := approvals.NewService(approvals.NewSQLiteRepository(c.db), rulesForApprovals{policySvc},
		approvals.DefaultTTL, c.audit, log)
	if err := approvalsSvc.Recover(ctx); err != nil {
		return err
	}
	approvals.NewHandler(approvalsSvc, currentUserID, log).Register(mux, authHTTP.Protect)

	// Execução de agentes (ADR-014): só os agentes do RunnerUser rodam aqui.
	runner, err := localRunner(ctx, cfg, e, c.auth, log)
	if err != nil {
		return err
	}
	bus := eventbus.New[runtime.Event](eventBufferSize)
	defer bus.Close()
	usage := budget.NewService(budget.NewSQLiteRepository(c.db), agentsForBudget{agentsSvc}, c.audit, cfg.MaxWindowUsage, log)
	budget.NewHandler(usage, currentUserID, log).Register(mux, authHTTP.Protect)
	rt := runtime.NewService(runtime.Config{MaxConcurrentPerUser: cfg.MaxRuns, WorkspaceRoot: cfg.WorkspacesDir()},
		agentsForRuntime{agentsSvc}, runner, budgetForRuntime{usage},
		runtime.Permissions{Policy: policyForRuntime{policySvc}, Approver: approvalsForRuntime{approvalsSvc}}, bus, c.audit, log)
	agentRuns.rt = rt
	convs := conversations.NewService(conversations.NewSQLiteRepository(c.db), agentsForConversations{agentsSvc},
		runsForConversations{rt}, c.audit, log)
	if err := convs.Recover(ctx); err != nil {
		return err
	}
	defer func() {
		// Encerramento em ordem: cancela as execuções, espera gravarem a
		// resposta (parcial) e só então o banco fecha (defer anterior).
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runtimeShutdownTimeout)
		defer cancel()
		if err := rt.Close(sctx); err != nil {
			log.Error("encerrar execuções", "err", err)
		}
		if err := convs.Close(sctx); err != nil {
			log.Error("encerrar conversas", "err", err)
		}
	}()
	conversations.NewHandler(convs, currentUserID, authHTTP.StillValid, busStream{bus}, log).Register(mux, authHTTP.Protect)

	// CSRF, camada 1: recusa requisições cross-origin que mudam estado
	// (Sec-Fetch-Site/Origin). As camadas 2 e 3 são o cookie SameSite=Strict
	// e o X-CSRF-Token exigido por auth.Protect.
	csrf := http.NewCrossOriginProtection()

	handler := httpserver.Chain(mux,
		httpserver.RequestID(),
		httpserver.Recover(log),
		httpserver.AccessLog(log),
		httpserver.SecurityHeaders(),
		httpserver.AllowedHosts(cfg.AllowedHosts, log),
		csrf.Handler,
	)
	return httpserver.Serve(ctx, httpserver.New(cfg.Addr, handler, log), httpserver.ShutdownTimeout, log, e.ready)
}

// localRunner monta o runner desta máquina. Sem REGENTE_RUNNER_USER nada
// executa; o executor claude só é usado quando pedido explicitamente.
func localRunner(ctx context.Context, cfg config.Config, e env, users *auth.Service, log *slog.Logger) (runtime.LocalRunner, error) {
	if cfg.RunnerUser == "" {
		log.WarnContext(ctx, "nenhum runner configurado: agentes não serão executados", "env", config.EnvRunnerUser)
		return runtime.LocalRunner{}, nil
	}
	id, err := users.LookupUser(ctx, cfg.RunnerUser)
	if err != nil {
		return runtime.LocalRunner{}, fmt.Errorf("%s=%q: usuário não encontrado ou desativado", config.EnvRunnerUser, cfg.RunnerUser)
	}
	var ex runtime.AgentExecutor = fake.Executor{Delay: 30 * time.Millisecond, ChunkSize: 8}
	if cfg.Executor == config.ExecutorClaude {
		self, err := os.Executable()
		if err != nil {
			return runtime.LocalRunner{}, err
		}
		if ex, err = claudecli.New(claudecli.Options{Bin: cfg.ClaudeBin, SelfBin: self, Getenv: e.getenv, TmpDir: cfg.RuntimeTmpDir(), Log: log}); err != nil {
			return runtime.LocalRunner{}, err
		}
	}
	log.InfoContext(ctx, "runner local", "user", cfg.RunnerUser, "executor", ex.Name())
	return runtime.LocalRunner{UserID: id.ID, Executor: ex}, nil
}

// version monta "módulo versão (commit[-dirty])" a partir do build info.
func version() string {
	bi, ok := rtdebug.ReadBuildInfo()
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

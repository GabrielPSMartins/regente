// Package config carrega e valida a configuração do Regente a partir de
// variáveis de ambiente e flags (ADR-010). Precedência: flag > env > padrão.
// Não lê o ambiente global: quem chama passa args e getenv, o que mantém o
// pacote sem estado e testável.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"strings"
)

// Variáveis de ambiente reconhecidas.
const (
	EnvAddr        = "REGENTE_ADDR"
	EnvAllowRemote = "REGENTE_ALLOW_REMOTE"
	EnvDataDir     = "REGENTE_DATA_DIR"
	EnvLogLevel    = "REGENTE_LOG_LEVEL"
	EnvLogFormat   = "REGENTE_LOG_FORMAT"
	EnvHosts       = "REGENTE_ALLOWED_HOSTS"
	EnvKeySource   = "REGENTE_KEY_SOURCE"
	EnvKeyFile     = "REGENTE_KEY_FILE"
	EnvRunnerUser  = "REGENTE_RUNNER_USER"
	EnvExecutor    = "REGENTE_EXECUTOR"
	EnvClaudeBin   = "REGENTE_CLAUDE_BIN"
	EnvMaxRuns     = "REGENTE_MAX_RUNS_PER_USER"
	EnvMaxWindow   = "REGENTE_MAX_WINDOW_USAGE"
)

// Executores de agentes (ADR-014). O padrão é o fake: subir o servidor em
// desenvolvimento nunca consome assinatura sem pedir.
const (
	ExecutorFake   = "fake"
	ExecutorClaude = "claude"
)

// Origens da chave mestra (ADR-013). Sem fallback automático entre elas.
const (
	KeySourceKeyring = "keyring"
	KeySourceFile    = "file"
)

// Valores padrão.
const (
	DefaultAddr      = "127.0.0.1:8080"
	DefaultLogLevel  = "info"
	DefaultLogFormat = "json"
	DefaultMaxRuns   = 2
	DefaultMaxWindow = 90
	dbFileName       = "regente.db"
)

// Config é a configuração validada do processo.
type Config struct {
	Addr        string     // host:port do servidor HTTP
	AllowRemote bool       // permite bind fora do loopback (só atrás do Tailscale)
	DataDir     string     // diretório de dados (banco); caminho absoluto
	LogLevel    slog.Level // nível mínimo de log
	LogFormat   string     // "json" ou "text"
	// AllowedHosts são os valores aceitos no cabeçalho Host (sem porta).
	// Protege contra DNS rebinding: um site malicioso que resolva para
	// 127.0.0.1 não consegue falar com a API. Loopbacks sempre incluídos.
	AllowedHosts []string
	KeySource    string // "keyring" ou "file"
	KeyFile      string // caminho absoluto, usado quando KeySource == "file"
	// RunnerUser é o username cujos agentes esta máquina executa, com o
	// claude logado na conta dessa pessoa (ADR-014). Vazio: ninguém executa.
	RunnerUser string
	Executor   string // "fake" ou "claude"
	ClaudeBin  string // caminho do claude; vazio = procura no PATH
	MaxRuns    int    // execuções simultâneas por pessoa
	// MaxWindowUsage (0 a 1) é a utilização das janelas de 5 h e 7 dias da
	// assinatura a partir da qual novas execuções esperam (ADR-018).
	MaxWindowUsage float64
}

// WorkspacesDir é onde ficam os workspaces dos agentes (fora de repositórios).
func (c Config) WorkspacesDir() string { return filepath.Join(c.DataDir, "workspaces") }

// RuntimeTmpDir guarda arquivos temporários das execuções (instruções).
func (c Config) RuntimeTmpDir() string { return filepath.Join(c.DataDir, "tmp") }

// DBPath é o caminho do arquivo SQLite dentro de DataDir.
func (c Config) DBPath() string { return filepath.Join(c.DataDir, dbFileName) }

// Load lê env (via getenv) e flags (args, sem o nome do subcomando), aplica
// padrões e valida tudo. Erros de validação vêm juntos, um por chave.
// Mensagens de uso e de -h vão para out.
func Load(args []string, getenv func(string) string, out io.Writer) (Config, error) {
	raw := rawConfig{
		addr:        envOr(getenv, EnvAddr, DefaultAddr),
		allowRemote: envOr(getenv, EnvAllowRemote, "false"),
		dataDir:     envOr(getenv, EnvDataDir, defaultDataDir(getenv)),
		logLevel:    envOr(getenv, EnvLogLevel, DefaultLogLevel),
		logFormat:   envOr(getenv, EnvLogFormat, DefaultLogFormat),
		hosts:       envOr(getenv, EnvHosts, ""),
		keySource:   envOr(getenv, EnvKeySource, KeySourceKeyring),
		keyFile:     envOr(getenv, EnvKeyFile, defaultKeyFile(getenv)),
		runnerUser:  envOr(getenv, EnvRunnerUser, ""),
		executor:    envOr(getenv, EnvExecutor, ExecutorFake),
		claudeBin:   envOr(getenv, EnvClaudeBin, ""),
		maxRuns:     envOr(getenv, EnvMaxRuns, strconv.Itoa(DefaultMaxRuns)),
		maxWindow:   envOr(getenv, EnvMaxWindow, strconv.Itoa(DefaultMaxWindow)),
	}

	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&raw.addr, "addr", raw.addr, "endereço host:port do servidor HTTP ("+EnvAddr+")")
	fs.StringVar(&raw.allowRemote, "allow-remote", raw.allowRemote, "permite bind fora do loopback ("+EnvAllowRemote+")")
	fs.StringVar(&raw.dataDir, "data-dir", raw.dataDir, "diretório de dados ("+EnvDataDir+")")
	fs.StringVar(&raw.logLevel, "log-level", raw.logLevel, "debug|info|warn|error ("+EnvLogLevel+")")
	fs.StringVar(&raw.logFormat, "log-format", raw.logFormat, "json|text ("+EnvLogFormat+")")
	fs.StringVar(&raw.keySource, "key-source", raw.keySource, "origem da chave mestra: keyring|file ("+EnvKeySource+")")
	fs.StringVar(&raw.keyFile, "key-file", raw.keyFile, "arquivo da chave mestra quando key-source=file ("+EnvKeyFile+")")
	fs.StringVar(&raw.hosts, "allowed-hosts", raw.hosts, "hosts extras aceitos no cabeçalho Host, separados por vírgula ("+EnvHosts+")")
	fs.StringVar(&raw.runnerUser, "runner-user", raw.runnerUser, "username cujos agentes esta máquina executa ("+EnvRunnerUser+")")
	fs.StringVar(&raw.executor, "executor", raw.executor, "fake|claude: quem executa os agentes ("+EnvExecutor+")")
	fs.StringVar(&raw.claudeBin, "claude-bin", raw.claudeBin, "caminho absoluto do claude; vazio procura no PATH ("+EnvClaudeBin+")")
	fs.StringVar(&raw.maxRuns, "max-runs-per-user", raw.maxRuns, "execuções simultâneas por pessoa ("+EnvMaxRuns+")")
	fs.StringVar(&raw.maxWindow, "max-window-usage", raw.maxWindow, "% das janelas da assinatura a partir do qual novas execuções esperam ("+EnvMaxWindow+")")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("argumentos inesperados: %q", fs.Args())
	}
	return raw.validate()
}

type rawConfig struct {
	addr, allowRemote, dataDir, logLevel, logFormat, hosts, keySource, keyFile string
	runnerUser, executor, claudeBin, maxRuns, maxWindow                        string
}

func (r rawConfig) validate() (Config, error) {
	var (
		c    Config
		errs []error
	)

	allow, err := strconv.ParseBool(r.allowRemote)
	if err != nil {
		errs = append(errs, fmt.Errorf("%s: esperado true ou false", EnvAllowRemote))
	}
	c.AllowRemote = allow

	if err := validateAddr(r.addr, allow); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", EnvAddr, err))
	}
	c.Addr = r.addr

	switch {
	case r.dataDir == "":
		errs = append(errs, fmt.Errorf("%s: obrigatório (defina-o ou defina HOME)", EnvDataDir))
	case !filepath.IsAbs(r.dataDir):
		errs = append(errs, fmt.Errorf("%s: precisa ser um caminho absoluto", EnvDataDir))
	}
	c.DataDir = filepath.Clean(r.dataDir)

	if err := c.LogLevel.UnmarshalText([]byte(r.logLevel)); err != nil {
		errs = append(errs, fmt.Errorf("%s: esperado debug, info, warn ou error", EnvLogLevel))
	}

	switch r.logFormat {
	case "json", "text":
		c.LogFormat = r.logFormat
	default:
		errs = append(errs, fmt.Errorf("%s: esperado json ou text", EnvLogFormat))
	}

	c.KeySource = r.keySource
	c.KeyFile = filepath.Clean(r.keyFile)
	switch r.keySource {
	case KeySourceKeyring:
	case KeySourceFile:
		switch {
		case r.keyFile == "" || !filepath.IsAbs(r.keyFile):
			errs = append(errs, fmt.Errorf("%s: precisa ser um caminho absoluto", EnvKeyFile))
		case isWithin(c.KeyFile, c.DataDir):
			errs = append(errs, fmt.Errorf("%s: não pode ficar dentro de %s (um backup dos dados levaria a chave junto)", EnvKeyFile, EnvDataDir))
		}
	default:
		errs = append(errs, fmt.Errorf("%s: esperado keyring ou file", EnvKeySource))
	}

	c.RunnerUser = strings.ToLower(r.runnerUser)
	switch r.executor {
	case ExecutorFake, ExecutorClaude:
		c.Executor = r.executor
	default:
		errs = append(errs, fmt.Errorf("%s: esperado fake ou claude", EnvExecutor))
	}
	if r.claudeBin != "" && !filepath.IsAbs(r.claudeBin) {
		errs = append(errs, fmt.Errorf("%s: precisa ser um caminho absoluto", EnvClaudeBin))
	}
	c.ClaudeBin = r.claudeBin
	n, err := strconv.Atoi(r.maxRuns)
	if err != nil || n < 1 || n > 10 {
		errs = append(errs, fmt.Errorf("%s: esperado um número de 1 a 10", EnvMaxRuns))
	}
	c.MaxRuns = n
	pct, err := strconv.Atoi(r.maxWindow)
	if err != nil || pct < 1 || pct > 100 {
		errs = append(errs, fmt.Errorf("%s: esperado um percentual de 1 a 100", EnvMaxWindow))
	}
	c.MaxWindowUsage = float64(pct) / 100

	hosts, err := allowedHosts(r.addr, r.hosts)
	if err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", EnvHosts, err))
	}
	c.AllowedHosts = hosts

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return c, nil
}

// validateAddr exige host:port válido e, sem allowRemote, um host de loopback.
func validateAddr(addr string, allowRemote bool) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return errors.New("formato esperado host:port")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("porta precisa estar entre 1 e 65535")
	}
	if allowRemote || isLoopback(host) {
		return nil
	}
	return fmt.Errorf("host %q não é loopback; para expor fora da máquina defina %s=true (só atrás do Tailscale)", host, EnvAllowRemote)
}

// allowedHosts monta a allowlist do cabeçalho Host: loopbacks, o host do
// endereço de bind (se não for curinga) e os extras informados.
func allowedHosts(addr, extra string) ([]string, error) {
	hosts := []string{"localhost", "127.0.0.1", "::1"}
	if h, _, err := net.SplitHostPort(addr); err == nil && h != "" && h != "0.0.0.0" && h != "::" {
		hosts = append(hosts, h)
	}
	for _, h := range strings.Split(extra, ",") {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		if strings.ContainsAny(h, " /:@*") && net.ParseIP(h) == nil {
			return nil, fmt.Errorf("host inválido %q (sem porta, esquema ou curinga)", h)
		}
		hosts = append(hosts, h)
	}
	seen := map[string]bool{}
	out := hosts[:0]
	for _, h := range hosts {
		h = strings.ToLower(h)
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out, nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func envOr(getenv func(string) string, key, def string) string {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		return v
	}
	return def
}

// defaultKeyFile: $XDG_CONFIG_HOME/regente/master.key ou $HOME/.config/regente/master.key.
func defaultKeyFile(getenv func(string) string) string {
	if x := getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "regente", "master.key")
	}
	if h := getenv("HOME"); filepath.IsAbs(h) {
		return filepath.Join(h, ".config", "regente", "master.key")
	}
	return ""
}

// isWithin informa se path está dentro de dir (ou é o próprio dir).
func isWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// defaultDataDir segue a XDG Base Directory: $XDG_DATA_HOME/regente ou
// $HOME/.local/share/regente. Vazio se nenhum dos dois existir.
func defaultDataDir(getenv func(string) string) string {
	if x := getenv("XDG_DATA_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "regente")
	}
	if h := getenv("HOME"); filepath.IsAbs(h) {
		return filepath.Join(h, ".local", "share", "regente")
	}
	return ""
}

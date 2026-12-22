package config

import (
	"errors"
	"flag"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
)

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(nil, envFrom(map[string]string{"HOME": "/home/x"}), io.Discard)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Config{Addr: DefaultAddr, DataDir: "/home/x/.local/share/regente", LogLevel: slog.LevelInfo, LogFormat: "json",
		AllowedHosts: []string{"localhost", "127.0.0.1", "::1"},
		KeySource:    KeySourceKeyring, KeyFile: "/home/x/.config/regente/master.key",
		Executor: ExecutorFake, MaxRuns: DefaultMaxRuns, MaxWindowUsage: 0.9}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("got %+v, want %+v", c, want)
	}
	if c.DBPath() != "/home/x/.local/share/regente/regente.db" {
		t.Fatalf("DBPath = %q", c.DBPath())
	}
}

func TestLoadPrecedence(t *testing.T) {
	env := envFrom(map[string]string{
		"HOME":          "/home/x",
		"XDG_DATA_HOME": "/xdg",
		EnvAddr:         "127.0.0.1:9000",
		EnvLogLevel:     "debug",
	})
	t.Run("env sobre padrão", func(t *testing.T) {
		c, err := Load(nil, env, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if c.Addr != "127.0.0.1:9000" || c.LogLevel != slog.LevelDebug || c.DataDir != "/xdg/regente" {
			t.Fatalf("got %+v", c)
		}
	})
	t.Run("flag sobre env", func(t *testing.T) {
		c, err := Load([]string{"-addr", "[::1]:7000", "-log-format", "text"}, env, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if c.Addr != "[::1]:7000" || c.LogFormat != "text" {
			t.Fatalf("got %+v", c)
		}
	})
}

func TestLoadValidation(t *testing.T) {
	base := map[string]string{"HOME": "/home/x"}
	tests := []struct {
		name    string
		env     map[string]string
		args    []string
		wantErr string // trecho esperado; vazio = sem erro
	}{
		{name: "loopback ipv4", args: []string{"-addr", "127.0.0.1:1"}},
		{name: "localhost", args: []string{"-addr", "localhost:8080"}},
		{name: "todas as interfaces sem allow", args: []string{"-addr", ":8080"}, wantErr: "não é loopback"},
		{name: "ip de rede sem allow", args: []string{"-addr", "100.64.0.1:8080"}, wantErr: "não é loopback"},
		{name: "ip de rede com allow", args: []string{"-addr", "100.64.0.1:8080", "-allow-remote", "true"}},
		{name: "allow inválido", env: map[string]string{EnvAllowRemote: "talvez"}, wantErr: "esperado true ou false"},
		{name: "sem porta", args: []string{"-addr", "127.0.0.1"}, wantErr: "host:port"},
		{name: "porta fora do intervalo", args: []string{"-addr", "127.0.0.1:70000"}, wantErr: "porta"},
		{name: "data dir relativo", args: []string{"-data-dir", "dados"}, wantErr: "absoluto"},
		{name: "nível inválido", args: []string{"-log-level", "verbose"}, wantErr: EnvLogLevel},
		{name: "formato inválido", args: []string{"-log-format", "xml"}, wantErr: EnvLogFormat},
		{name: "argumento solto", args: []string{"extra"}, wantErr: "inesperados"},
		{name: "host extra válido", args: []string{"-allowed-hosts", "regente.tailnet.ts.net, 100.64.0.1"}},
		{name: "host com porta", args: []string{"-allowed-hosts", "exemplo.com:80"}, wantErr: EnvHosts},
		{name: "chave em arquivo", args: []string{"-key-source", "file", "-key-file", "/etc/regente/master.key"}},
		{name: "origem de chave inválida", args: []string{"-key-source", "vault"}, wantErr: EnvKeySource},
		{name: "chave relativa", args: []string{"-key-source", "file", "-key-file", "master.key"}, wantErr: EnvKeyFile},
		{name: "chave dentro dos dados", args: []string{"-key-source", "file", "-data-dir", "/d", "-key-file", "/d/sub/master.key"}, wantErr: "não pode ficar dentro"},
		{name: "chave ao lado dos dados", args: []string{"-key-source", "file", "-data-dir", "/d", "-key-file", "/dados/master.key"}},
		{name: "host curinga", args: []string{"-allowed-hosts", "*.exemplo.com"}, wantErr: EnvHosts},
		{name: "executor claude", args: []string{"-executor", "claude", "-runner-user", "gabriel"}},
		{name: "executor inválido", env: map[string]string{EnvExecutor: "api"}, wantErr: EnvExecutor},
		{name: "claude relativo", args: []string{"-claude-bin", "claude"}, wantErr: EnvClaudeBin},
		{name: "max runs zero", args: []string{"-max-runs-per-user", "0"}, wantErr: EnvMaxRuns},
		{name: "janela válida", env: map[string]string{EnvMaxWindow: "100"}},
		{name: "janela zero", args: []string{"-max-window-usage", "0"}, wantErr: EnvMaxWindow},
		{name: "janela acima de 100", env: map[string]string{EnvMaxWindow: "101"}, wantErr: EnvMaxWindow},
		{name: "max runs texto", env: map[string]string{EnvMaxRuns: "muitas"}, wantErr: EnvMaxRuns},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := map[string]string{}
			for k, v := range base {
				env[k] = v
			}
			for k, v := range tt.env {
				env[k] = v
			}
			_, err := Load(tt.args, envFrom(env), io.Discard)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("erro inesperado: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("erro = %v, queria conter %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadReportsAllErrors(t *testing.T) {
	_, err := Load([]string{"-addr", "x", "-log-format", "xml"}, envFrom(map[string]string{}), io.Discard)
	if err == nil {
		t.Fatal("esperava erro")
	}
	for _, want := range []string{EnvAddr, EnvLogFormat, EnvDataDir} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("erro não menciona %s: %v", want, err)
		}
	}
}

func TestLoadHelp(t *testing.T) {
	var out strings.Builder
	_, err := Load([]string{"-h"}, envFrom(nil), &out)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("err = %v, queria flag.ErrHelp", err)
	}
	if !strings.Contains(out.String(), "-data-dir") {
		t.Fatalf("help sem flags: %q", out.String())
	}
}

func TestAllowedHosts(t *testing.T) {
	c, err := Load([]string{"-addr", "100.64.0.1:8080", "-allow-remote", "true", "-allowed-hosts", "Regente.ts.net,localhost"},
		envFrom(map[string]string{"HOME": "/h"}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"localhost", "127.0.0.1", "::1", "100.64.0.1", "regente.ts.net"}
	if !reflect.DeepEqual(c.AllowedHosts, want) {
		t.Fatalf("AllowedHosts = %v, queria %v", c.AllowedHosts, want)
	}
}

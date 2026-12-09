package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer: o servidor escreve log em outra goroutine.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func testEnv(vars map[string]string) (env, *syncBuffer, *syncBuffer) {
	out, errb := &syncBuffer{}, &syncBuffer{}
	return env{getenv: func(k string) string { return vars[k] }, stdout: out, stderr: errb}, out, errb
}

func TestRunCommands(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		args []string
		code int
		out  string
	}{
		{nil, exitUsage, "uso:"},
		{[]string{"help"}, exitOK, "comandos:"},
		{[]string{"version"}, exitOK, "regente"},
		{[]string{"desconhecido"}, exitUsage, "comando desconhecido"},
		{[]string{"serve", "-h"}, exitOK, "-data-dir"},
		{[]string{"serve", "-addr", "0.0.0.0:80"}, exitUsage, "não é loopback"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			e, out, errb := testEnv(map[string]string{"HOME": t.TempDir()})
			if code := run(ctx, tt.args, e); code != tt.code {
				t.Fatalf("código %d, queria %d; stderr=%s", code, tt.code, errb)
			}
			if !strings.Contains(out.String()+errb.String(), tt.out) {
				t.Fatalf("saída sem %q: stdout=%s stderr=%s", tt.out, out, errb)
			}
		})
	}
}

// TestServeEndToEnd sobe o binário de verdade (em processo), consulta os
// health checks e simula um SIGTERM.
func TestServeEndToEnd(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "dados")
	keyFile := filepath.Join(t.TempDir(), "cfg", "master.key")
	vars := map[string]string{"REGENTE_DATA_DIR": dataDir, "REGENTE_ADDR": freeAddr(t),
		"REGENTE_KEY_SOURCE": "file", "REGENTE_KEY_FILE": keyFile}
	e, _, errb := testEnv(vars)
	addrc := make(chan net.Addr, 1)
	e.ready = func(a net.Addr) { addrc <- a }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"serve"}, e) }()

	var addr net.Addr
	select {
	case addr = <-addrc:
	case code := <-done:
		t.Fatalf("serve saiu cedo (código %d): %s", code, errb)
	case <-time.After(10 * time.Second):
		t.Fatal("serve não subiu a tempo")
	}

	for _, path := range []string{"/healthz", "/readyz"} {
		body, code := get(t, "http://"+addr.String()+path)
		if code != http.StatusOK || !strings.Contains(body, `"ok"`) {
			t.Fatalf("%s: %d %s", path, code, body)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "regente.db")); err != nil {
		t.Fatalf("banco não criado: %v", err)
	}

	cancel() // como SIGTERM
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("encerramento com código %d: %s", code, errb)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("serve não encerrou")
	}
	for _, want := range []string{"iniciando regente", "servidor HTTP encerrado", "cadeia de auditoria verificada"} {
		if !strings.Contains(errb.String(), want) {
			t.Errorf("log sem %q", want)
		}
	}
	if _, err := os.Stat(keyFile); err != nil {
		t.Fatalf("chave mestra não criada: %v", err)
	}

	// Trocar a chave deve impedir o boot (impressão digital não confere).
	if err := os.Remove(keyFile); err != nil {
		t.Fatal(err)
	}
	e2, _, errb2 := testEnv(vars)
	if code := run(context.Background(), []string{"serve"}, e2); code != exitError || !strings.Contains(errb2.String(), "restaure o backup") {
		t.Fatalf("boot sem a chave original deveria falhar: código %d, %s", code, errb2)
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func get(t *testing.T, url string) (string, int) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), resp.StatusCode
}

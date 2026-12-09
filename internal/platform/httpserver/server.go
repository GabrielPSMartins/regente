// Package httpserver contém o servidor HTTP do Hub: timeouts explícitos,
// middlewares de segurança e observabilidade, health checks e encerramento
// gracioso. Não conhece módulos de negócio: recebe um http.Handler pronto.
package httpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// Timeouts do servidor. WriteTimeout fica de fora (0) porque streaming via
// WebSocket/SSE é de longa duração; handlers comuns usam TimeoutHandler ou
// http.ResponseController para limitar a escrita.
const (
	ReadHeaderTimeout = 5 * time.Second
	ReadTimeout       = 30 * time.Second
	IdleTimeout       = 120 * time.Second
	MaxHeaderBytes    = 64 << 10
	ShutdownTimeout   = 15 * time.Second
)

// New cria o *http.Server com timeouts explícitos e o log de erros internos
// do net/http direcionado ao slog.
func New(addr string, h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: ReadHeaderTimeout,
		ReadTimeout:       ReadTimeout,
		IdleTimeout:       IdleTimeout,
		MaxHeaderBytes:    MaxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// Serve escuta em srv.Addr e atende até ctx ser cancelado; então para de
// aceitar conexões e espera as requisições em andamento por até
// shutdownTimeout. ready, se não for nil, recebe o endereço efetivo assim que
// o listener estiver aberto (útil com porta 0 em testes).
func Serve(ctx context.Context, srv *http.Server, shutdownTimeout time.Duration, log *slog.Logger, ready func(net.Addr)) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("escutar em %s: %w", srv.Addr, err)
	}
	log.InfoContext(ctx, "servidor HTTP no ar", "addr", ln.Addr().String())
	if ready != nil {
		ready(ln.Addr())
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc: // falhou antes de pedirem para parar
		return fmt.Errorf("servidor HTTP: %w", err)
	case <-ctx.Done():
	}

	log.Info("encerrando servidor HTTP", "timeout", shutdownTimeout.String())
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return fmt.Errorf("encerrar servidor HTTP: %w", err)
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("servidor HTTP: %w", err)
	}
	log.Info("servidor HTTP encerrado")
	return nil
}

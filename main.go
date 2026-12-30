// An HTTP service for the bnidp platform.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// A client has this long to send its headers, and this long to send a whole request.
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 15 * time.Second
	// Longer than the hour after which the gateway closes an idle connection. Whoever closes first can do so
	// just when the other sends a request, which then fails.
	idleTimeout = 65 * time.Minute
	// For an answer after its handler is done.
	writeGrace = 5 * time.Second
)

func main() {
	slog.SetDefault(newLogger(os.Stdout, slog.LevelInfo))
	if err := run(os.Args[1:]); err != nil {
		slog.Error("stopped", "error", err.Error())
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unknown arguments %q", args)
	}
	cfg, err := readConfig(os.LookupEnv)
	if err != nil {
		return fmt.Errorf("read the configuration: %w", err)
	}
	slog.SetDefault(newLogger(os.Stdout, cfg.logLevel))
	if err := limitMemory(); err != nil {
		return fmt.Errorf("limit the memory: %w", err)
	}
	defer startTraces(context.Background())()
	stop, forget := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer forget()

	var ready atomic.Bool
	ready.Store(true)
	m := newMetrics()
	return serve(stop, cfg, &ready, newHandler(&ready, m, cfg.requestTimeout), m.handler())
}

// serve returns after the context has ended and every open request is answered.
func serve(stop context.Context, cfg config, ready *atomic.Bool, app, metrics http.Handler) error {
	appServer := newServer(app, cfg.requestTimeout)
	metricsServer := newServer(metrics, cfg.requestTimeout)
	appListener, err := listen(cfg.port)
	if err != nil {
		return err
	}
	metricsListener, err := listen(cfg.metricsPort)
	if err != nil {
		return err
	}
	failed := make(chan error, 2)
	go func() { failed <- fmt.Errorf("serve: %w", appServer.Serve(appListener)) }()
	go func() { failed <- fmt.Errorf("serve metrics: %w", metricsServer.Serve(metricsListener)) }()

	select {
	case err := <-failed:
		return err
	case <-stop.Done():
	}
	slog.Info("shutting down: not ready, draining")
	ready.Store(false)
	select {
	case err := <-failed:
		return err
	case <-time.After(cfg.shutdownDelay):
	}
	// The metrics listener stops with the process: scrapes need no draining.
	overdue, cancel := context.WithTimeout(context.Background(), cfg.requestTimeout)
	defer cancel()
	if err := appServer.Shutdown(overdue); err != nil {
		return errors.Join(fmt.Errorf("requests were still open %s after the drain began: %w", cfg.requestTimeout, err), appServer.Close())
	}
	slog.Info("stopped")
	return nil
}

func newServer(handler http.Handler, requestTimeout time.Duration) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      readTimeout + requestTimeout + writeGrace,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    64 << 10,
	}
}

func listen(port uint16) (net.Listener, error) {
	listener, err := net.Listen("tcp", ":"+strconv.Itoa(int(port))) //nolint:gosec // the kubelet and the gateway come from outside the pod
	if err != nil {
		return nil, fmt.Errorf("listen on port %d: %w", port, err)
	}
	slog.Info("listening", "address", listener.Addr().String())
	return listener, nil
}

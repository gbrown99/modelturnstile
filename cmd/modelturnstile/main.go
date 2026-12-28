// Command modelturnstile puts access checks and limits in front of an Ollama server.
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
	"syscall"

	"modelturnstile/internal/config"
	"modelturnstile/internal/ollama"
	"modelturnstile/internal/server"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// From then on Ctrl+C is back to normal, so pressing it a second time stops at once.
	context.AfterFunc(ctx, stop)

	if err := run(ctx, logger); err != nil {
		logger.Error("stopped", "error", err)
		os.Exit(1)
	}
	logger.Info("stopped")
}

func run(ctx context.Context, logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	listener, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return err
	}
	logger.Info("listening", "address", listener.Addr().String(), "ollama", cfg.OllamaBaseURL)
	if cfg.BearerToken == "" {
		logger.Warn("no MODELTURNSTILE_BEARER_TOKEN is set, so allowed addresses are the only check")
	}
	return serve(ctx, cfg, listener, logger)
}

// serve answers requests until ctx ends, then gives the current one time to finish.
func serve(ctx context.Context, cfg config.Config, listener net.Listener, logger *slog.Logger) error {
	client := ollama.New(cfg.OllamaBaseURL, cfg.OllamaTimeout, cfg.MaxResponseBytes)
	httpServer := server.New(cfg, client, logger).HTTPServer()

	failed := make(chan error, 1)
	go func() { failed <- httpServer.Serve(listener) }()

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	// Serve returns as soon as Shutdown starts, so waiting for Shutdown itself is
	// what keeps the process alive until the last answer has been sent.
	logger.Info("shutting down", "wait_up_to", cfg.ShutdownTimeout)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		return errors.Join(fmt.Errorf("a request was cut off: %w", err), httpServer.Close())
	}
	if err := <-failed; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

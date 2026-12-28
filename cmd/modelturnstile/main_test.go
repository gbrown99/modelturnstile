package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"modelturnstile/internal/config"
)

// startServer runs serve against an Ollama stand-in that answers once release is closed.
func startServer(t *testing.T, shutdownTimeout time.Duration) (url string, started, release chan struct{}, stop context.CancelFunc, stopped chan error) {
	t.Helper()
	started, release = make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-release:
			_, _ = io.WriteString(w, `{"response":"finished"}`)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(upstream.Close)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		OllamaBaseURL:    upstream.URL,
		AllowedClients:   []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
		MaxRequestBytes:  1024,
		MaxResponseBytes: 1024,
		OllamaTimeout:    10 * time.Second,
		ShutdownTimeout:  shutdownTimeout,
	}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	stopped = make(chan error, 1)
	go func() {
		stopped <- serve(ctx, cfg, listener, slog.New(slog.DiscardHandler))
	}()
	return "http://" + listener.Addr().String(), started, release, stop, stopped
}

func generate(url string) (string, error) {
	resp, err := http.Post(url+"/api/generate", "application/json", strings.NewReader(`{"model":"m"}`))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

func TestShutdownWaitsForTheCurrentAnswer(t *testing.T) {
	url, started, release, stop, stopped := startServer(t, 5*time.Second)
	answer := make(chan string, 1)
	go func() {
		body, err := generate(url)
		if err != nil {
			body = err.Error()
		}
		answer <- body
	}()
	<-started

	stop()
	select {
	case err := <-stopped:
		t.Fatalf("stopped before the answer was sent: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)

	if got := <-answer; got != `{"response":"finished"}` {
		t.Errorf("the caller got %q", got)
	}
	if err := <-stopped; err != nil {
		t.Errorf("expected a clean stop, got %v", err)
	}
}

func TestShutdownGivesUpAfterTheTimeout(t *testing.T) {
	url, started, _, stop, stopped := startServer(t, 50*time.Millisecond)
	go func() { _, _ = generate(url) }()
	<-started

	stop()

	select {
	case err := <-stopped:
		if err == nil || !strings.Contains(err.Error(), "cut off") {
			t.Errorf("expected an error about the cut-off request, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server never stopped")
	}
}

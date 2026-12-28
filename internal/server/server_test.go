package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"modelturnstile/internal/config"
	"modelturnstile/internal/ollama"
)

// newServer puts a Server in front of an Ollama stand-in.
func newServer(t *testing.T, upstream http.HandlerFunc, change func(*config.Config)) (*Server, *bytes.Buffer) {
	t.Helper()
	fake := httptest.NewServer(upstream)
	t.Cleanup(fake.Close)
	cfg := config.Config{
		OllamaBaseURL:    fake.URL,
		AllowedClients:   []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
		MaxRequestBytes:  1024,
		MaxResponseBytes: 1024,
		OllamaTimeout:    2 * time.Second,
	}
	if change != nil {
		change(&cfg)
	}
	logs := &bytes.Buffer{}
	client := ollama.New(cfg.OllamaBaseURL, cfg.OllamaTimeout, cfg.MaxResponseBytes)
	return New(cfg, client, slog.New(slog.NewTextHandler(logs, nil))), logs
}

func request(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	return req
}

func send(s *Server, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int, text string) {
	t.Helper()
	if rec.Code != status || !strings.Contains(rec.Body.String(), text) {
		t.Errorf("expected %d with %q, got %d: %s", status, text, rec.Code, rec.Body)
	}
}

func answer(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}
}

func neverCalled(t *testing.T) http.HandlerFunc {
	return func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("%s reached Ollama", r.URL.Path)
	}
}

func TestGenerateTurnsStreamingOffAndKeepsEverythingElse(t *testing.T) {
	var got map[string]any
	s, _ := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		answer(`{"response":"DRAFTGATE_OK","done":true}`)(w, r)
	}, nil)

	rec := send(s, request("POST", "/api/generate",
		`{"model":"qwen","prompt":"hi","stream":true,"format":"json","options":{"num_ctx":16384}}`))

	expect(t, rec, http.StatusOK, "DRAFTGATE_OK")
	want := map[string]any{
		"model": "qwen", "prompt": "hi", "stream": false, "format": "json",
		"options": map[string]any{"num_ctx": 16384.0},
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Errorf("Ollama got %s, want %s", gotJSON, wantJSON)
	}
}

func TestOnlyAllowedAddressesGetIn(t *testing.T) {
	s, _ := newServer(t, neverCalled(t), nil)
	for _, addr := range []string{"192.0.2.55:1234", "[2001:db8::1]:1234", "not an address"} {
		req := request("GET", "/api/tags", "")
		req.RemoteAddr = addr
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		expect(t, send(s, req), http.StatusForbidden, "address is not allowed")
	}
}

func TestIPv4AddressesWorkOnIPv6Sockets(t *testing.T) {
	s, _ := newServer(t, answer(`{}`), nil)
	req := request("GET", "/healthz", "")
	req.RemoteAddr = "[::ffff:127.0.0.1]:1234"

	expect(t, send(s, req), http.StatusOK, "ok")
}

func TestTheTokenIsNeededOnceItIsSet(t *testing.T) {
	s, _ := newServer(t, answer(`{"models":[]}`), func(cfg *config.Config) { cfg.BearerToken = "secret" })

	for header, status := range map[string]int{
		"":               http.StatusUnauthorized,
		"Bearer wrong":   http.StatusUnauthorized,
		"Bearer secret2": http.StatusUnauthorized,
		"Bearer secret":  http.StatusOK,
	} {
		req := request("GET", "/api/tags", "")
		req.Header.Set("Authorization", header)
		if rec := send(s, req); rec.Code != status {
			t.Errorf("%q: expected %d, got %d", header, status, rec.Code)
		}
	}
}

func TestOnlyAllowedModelsAreListedAndUsed(t *testing.T) {
	s, _ := newServer(t,
		answer(`{"models":[{"name":"allowed:latest","size":5},{"name":"other:latest"}]}`),
		func(cfg *config.Config) { cfg.AllowedModels = map[string]struct{}{"allowed:latest": {}} })

	list := send(s, request("GET", "/api/tags", ""))
	expect(t, list, http.StatusOK, `{"models":[{"name":"allowed:latest","size":5}]}`)
	expect(t, send(s, request("POST", "/api/generate", `{"model":"allowed:latest"}`)), http.StatusOK, "")
	expect(t, send(s, request("POST", "/api/generate", `{"model":"other:latest"}`)), http.StatusForbidden, "not allowed")
}

func TestBadRequestsNeverReachOllama(t *testing.T) {
	s, _ := newServer(t, neverCalled(t), nil)

	for body, text := range map[string]string{
		`not json`:                    "must be a JSON object",
		`["a list"]`:                  "must be a JSON object",
		`{"prompt":"hi"}`:             "must name a model",
		`{"model":""}`:                "must name a model",
		`{"model":{"name":"nested"}}`: "must name a model",
	} {
		expect(t, send(s, request("POST", "/api/generate", body)), http.StatusBadRequest, text)
	}
	large := `{"model":"m","prompt":"` + strings.Repeat("x", 1024) + `"}`
	expect(t, send(s, request("POST", "/api/generate", large)), http.StatusRequestEntityTooLarge, "too large")
}

func TestTheRestOfOllamasAPICannotBeReached(t *testing.T) {
	s, _ := newServer(t, neverCalled(t), nil)

	for path, method := range map[string]string{
		"/api/delete": "DELETE",
		"/api/pull":   "POST",
		"/api/chat":   "POST",
		"/api/tags":   "DELETE",
		"/":           "GET",
	} {
		rec := send(s, request(method, path, `{"model":"m"}`))
		expect(t, rec, http.StatusNotFound, `{"error":"there is nothing at this address"}`)
	}
}

func TestOneRequestAtATime(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	s, _ := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
		answer(`{"response":"done"}`)(w, r)
	}, nil)
	first := make(chan *httptest.ResponseRecorder)
	go func() { first <- send(s, request("POST", "/api/generate", `{"model":"m"}`)) }()
	<-started

	expect(t, send(s, request("POST", "/api/generate", `{"model":"m"}`)), http.StatusTooManyRequests, "busy")

	release <- struct{}{}
	expect(t, <-first, http.StatusOK, "done")
	go func() { <-started; release <- struct{}{} }()
	expect(t, send(s, request("POST", "/api/generate", `{"model":"m"}`)), http.StatusOK, "done")
}

func TestASlowUploadDoesNotHoldUpTheModel(t *testing.T) {
	s, _ := newServer(t, answer(`{"response":"done"}`), nil)
	reader, writer := io.Pipe()
	slow := httptest.NewRequest("POST", "/api/generate", reader)
	slow.RemoteAddr = "127.0.0.1:1111"
	finished := make(chan *httptest.ResponseRecorder)
	go func() { finished <- send(s, slow) }()
	_, _ = io.WriteString(writer, `{"model":`) // returns once the server has read this much

	expect(t, send(s, request("POST", "/api/generate", `{"model":"m"}`)), http.StatusOK, "done")

	_, _ = io.WriteString(writer, `"m"}`)
	_ = writer.Close()
	expect(t, <-finished, http.StatusOK, "done")
}

func TestHangingUpStopsTheModel(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	s, _ := newServer(t, func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}, nil)
	ctx, hangUp := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		send(s, request("POST", "/api/generate", `{"model":"m"}`).WithContext(ctx))
		close(done)
	}()
	<-started

	hangUp()

	<-done
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("Ollama kept working")
	}
}

func TestWhenOllamaIsDown(t *testing.T) {
	s, logs := newServer(t, answer(`{}`), func(cfg *config.Config) { cfg.OllamaBaseURL = "http://127.0.0.1:1" })

	expect(t, send(s, request("GET", "/healthz", "")), http.StatusOK, "ok")
	expect(t, send(s, request("GET", "/readyz", "")), http.StatusServiceUnavailable, "not answering")
	expect(t, send(s, request("GET", "/api/tags", "")), http.StatusBadGateway, "not answering")
	expect(t, send(s, request("POST", "/api/generate", `{"model":"m"}`)), http.StatusBadGateway, "Ollama failed")
	if !strings.Contains(logs.String(), "generation failed") {
		t.Errorf("the failure was not logged: %s", logs)
	}
}

func TestReadyWhenOllamaAnswers(t *testing.T) {
	s, _ := newServer(t, answer(`{"models":[]}`), nil)

	expect(t, send(s, request("GET", "/readyz", "")), http.StatusOK, "ready")
}

func TestOllamasOwnErrorsArePassedOn(t *testing.T) {
	s, _ := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"model not found"}`)
	}, nil)

	expect(t, send(s, request("POST", "/api/generate", `{"model":"m"}`)), http.StatusNotFound, "model not found")
}

func TestPromptsAreNotLogged(t *testing.T) {
	s, logs := newServer(t, answer(`{"response":"private answer"}`), nil)

	send(s, request("POST", "/api/generate", `{"model":"m","prompt":"private question"}`))

	if !strings.Contains(logs.String(), "path=/api/generate status=200") {
		t.Errorf("the request was not logged: %s", logs)
	}
	if strings.Contains(logs.String(), "private") {
		t.Errorf("the log has the prompt or the answer in it: %s", logs)
	}
}

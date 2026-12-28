package ollama

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGenerateSendsThePayloadToOllama(t *testing.T) {
	const payload = `{"model":"test","prompt":"hi","stream":false}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/api/generate" || string(body) != payload {
			t.Errorf("got %s %s %s", r.Method, r.URL.Path, body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"response":"ok"}`)
	}))
	defer upstream.Close()

	resp, err := New(upstream.URL, time.Second, 1024).Generate(context.Background(), []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || string(resp.Body) != `{"response":"ok"}` {
		t.Errorf("got %d %s", resp.StatusCode, resp.Body)
	}
}

func TestAnswersOverTheLimitAreRefused(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", 100))
	}))
	defer upstream.Close()

	if _, err := New(upstream.URL, time.Second, 100).Tags(context.Background()); err != nil {
		t.Errorf("an answer of exactly 100 bytes should fit: %v", err)
	}
	if _, err := New(upstream.URL, time.Second, 99).Tags(context.Background()); err == nil {
		t.Error("an answer of 100 bytes should not fit in 99")
	}
}

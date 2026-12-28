// Package ollama calls the two parts of Ollama's API that ModelTurnstile passes on.
package ollama

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

type Client struct {
	baseURL          string
	httpClient       *http.Client
	maxResponseBytes int64
}

// Response is Ollama's answer, whatever its status.
type Response struct {
	StatusCode  int
	ContentType string
	Body        []byte
}

func New(baseURL string, timeout time.Duration, maxResponseBytes int64) *Client {
	return &Client{
		baseURL:          baseURL,
		httpClient:       &http.Client{Timeout: timeout},
		maxResponseBytes: maxResponseBytes,
	}
}

// Tags lists the installed models.
func (c *Client) Tags(ctx context.Context) (Response, error) {
	return c.do(ctx, http.MethodGet, "/api/tags", nil)
}

// Generate runs a prompt. Ollama stops working on it if ctx is cancelled.
func (c *Client) Generate(ctx context.Context, payload []byte) (Response, error) {
	return c.do(ctx, http.MethodPost, "/api/generate", payload)
}

func (c *Client) do(ctx context.Context, method, path string, payload []byte) (Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return Response{}, fmt.Errorf("build request: %w", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Response{}, fmt.Errorf("call Ollama: %w", err)
	}
	defer resp.Body.Close()

	// Read one byte past the limit, to tell a full answer from one that is too long.
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxResponseBytes+1))
	if err != nil {
		return Response{}, fmt.Errorf("read Ollama's answer: %w", err)
	}
	if int64(len(body)) > c.maxResponseBytes {
		return Response{}, fmt.Errorf("answer from Ollama is longer than %d bytes", c.maxResponseBytes)
	}
	return Response{
		StatusCode:  resp.StatusCode,
		ContentType: resp.Header.Get("Content-Type"),
		Body:        body,
	}, nil
}

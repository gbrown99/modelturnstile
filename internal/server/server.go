// Package server is ModelTurnstile's HTTP API.
package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"modelturnstile/internal/config"
	"modelturnstile/internal/ollama"
)

type Server struct {
	cfg     config.Config
	ollama  *ollama.Client
	logger  *slog.Logger
	slot    chan struct{} // holds one item while a model is working
	handler http.Handler
}

func New(cfg config.Config, client *ollama.Client, logger *slog.Logger) *Server {
	s := &Server{
		cfg:    cfg,
		ollama: client,
		logger: logger,
		slot:   make(chan struct{}, 1),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.HandleFunc("GET /api/tags", s.handleTags)
	mux.HandleFunc("POST /api/generate", s.handleGenerate)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "there is nothing at this address")
	})
	s.handler = s.logRequests(s.checkAccess(mux))
	return s
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       60 * time.Second,
		// There is no WriteTimeout, because a large model can take many minutes to answer.
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	resp, err := s.ollama.Tags(ctx)
	if err != nil || resp.StatusCode != http.StatusOK {
		writeError(w, http.StatusServiceUnavailable, "Ollama is not answering")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) handleTags(w http.ResponseWriter, r *http.Request) {
	resp, err := s.ollama.Tags(r.Context())
	if err != nil {
		s.logger.Error("could not list models", "error", err)
		writeError(w, http.StatusBadGateway, "Ollama is not answering")
		return
	}
	if resp.StatusCode == http.StatusOK && len(s.cfg.AllowedModels) > 0 {
		if resp.Body, err = keepAllowedModels(resp.Body, s.cfg.AllowedModels); err != nil {
			s.logger.Error("could not read the model list", "error", err)
			writeError(w, http.StatusBadGateway, "Ollama sent a model list that could not be read")
			return
		}
	}
	passOn(w, resp)
}

func (s *Server) handleGenerate(w http.ResponseWriter, r *http.Request) {
	// Read and check the whole request before taking the slot. Otherwise a slow or
	// bad request would keep everyone else out while the model sits idle.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.cfg.MaxRequestBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "the request is too large")
			return
		}
		writeError(w, http.StatusBadRequest, "the request could not be read")
		return
	}
	payload, model, err := prepareRequest(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.modelAllowed(model) {
		writeError(w, http.StatusForbidden, "that model is not allowed here")
		return
	}

	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	default:
		writeError(w, http.StatusTooManyRequests, "the model is busy with another request")
		return
	}

	resp, err := s.ollama.Generate(r.Context(), payload)
	if err != nil {
		if r.Context().Err() != nil {
			return // The caller hung up, so there is nobody to tell.
		}
		s.logger.Error("generation failed", "model", model, "error", err)
		writeError(w, http.StatusBadGateway, "Ollama failed or took too long")
		return
	}
	passOn(w, resp)
}

func (s *Server) modelAllowed(model string) bool {
	_, listed := s.cfg.AllowedModels[model]
	return listed || len(s.cfg.AllowedModels) == 0
}

// prepareRequest checks a generate request, turns streaming off so the answer is one
// JSON document, and leaves every other field alone.
func prepareRequest(body []byte) (payload []byte, model string, err error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, "", errors.New("the request must be a JSON object")
	}
	if err := json.Unmarshal(fields["model"], &model); err != nil || model == "" {
		return nil, "", errors.New("the request must name a model")
	}
	fields["stream"] = json.RawMessage("false")
	payload, err = json.Marshal(fields)
	return payload, model, err
}

func keepAllowedModels(body []byte, allowed map[string]struct{}) ([]byte, error) {
	var list struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, err
	}
	kept := make([]map[string]any, 0, len(list.Models))
	for _, model := range list.Models {
		name, _ := model["name"].(string)
		if _, ok := allowed[name]; ok {
			kept = append(kept, model)
		}
	}
	list.Models = kept
	return json.Marshal(list)
}

// checkAccess turns away callers from other addresses or without the token.
func (s *Server) checkAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// This is the address of the TCP connection. Headers such as X-Forwarded-For
		// are ignored, because a caller can put anything in them.
		client, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !s.clientAllowed(client.Addr().Unmap()) {
			writeError(w, http.StatusForbidden, "this address is not allowed")
			return
		}
		if s.cfg.BearerToken != "" {
			token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.BearerToken)) != 1 {
				w.Header().Set("WWW-Authenticate", "Bearer")
				writeError(w, http.StatusUnauthorized, "the bearer token is missing or wrong")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) clientAllowed(addr netip.Addr) bool {
	for _, prefix := range s.cfg.AllowedClients {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// logRequests writes one line per request. Prompts and answers are never logged.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)
		s.logger.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", recorder.status,
			"took", time.Since(start).Round(time.Millisecond),
			"client", r.RemoteAddr,
		)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func passOn(w http.ResponseWriter, resp ollama.Response) {
	write(w, resp.StatusCode, resp.ContentType, resp.Body)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, payload map[string]string) {
	body, _ := json.Marshal(payload) // a map of strings always encodes
	write(w, status, "application/json", body)
}

func write(w http.ResponseWriter, status int, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

package config

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

// clearSettings keeps settings on the computer running the tests from changing them.
func clearSettings(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"MODELTURNSTILE_LISTEN_ADDR",
		"MODELTURNSTILE_ALLOWED_CLIENTS",
		"MODELTURNSTILE_ALLOWED_MODELS",
		"MODELTURNSTILE_BEARER_TOKEN",
		"MODELTURNSTILE_MAX_REQUEST_BYTES",
		"MODELTURNSTILE_MAX_RESPONSE_BYTES",
		"MODELTURNSTILE_OLLAMA_TIMEOUT",
		"MODELTURNSTILE_SHUTDOWN_TIMEOUT",
		"OLLAMA_BASE_URL",
	} {
		t.Setenv(key, "")
	}
}

func TestDefaultsOnlyLetInThisComputer(t *testing.T) {
	clearSettings(t)

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}

	if cfg.ListenAddr != "127.0.0.1:8081" {
		t.Errorf("listens on %s", cfg.ListenAddr)
	}
	want := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("::1/128")}
	if len(cfg.AllowedClients) != 2 || cfg.AllowedClients[0] != want[0] || cfg.AllowedClients[1] != want[1] {
		t.Errorf("lets in %v", cfg.AllowedClients)
	}
	if cfg.OllamaTimeout != 30*time.Minute {
		t.Errorf("waits %s for Ollama", cfg.OllamaTimeout)
	}
}

func TestSettingsComeFromTheEnvironment(t *testing.T) {
	clearSettings(t)
	t.Setenv("OLLAMA_BASE_URL", "http://192.0.2.1:11434/")
	t.Setenv("MODELTURNSTILE_ALLOWED_CLIENTS", " 192.0.2.10 , 198.51.100.77/24, ::ffff:203.0.113.5,")
	t.Setenv("MODELTURNSTILE_ALLOWED_MODELS", "first:latest, second:latest, first:latest")
	t.Setenv("MODELTURNSTILE_BEARER_TOKEN", " secret ")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}

	if cfg.OllamaBaseURL != "http://192.0.2.1:11434" {
		t.Errorf("Ollama address is %q", cfg.OllamaBaseURL)
	}
	var clients []string
	for _, client := range cfg.AllowedClients {
		clients = append(clients, client.String())
	}
	if got := strings.Join(clients, " "); got != "192.0.2.10/32 198.51.100.0/24 203.0.113.5/32" {
		t.Errorf("lets in %s", got)
	}
	if len(cfg.AllowedModels) != 2 {
		t.Errorf("allows %v", cfg.AllowedModels)
	}
	if cfg.BearerToken != "secret" {
		t.Errorf("token is %q", cfg.BearerToken)
	}
}

func TestEveryBadSettingIsNamed(t *testing.T) {
	clearSettings(t)
	bad := map[string]string{
		"MODELTURNSTILE_LISTEN_ADDR":        "8081",
		"OLLAMA_BASE_URL":                   "127.0.0.1:11434",
		"MODELTURNSTILE_ALLOWED_CLIENTS":    "draftgate.local",
		"MODELTURNSTILE_MAX_REQUEST_BYTES":  "4MB",
		"MODELTURNSTILE_MAX_RESPONSE_BYTES": "0",
		"MODELTURNSTILE_OLLAMA_TIMEOUT":     "30",
		"MODELTURNSTILE_SHUTDOWN_TIMEOUT":   "-1s",
	}
	for key, value := range bad {
		t.Setenv(key, value)
	}

	_, err := Load()
	if err == nil {
		t.Fatal("expected an error")
	}
	for key := range bad {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("the error doesn't mention %s: %v", key, err)
		}
	}
}

func TestAnEmptyClientListIsAnError(t *testing.T) {
	clearSettings(t)
	t.Setenv("MODELTURNSTILE_ALLOWED_CLIENTS", " , ")

	if _, err := Load(); err == nil {
		t.Fatal("expected an error")
	}
}

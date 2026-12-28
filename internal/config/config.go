// Package config reads ModelTurnstile's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddr       string
	OllamaBaseURL    string
	AllowedClients   []netip.Prefix
	AllowedModels    map[string]struct{} // empty means every model
	BearerToken      string              // empty means no token is needed
	MaxRequestBytes  int64
	MaxResponseBytes int64
	OllamaTimeout    time.Duration
	ShutdownTimeout  time.Duration
}

// Load returns the settings, or an error naming every one that is wrong.
func Load() (Config, error) {
	var errs []error
	check := func(key string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
		}
	}

	cfg := Config{
		ListenAddr:    text("MODELTURNSTILE_LISTEN_ADDR", "127.0.0.1:8081"),
		OllamaBaseURL: strings.TrimRight(text("OLLAMA_BASE_URL", "http://127.0.0.1:11434"), "/"),
		AllowedModels: parseModels(os.Getenv("MODELTURNSTILE_ALLOWED_MODELS")),
		BearerToken:   text("MODELTURNSTILE_BEARER_TOKEN", ""),
	}
	check("MODELTURNSTILE_LISTEN_ADDR", checkAddress(cfg.ListenAddr))
	check("OLLAMA_BASE_URL", checkURL(cfg.OllamaBaseURL))

	var err error
	key := "MODELTURNSTILE_ALLOWED_CLIENTS"
	cfg.AllowedClients, err = parseClients(text(key, "127.0.0.1,::1"))
	check(key, err)
	key = "MODELTURNSTILE_MAX_REQUEST_BYTES"
	cfg.MaxRequestBytes, err = parseSize(text(key, "4194304"))
	check(key, err)
	key = "MODELTURNSTILE_MAX_RESPONSE_BYTES"
	cfg.MaxResponseBytes, err = parseSize(text(key, "16777216"))
	check(key, err)
	key = "MODELTURNSTILE_OLLAMA_TIMEOUT"
	cfg.OllamaTimeout, err = parseDuration(text(key, "30m"))
	check(key, err)
	key = "MODELTURNSTILE_SHUTDOWN_TIMEOUT"
	cfg.ShutdownTimeout, err = parseDuration(text(key, "2m"))
	check(key, err)

	return cfg, errors.Join(errs...)
}

func text(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func checkAddress(raw string) error {
	_, port, err := net.SplitHostPort(raw)
	if err == nil {
		_, err = strconv.ParseUint(port, 10, 16)
	}
	if err != nil {
		return errors.New("must be an address and a port, such as 127.0.0.1:8081")
	}
	return nil
}

func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("must be an http or https address")
	}
	return nil
}

// parseClients reads addresses such as 192.0.2.10 and ranges such as 192.0.2.0/24.
func parseClients(raw string) ([]netip.Prefix, error) {
	var clients []netip.Prefix
	for _, item := range splitList(raw) {
		if addr, err := netip.ParseAddr(item); err == nil {
			addr = addr.Unmap()
			clients = append(clients, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("%q is not an address or a range", item)
		}
		clients = append(clients, prefix.Masked())
	}
	if len(clients) == 0 {
		return nil, errors.New("must have at least one address")
	}
	return clients, nil
}

func parseModels(raw string) map[string]struct{} {
	models := make(map[string]struct{})
	for _, model := range splitList(raw) {
		models[model] = struct{}{}
	}
	return models
}

func splitList(raw string) []string {
	var items []string
	for _, item := range strings.Split(raw, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

func parseSize(raw string) (int64, error) {
	size, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || size <= 0 {
		return 0, errors.New("must be a whole number of bytes above zero")
	}
	return size, nil
}

func parseDuration(raw string) (time.Duration, error) {
	duration, err := time.ParseDuration(raw)
	if err != nil || duration <= 0 {
		return 0, errors.New("must be a length of time such as 30s or 30m")
	}
	return duration, nil
}

package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Provider string

const (
	ProviderMock   Provider = "mock"
	ProviderOpenAI Provider = "openai"
)

type Config struct {
	Provider   Provider
	BaseURL    string
	APIKey     string
	Model      string
	Timeout    time.Duration
	MaxRetries int
}

func Load() (Config, error) {
	cfg := Config{
		Provider:   Provider(getenv("LLM_PROVIDER", string(ProviderMock))),
		BaseURL:    strings.TrimRight(os.Getenv("LLM_BASE_URL"), "/"),
		APIKey:     os.Getenv("LLM_API_KEY"),
		Model:      getenv("LLM_MODEL", "mock-model"),
		Timeout:    30 * time.Second,
		MaxRetries: 3,
	}

	var err error
	if value := os.Getenv("LLM_TIMEOUT"); value != "" {
		cfg.Timeout, err = time.ParseDuration(value)
		if err != nil {
			return Config{}, fmt.Errorf("LLM_TIMEOUT must be a valid duration: %w", err)
		}
	}
	if value := os.Getenv("LLM_MAX_RETRIES"); value != "" {
		cfg.MaxRetries, err = strconv.Atoi(value)
		if err != nil {
			return Config{}, fmt.Errorf("LLM_MAX_RETRIES must be an integer: %w", err)
		}
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	if c.Timeout <= 0 {
		return fmt.Errorf("LLM_TIMEOUT must be greater than zero")
	}
	if c.MaxRetries < 0 || c.MaxRetries > 10 {
		return fmt.Errorf("LLM_MAX_RETRIES must be between 0 and 10")
	}

	switch c.Provider {
	case ProviderMock:
		return nil
	case ProviderOpenAI:
		if c.APIKey == "" {
			return fmt.Errorf("LLM_API_KEY is required when LLM_PROVIDER=openai")
		}
		if c.Model == "" {
			return fmt.Errorf("LLM_MODEL is required when LLM_PROVIDER=openai")
		}
		parsed, err := url.Parse(c.BaseURL)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return fmt.Errorf("LLM_BASE_URL must be an absolute HTTP(S) URL when LLM_PROVIDER=openai")
		}
		return nil
	default:
		return fmt.Errorf("unsupported LLM_PROVIDER %q: expected mock or openai", c.Provider)
	}
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

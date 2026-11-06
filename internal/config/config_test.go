package config_test

import (
	"strings"
	"testing"
	"time"

	"go-ai-agent/internal/config"
)

func clearEnvironment(t *testing.T) {
	t.Helper()
	for _, key := range []string{"LLM_PROVIDER", "LLM_BASE_URL", "LLM_API_KEY", "LLM_MODEL", "LLM_TIMEOUT", "LLM_MAX_RETRIES"} {
		t.Setenv(key, "")
	}
}

func TestLoadDefaultsToMock(t *testing.T) {
	clearEnvironment(t)
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Provider != config.ProviderMock || cfg.Model != "mock-model" {
		t.Fatalf("unexpected mock config: %+v", cfg)
	}
	if cfg.Timeout != 30*time.Second || cfg.MaxRetries != 3 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadOpenAI(t *testing.T) {
	clearEnvironment(t)
	t.Setenv("LLM_PROVIDER", "openai")
	t.Setenv("LLM_BASE_URL", "https://llm.example.test/v1/")
	t.Setenv("LLM_API_KEY", "test-secret")
	t.Setenv("LLM_MODEL", "test-model")
	t.Setenv("LLM_TIMEOUT", "45s")
	t.Setenv("LLM_MAX_RETRIES", "5")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.BaseURL != "https://llm.example.test/v1" || cfg.APIKey != "test-secret" {
		t.Fatalf("unexpected OpenAI config: %+v", cfg)
	}
	if cfg.Timeout != 45*time.Second || cfg.MaxRetries != 5 {
		t.Fatalf("custom values were not loaded: %+v", cfg)
	}
}

func TestLoadRejectsInvalidConfiguration(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{name: "provider", env: map[string]string{"LLM_PROVIDER": "unknown"}, wantErr: "unsupported LLM_PROVIDER"},
		{name: "timeout syntax", env: map[string]string{"LLM_TIMEOUT": "soon"}, wantErr: "valid duration"},
		{name: "timeout range", env: map[string]string{"LLM_TIMEOUT": "0s"}, wantErr: "greater than zero"},
		{name: "retry syntax", env: map[string]string{"LLM_MAX_RETRIES": "many"}, wantErr: "must be an integer"},
		{name: "retry range", env: map[string]string{"LLM_MAX_RETRIES": "-1"}, wantErr: "between 0 and 10"},
		{name: "missing API key", env: map[string]string{"LLM_PROVIDER": "openai", "LLM_BASE_URL": "https://llm.example.test/v1"}, wantErr: "LLM_API_KEY"},
		{name: "invalid base URL", env: map[string]string{"LLM_PROVIDER": "openai", "LLM_BASE_URL": "ftp://llm.example.test", "LLM_API_KEY": "secret"}, wantErr: "absolute HTTP(S) URL"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearEnvironment(t)
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			_, err := config.Load()
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Load() error = %v, want substring %q", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), "test-secret") {
				t.Fatal("error leaked API key")
			}
		})
	}
}

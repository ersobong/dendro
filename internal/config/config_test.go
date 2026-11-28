package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDefaults(t *testing.T) {
    // Isolate from machine config
    t.Setenv("HOME", t.TempDir())
    cfg, err := LoadFromDir(t.TempDir(), FlagOverrides{})
    if err != nil {
        t.Fatalf("LoadFromDir returned error: %v", err)
    }
    if cfg.BaseURL != DefaultBaseURL {
        t.Errorf("expected BaseURL %s, got %s", DefaultBaseURL, cfg.BaseURL)
    }
    if cfg.Model != DefaultModel {
        t.Errorf("expected Model %s, got %s", DefaultModel, cfg.Model)
    }
    if cfg.APIKey != DefaultAPIKey {
        t.Errorf("expected APIKey %s, got %s", DefaultAPIKey, cfg.APIKey)
    }
    if cfg.Timeout != DefaultTimeout {
        t.Errorf("expected Timeout %v, got %v", DefaultTimeout, cfg.Timeout)
    }
    if cfg.MaxTurns != DefaultMaxTurns {
        t.Errorf("expected MaxTurns %d, got %d", DefaultMaxTurns, cfg.MaxTurns)
    }
    if cfg.NoLLM || cfg.JSONOutput {
        t.Errorf("expected NoLLM and JSONOutput to be false by default")
    }
}

func TestConfigFileAutoDiscovery(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".dendro.json")
	content := `{
        "base_url": "http://example.com/api/",
        "model": "test-model",
        "api_key": "test-key",
        "timeout_seconds": 60,
        "max_turns": 5
    }`
	if err := os.WriteFile(cfgPath, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}
	cfg, err := LoadFromDir(dir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir returned error: %v", err)
	}
	if cfg.BaseURL != "http://example.com/api" { // trailing slash trimmed
		t.Errorf("expected BaseURL http://example.com/api, got %s", cfg.BaseURL)
	}
	if cfg.Model != "test-model" {
		t.Errorf("expected Model test-model, got %s", cfg.Model)
	}
	if cfg.APIKey != "test-key" {
		t.Errorf("expected APIKey test-key, got %s", cfg.APIKey)
	}
	if cfg.Timeout != 60*time.Second {
		t.Errorf("expected Timeout 60s, got %v", cfg.Timeout)
	}
	if cfg.MaxTurns != 5 {
		t.Errorf("expected MaxTurns 5, got %d", cfg.MaxTurns)
	}
}

func TestExplicitConfigPathErrors(t *testing.T) {
	// Non-existent file
	opts := FlagOverrides{ConfigPath: "/nonexistent/path.json"}
	if _, err := Load(opts); err == nil {
		t.Fatalf("expected error for missing config file, got nil")
	}
	// Invalid JSON
	dir := t.TempDir()
	badPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badPath, []byte("{invalid json"), 0644); err != nil {
		t.Fatalf("failed to write bad config: %v", err)
	}
	opts = FlagOverrides{ConfigPath: badPath}
	if _, err := Load(opts); err == nil {
		t.Fatalf("expected error for invalid json, got nil")
	}
}

func TestEnvVarPrecedence(t *testing.T) {
	// Set OPENAI_* first
	os.Setenv("OPENAI_BASE_URL", "http://openai.com")
	os.Setenv("OPENAI_MODEL", "openai-model")
	os.Setenv("OPENAI_API_KEY", "openai-key")
	os.Setenv("OPENAI_TIMEOUT_SECONDS", "30")
	os.Setenv("OPENAI_MAX_TURNS", "8")
	defer func() {
		os.Unsetenv("OPENAI_BASE_URL")
		os.Unsetenv("OPENAI_MODEL")
		os.Unsetenv("OPENAI_API_KEY")
		os.Unsetenv("OPENAI_TIMEOUT_SECONDS")
		os.Unsetenv("OPENAI_MAX_TURNS")
	}()

	// Override with DENDRO_* to test precedence
	os.Setenv("DENDRO_BASE_URL", "http://dendro.com")
	os.Setenv("DENDRO_MODEL", "dendro-model")
	os.Setenv("DENDRO_API_KEY", "dendro-key")
	os.Setenv("DENDRO_TIMEOUT_SECONDS", "45")
	os.Setenv("DENDRO_MAX_TURNS", "10")
	defer func() {
		os.Unsetenv("DENDRO_BASE_URL")
		os.Unsetenv("DENDRO_MODEL")
		os.Unsetenv("DENDRO_API_KEY")
		os.Unsetenv("DENDRO_TIMEOUT_SECONDS")
		os.Unsetenv("DENDRO_MAX_TURNS")
	}()

	cfg, err := Load(FlagOverrides{})
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.BaseURL != "http://dendro.com" {
		t.Errorf("expected BaseURL from DENDRO, got %s", cfg.BaseURL)
	}
	if cfg.Model != "dendro-model" {
		t.Errorf("expected Model from DENDRO, got %s", cfg.Model)
	}
	if cfg.APIKey != "dendro-key" {
		t.Errorf("expected APIKey from DENDRO, got %s", cfg.APIKey)
	}
	if cfg.Timeout != 45*time.Second {
		t.Errorf("expected Timeout 45s, got %v", cfg.Timeout)
	}
	if cfg.MaxTurns != 10 {
		t.Errorf("expected MaxTurns 10, got %d", cfg.MaxTurns)
	}
}

func TestCLIFlagPrecedence(t *testing.T) {
	// Set env vars
	os.Setenv("DENDRO_BASE_URL", "http://env.com")
	defer os.Unsetenv("DENDRO_BASE_URL")
	// Set config file
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".dendro.json")
	os.WriteFile(cfgPath, []byte(`{"base_url":"http://config.com"}`), 0644)
	opts := FlagOverrides{BaseURL: "http://flag.com"}
	cfg, err := LoadFromDir(dir, opts)
	if err != nil {
		t.Fatalf("LoadFromDir returned error: %v", err)
	}
	if cfg.BaseURL != "http://flag.com" {
		t.Errorf("expected BaseURL from flag, got %s", cfg.BaseURL)
	}
}

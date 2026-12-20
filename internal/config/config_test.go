package config

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func clearProviderEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"DENDRO_BASE_URL", "OPENAI_BASE_URL",
		"DENDRO_MODEL", "OPENAI_MODEL",
		"DENDRO_API_KEY", "OPENAI_API_KEY",
		"DENDRO_TIMEOUT_SECONDS", "DENDRO_MAX_TURNS",
		"DENDRO_CONTEXT_WINDOW", "OPENAI_CONTEXT_WINDOW",
		"DENDRO_STREAM",
	} {
		t.Setenv(k, "")
	}
}

func TestDefaults(t *testing.T) {
	clearProviderEnv(t)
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
	if !cfg.Stream {
		t.Errorf("expected Stream to be true by default")
	}
	if cfg.ContextWindow != 0 || cfg.ContextWindowSource != "" {
		t.Errorf("expected ContextWindow 0 and empty source by default, got %d %q", cfg.ContextWindow, cfg.ContextWindowSource)
	}
}

func TestConfigFileDiscoveryAndPrecedence(t *testing.T) {
	clearProviderEnv(t)
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	homeCfgDir := filepath.Join(homeDir, ".config", "dendro")
	if err := os.MkdirAll(homeCfgDir, 0755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	homeCfgPath := filepath.Join(homeCfgDir, "config.json")
	if err := os.WriteFile(homeCfgPath, []byte(`{"base_url":"http://home.example/v1","model":"home-model"}`), 0644); err != nil {
		t.Fatalf("write home config failed: %v", err)
	}

	// Empty workDir should fall back to ~/.config/dendro/config.json.
	emptyDir := t.TempDir()
	cfg, err := LoadFromDir(emptyDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir fallback returned error: %v", err)
	}
	if cfg.BaseURL != "http://home.example/v1" || cfg.Model != "home-model" || cfg.ConfigPath != homeCfgPath {
		t.Fatalf("unexpected home config resolution: %+v", cfg)
	}

	// Local .dendro.json should override ~/.config/dendro/config.json.
	workDir := t.TempDir()
	localCfgPath := filepath.Join(workDir, ".dendro.json")
	content := `{
        "base_url": "http://example.com/api/",
        "model": "test-model",
        "api_key": "test-key",
        "timeout_seconds": 60,
        "max_turns": 5
    }`
	if err := os.WriteFile(localCfgPath, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write local config file: %v", err)
	}
	cfg, err = LoadFromDir(workDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir local returned error: %v", err)
	}
	if cfg.BaseURL != "http://example.com/api" {
		t.Errorf("expected trimmed BaseURL http://example.com/api, got %s", cfg.BaseURL)
	}
	if cfg.Model != "test-model" || cfg.APIKey != "test-key" || cfg.Timeout != 60*time.Second || cfg.MaxTurns != 5 {
		t.Errorf("unexpected local config values: %+v", cfg)
	}
	if cfg.ConfigPath != localCfgPath {
		t.Errorf("expected ConfigPath %s, got %s", localCfgPath, cfg.ConfigPath)
	}

	// Explicit --config should override local .dendro.json.
	explicitPath := filepath.Join(t.TempDir(), "custom.json")
	if err := os.WriteFile(explicitPath, []byte(`{"base_url":"http://explicit.example/v1"}`), 0644); err != nil {
		t.Fatalf("write explicit config failed: %v", err)
	}
	cfg, err = LoadFromDir(workDir, FlagOverrides{ConfigPath: explicitPath})
	if err != nil {
		t.Fatalf("LoadFromDir explicit returned error: %v", err)
	}
	if cfg.BaseURL != "http://explicit.example/v1" || cfg.ConfigPath != explicitPath {
		t.Errorf("expected explicit config to win, got %+v", cfg)
	}
}

func TestConfigErrors(t *testing.T) {
	clearProviderEnv(t)
	t.Setenv("HOME", t.TempDir())

	// Missing explicit --config file.
	if _, err := LoadFromDir(t.TempDir(), FlagOverrides{ConfigPath: "/nonexistent/path.json"}); err == nil {
		t.Fatal("expected error for missing explicit config file")
	}

	// Invalid JSON in explicit --config file.
	dir := t.TempDir()
	badPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badPath, []byte("{invalid json"), 0644); err != nil {
		t.Fatalf("failed to write bad config: %v", err)
	}
	if _, err := LoadFromDir(dir, FlagOverrides{ConfigPath: badPath}); err == nil {
		t.Fatal("expected error for invalid json")
	}

	// Auto-discovered .dendro.json that is a directory (non-ErrNotExist) should surface error.
	dirAsFile := t.TempDir()
	if err := os.Mkdir(filepath.Join(dirAsFile, ".dendro.json"), 0755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if _, err := LoadFromDir(dirAsFile, FlagOverrides{}); err == nil {
		t.Fatal("expected error when .dendro.json is a directory")
	}

	// Negative timeout_seconds in JSON.
	negDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(negDir, ".dendro.json"), []byte(`{"timeout_seconds": -5}`), 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	if _, err := LoadFromDir(negDir, FlagOverrides{}); err == nil {
		t.Fatal("expected error for negative timeout_seconds")
	}

	// Invalid DENDRO_TIMEOUT_SECONDS env var.
	t.Setenv("DENDRO_TIMEOUT_SECONDS", "abc")
	if _, err := LoadFromDir(t.TempDir(), FlagOverrides{}); err == nil {
		t.Fatal("expected error for non-integer DENDRO_TIMEOUT_SECONDS")
	}
	t.Setenv("DENDRO_TIMEOUT_SECONDS", "-10")
	if _, err := LoadFromDir(t.TempDir(), FlagOverrides{}); err == nil {
		t.Fatal("expected error for negative DENDRO_TIMEOUT_SECONDS")
	}
	t.Setenv("DENDRO_TIMEOUT_SECONDS", "")

	// Negative CLI flags & slash-only BaseURL.
	if _, err := LoadFromDir(t.TempDir(), FlagOverrides{Timeout: -time.Second}); err == nil {
		t.Fatal("expected error for negative --timeout")
	}
	if _, err := LoadFromDir(t.TempDir(), FlagOverrides{MaxTurns: -1}); err == nil {
		t.Fatal("expected error for negative --max-turns")
	}
	if _, err := LoadFromDir(t.TempDir(), FlagOverrides{BaseURL: "   "}); err == nil {
		t.Fatal("expected error for whitespace-only BaseURL")
	}
	if _, err := LoadFromDir(t.TempDir(), FlagOverrides{BaseURL: "///"}); err == nil {
		t.Fatal("expected error for slash-only BaseURL")
	}
}

func TestEnvVarPrecedenceAndOpenAIFallback(t *testing.T) {
	clearProviderEnv(t)
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()

	// OPENAI_* fallback when DENDRO_* is unset or empty.
	t.Setenv("OPENAI_BASE_URL", "http://openai.example/v1/")
	t.Setenv("OPENAI_MODEL", "openai-model")
	t.Setenv("OPENAI_API_KEY", "openai-key")
	t.Setenv("DENDRO_BASE_URL", "")

	cfg, err := LoadFromDir(workDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir returned error: %v", err)
	}
	if cfg.BaseURL != "http://openai.example/v1" || cfg.Model != "openai-model" || cfg.APIKey != "openai-key" {
		t.Errorf("expected OPENAI_* fallback, got %+v", cfg)
	}

	// DENDRO_* overrides OPENAI_*.
	t.Setenv("DENDRO_BASE_URL", "http://dendro.example/v1")
	t.Setenv("DENDRO_MODEL", "dendro-model")
	t.Setenv("DENDRO_API_KEY", "dendro-key")
	t.Setenv("DENDRO_TIMEOUT_SECONDS", "45")
	t.Setenv("DENDRO_MAX_TURNS", "10")

	cfg, err = LoadFromDir(workDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir returned error: %v", err)
	}
	if cfg.BaseURL != "http://dendro.example/v1" || cfg.Model != "dendro-model" || cfg.APIKey != "dendro-key" || cfg.Timeout != 45*time.Second || cfg.MaxTurns != 10 {
		t.Errorf("expected DENDRO_* precedence, got %+v", cfg)
	}
}

func TestBindFlagsAndCLIFlagPrecedence(t *testing.T) {
	clearProviderEnv(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DENDRO_BASE_URL", "http://env.example/v1")
	t.Setenv("DENDRO_MODEL", "env-model")

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".dendro.json"), []byte(`{"base_url":"http://config.example/v1"}`), 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	customCfg := filepath.Join(dir, "explicit.json")
	if err := os.WriteFile(customCfg, []byte(`{"api_key":"explicit-key"}`), 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	var opts FlagOverrides
	fs := flag.NewFlagSet("dendro", flag.ContinueOnError)
	BindFlags(fs, &opts)
	err := fs.Parse([]string{
		"--config", customCfg,
		"--base-url", "http://flag.example/v1/",
		"--model", "flag-model",
		"--api-key", "flag-key",
		"--timeout", "90s",
		"--max-turns", "25",
		"--no-llm",
		"--json",
	})
	if err != nil {
		t.Fatalf("flag parse failed: %v", err)
	}

	cfg, err := LoadFromDir(dir, opts)
	if err != nil {
		t.Fatalf("LoadFromDir returned error: %v", err)
	}
	if cfg.BaseURL != "http://flag.example/v1" ||
		cfg.Model != "flag-model" ||
		cfg.APIKey != "flag-key" ||
		cfg.Timeout != 90*time.Second ||
		cfg.MaxTurns != 25 ||
		!cfg.NoLLM ||
		!cfg.JSONOutput ||
		cfg.ConfigPath != customCfg {
		t.Errorf("unexpected CLI flag resolution: %+v", cfg)
	}
}

func TestAPIKeyRedaction(t *testing.T) {
	cfg := Config{
		BaseURL: DefaultBaseURL,
		Model:   DefaultModel,
		APIKey:  "super-secret-token",
	}
	if strings.Contains(cfg.String(), "super-secret-token") {
		t.Errorf("String() leaked APIKey: %s", cfg.String())
	}
	if strings.Contains(cfg.LogValue().String(), "super-secret-token") {
		t.Errorf("LogValue() leaked APIKey: %s", cfg.LogValue().String())
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	if strings.Contains(string(raw), "super-secret-token") {
		t.Errorf("json.Marshal leaked APIKey: %s", string(raw))
	}
}

// Additional tests for context window handling
func TestContextWindowHandling(t *testing.T) {
	clearProviderEnv(t)
	workDir := t.TempDir()

	// Config file context_window
	cfgFilePath := filepath.Join(workDir, ".dendro.json")
	if err := os.WriteFile(cfgFilePath, []byte(`{"context_window":20000}`), 0644); err != nil {
		t.Fatalf("write config file failed: %v", err)
	}
	cfg, err := LoadFromDir(workDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir failed: %v", err)
	}
	if cfg.ContextWindow != 20000 || cfg.ContextWindowSource != "config_file" {
		t.Errorf("expected config_file context_window 20000, got %d %q", cfg.ContextWindow, cfg.ContextWindowSource)
	}

	// Env fallback
	clearProviderEnv(t)
	t.Setenv("DENDRO_CONTEXT_WINDOW", "30000")
	cfg, err = LoadFromDir(workDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir failed: %v", err)
	}
	if cfg.ContextWindow != 30000 || cfg.ContextWindowSource != "env" {
		t.Errorf("expected env context_window 30000, got %d %q", cfg.ContextWindow, cfg.ContextWindowSource)
	}

	// Flag precedence
	clearProviderEnv(t)
	t.Setenv("DENDRO_CONTEXT_WINDOW", "30000")
	cfg, err = LoadFromDir(workDir, FlagOverrides{ContextWindow: 40000})
	if err != nil {
		t.Fatalf("LoadFromDir failed: %v", err)
	}
	if cfg.ContextWindow != 40000 || cfg.ContextWindowSource != "flag" {
		t.Errorf("expected flag context_window 40000, got %d %q", cfg.ContextWindow, cfg.ContextWindowSource)
	}

	// Validation errors
	// Config file <0
	cfgFilePath = filepath.Join(workDir, ".dendro.json")
	if err := os.WriteFile(cfgFilePath, []byte(`{"context_window":-5}`), 0644); err != nil {
		t.Fatalf("write config file failed: %v", err)
	}
	if _, err := LoadFromDir(workDir, FlagOverrides{}); err == nil {
		t.Fatal("expected error for negative context_window in config file")
	}
	// Config file >0 && <1024
	if err := os.WriteFile(cfgFilePath, []byte(`{"context_window":512}`), 0644); err != nil {
		t.Fatalf("write config file failed: %v", err)
	}
	if _, err := LoadFromDir(workDir, FlagOverrides{}); err == nil {
		t.Fatal("expected error for small context_window in config file")
	}

	// Env invalid values
	clearProviderEnv(t)
	t.Setenv("DENDRO_CONTEXT_WINDOW", "abc")
	if _, err := LoadFromDir(workDir, FlagOverrides{}); err == nil {
		t.Fatal("expected error for non-integer DENDRO_CONTEXT_WINDOW")
	}
	t.Setenv("DENDRO_CONTEXT_WINDOW", "-5")
	if _, err := LoadFromDir(workDir, FlagOverrides{}); err == nil {
		t.Fatal("expected error for negative DENDRO_CONTEXT_WINDOW")
	}
	t.Setenv("DENDRO_CONTEXT_WINDOW", "512")
	if _, err := LoadFromDir(workDir, FlagOverrides{}); err == nil {
		t.Fatal("expected error for small DENDRO_CONTEXT_WINDOW")
	}

	// Flag invalid values
	clearProviderEnv(t)
	if _, err := LoadFromDir(workDir, FlagOverrides{ContextWindow: -1}); err == nil {
		t.Fatal("expected error for negative flag context_window")
	}
	if _, err := LoadFromDir(workDir, FlagOverrides{ContextWindow: 512}); err == nil {
		t.Fatal("expected error for small flag context_window")
	}
}

// TestContextWindowOpenAIFallbackFlagAndLogging verifies environment fallback, flag precedence, and logging.
func TestContextWindowOpenAIFallbackFlagAndLogging(t *testing.T) {
	clearProviderEnv(t)
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()

	// 1. OPENAI_CONTEXT_WINDOW fallback when DENDRO_CONTEXT_WINDOW unset
	t.Setenv("OPENAI_CONTEXT_WINDOW", "16384")
	cfg, err := LoadFromDir(workDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir returned error: %v", err)
	}
	if cfg.ContextWindow != 16384 {
		t.Errorf("expected ContextWindow 16384 from OPENAI_CONTEXT_WINDOW, got %d", cfg.ContextWindow)
	}

	// 2. DENDRO_CONTEXT_WINDOW overrides OPENAI_CONTEXT_WINDOW
	t.Setenv("DENDRO_CONTEXT_WINDOW", "32768")
	cfg, err = LoadFromDir(workDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir returned error: %v", err)
	}
	if cfg.ContextWindow != 32768 {
		t.Errorf("expected ContextWindow 32768 from DENDRO_CONTEXT_WINDOW, got %d", cfg.ContextWindow)
	}

	// 3. Flag precedence via BindFlags and fs.Parse
	clearProviderEnv(t)
	var opts FlagOverrides
	fs := flag.NewFlagSet("dendro", flag.ContinueOnError)
	BindFlags(fs, &opts)
	if err := fs.Parse([]string{"--context-window", "24576"}); err != nil {
		t.Fatalf("flag parse failed: %v", err)
	}
	cfg, err = LoadFromDir(workDir, opts)
	if err != nil {
		t.Fatalf("LoadFromDir returned error: %v", err)
	}
	if cfg.ContextWindow != 24576 || cfg.ContextWindowSource != "flag" {
		t.Errorf("expected ContextWindow 24576 and source flag, got %d %q", cfg.ContextWindow, cfg.ContextWindowSource)
	}
	if !strings.Contains(cfg.String(), "ContextWindow=24576") {
		t.Errorf("cfg.String() missing ContextWindow=24576: %s", cfg.String())
	}
	if !strings.Contains(cfg.LogValue().String(), "context_window=24576") {
		t.Errorf("cfg.LogValue() missing context_window=24576: %s", cfg.LogValue().String())
	}

	// 4. Defaults: unset env and flag
	clearProviderEnv(t)
	cfg, err = LoadFromDir(workDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir returned error: %v", err)
	}
	if cfg.ContextWindow != 0 || cfg.ContextWindowSource != "" {
		t.Errorf("expected default ContextWindow 0 and empty source, got %d %q", cfg.ContextWindow, cfg.ContextWindowSource)
	}
}

func TestDefaultContextWindowForModel(t *testing.T) {
	tests := []struct {
		model  string
		tokens int
		source string
	}{
		{"granite4.2:8b", 8192, "model_heuristic"},
		{"granite4.2:3b", 8192, "model_heuristic"},
		{"phi-3-mini", 8192, "model_heuristic"},
		{"llama3:8b", 8192, "model_heuristic"},
		{"qwen2.5:3b", 8192, "model_heuristic"},
		{"mistral:7b", 8192, "model_heuristic"},
		{"gemini-4-pro", 65536, "default"},
		{"ggml-org/gpt-oss-20b-GGUF:mxfp4", 65536, "default"},
	}
	for _, tt := range tests {
		tokens, src := DefaultContextWindowForModel(tt.model)
		if tokens != tt.tokens || src != tt.source {
			t.Errorf("DefaultContextWindowForModel(%q) = (%d,%q), want (%d,%q)", tt.model, tokens, src, tt.tokens, tt.source)
		}
	}
}

func TestEffectiveContextWindow(t *testing.T) {
	// Manual override with source
	cfg := Config{ContextWindow: 12345, ContextWindowSource: "manual"}
	tokens, src := cfg.EffectiveContextWindow()
	if tokens != 12345 || src != "manual" {
		t.Errorf("EffectiveContextWindow manual override wrong: (%d,%q)", tokens, src)
	}
	// Manual override without source
	cfg = Config{ContextWindow: 12345}
	tokens, src = cfg.EffectiveContextWindow()
	if tokens != 12345 || src != "manual" {
		t.Errorf("EffectiveContextWindow manual without source wrong: (%d,%q)\n", tokens, src)
	}
	// Unset -> default heuristic
	cfg = Config{ContextWindow: 0, Model: "granite4.2:8b"}
	tokens, src = cfg.EffectiveContextWindow()
	if tokens != 8192 || src != "model_heuristic" {
		t.Errorf("EffectiveContextWindow default heuristic wrong: (%d,%q)", tokens, src)
	}
}

func TestBudgetForContextWindow(t *testing.T) {
	// 8192
	b := BudgetForContextWindow(8192)
	if b.ContextWindow != 8192 || b.ReserveOutputTokens != 2048 || b.MaxInputBytes != 13516 || b.SchemaBatchSize != 8 || b.SchemaSampleLines != 3 || b.SchemaSampleChars != 180 || b.QueryDefaultLimit != 15 || b.QueryMaxLimit != 25 || b.ContextMaxLines != 10 || b.ContextMaxWindowResults != 25 || b.MaxLinePreviewRunes != 200 {
		t.Errorf("BudgetForContextWindow(8192) incorrect: %+v", b)
	}
	// 16384
	b = BudgetForContextWindow(16384)
	if b.ContextWindow != 16384 || b.ReserveOutputTokens != 2048 || b.MaxInputBytes != 43008 || b.SchemaBatchSize != 16 || b.SchemaSampleLines != 5 || b.SchemaSampleChars != 300 || b.QueryDefaultLimit != 30 || b.QueryMaxLimit != 50 || b.ContextMaxLines != 15 || b.ContextMaxWindowResults != 35 || b.MaxLinePreviewRunes != 350 {
		t.Errorf("BudgetForContextWindow(16384) incorrect: %+v", b)
	}
	// 65536
	b = BudgetForContextWindow(65536)
	if b.ContextWindow != 65536 || b.ReserveOutputTokens != 2048 || b.MaxInputBytes != 190464 || b.SchemaBatchSize != 30 || b.SchemaSampleLines != 8 || b.SchemaSampleChars != 400 || b.QueryDefaultLimit != 50 || b.QueryMaxLimit != 100 || b.ContextMaxLines != 25 || b.ContextMaxWindowResults != 50 || b.MaxLinePreviewRunes != 500 {
		t.Errorf("BudgetForContextWindow(65536) incorrect: %+v", b)
	}
	// 0 -> defaults to 65536
	b = BudgetForContextWindow(0)
	if b.ContextWindow != 65536 {
		t.Errorf("BudgetForContextWindow(0) should default to 65536, got %d", b.ContextWindow)
	}
	// 512 -> clamps to 1024
	b = BudgetForContextWindow(512)
	if b.ContextWindow != 1024 {
		t.Errorf("BudgetForContextWindow(512) should clamp to 1024, got %d", b.ContextWindow)
	}
}

func TestConfigBudget(t *testing.T) {
	cfg := Config{ContextWindow: 0, Model: "granite4.2:8b"}
	b := cfg.Budget()
	if b.ContextWindow != 8192 {
		t.Errorf("Config.Budget() expected 8192, got %d", b.ContextWindow)
	}
}

func TestContextWindowBoundariesAndPhiHeuristic(t *testing.T) {
	// MinContextWindow boundary: 1023 fails, 1024 succeeds across config_file, env, flag.
	for _, tc := range []struct {
		name string
		cw   int
		ok   bool
	}{
		{"below_min_1023", 1023, false},
		{"at_min_1024", 1024, true},
	} {
		t.Run("json_"+tc.name, func(t *testing.T) {
			clearProviderEnv(t)
			t.Setenv("HOME", t.TempDir())
			dir := t.TempDir()
			_ = os.WriteFile(filepath.Join(dir, ".dendro.json"), []byte(strings.ReplaceAll(`{"context_window":CW}`, "CW", func() string {
				if tc.cw == 1023 {
					return "1023"
				}
				return "1024"
			}())), 0644)
			cfg, err := LoadFromDir(dir, FlagOverrides{})
			if tc.ok && (err != nil || cfg.ContextWindow != 1024 || cfg.ContextWindowSource != "config_file") {
				t.Fatalf("expected 1024 ok, got cfg=%+v err=%v", cfg, err)
			}
			if !tc.ok && err == nil {
				t.Fatal("expected error for json context_window 1023")
			}
		})

		t.Run("env_"+tc.name, func(t *testing.T) {
			clearProviderEnv(t)
			t.Setenv("HOME", t.TempDir())
			if tc.cw == 1023 {
				t.Setenv("DENDRO_CONTEXT_WINDOW", "1023")
			} else {
				t.Setenv("DENDRO_CONTEXT_WINDOW", "1024")
			}
			cfg, err := LoadFromDir(t.TempDir(), FlagOverrides{})
			if tc.ok && (err != nil || cfg.ContextWindow != 1024 || cfg.ContextWindowSource != "env") {
				t.Fatalf("expected 1024 ok, got cfg=%+v err=%v", cfg, err)
			}
			if !tc.ok && err == nil {
				t.Fatal("expected error for env context_window 1023")
			}
		})

		t.Run("flag_"+tc.name, func(t *testing.T) {
			clearProviderEnv(t)
			t.Setenv("HOME", t.TempDir())
			cfg, err := LoadFromDir(t.TempDir(), FlagOverrides{ContextWindow: tc.cw})
			if tc.ok && (err != nil || cfg.ContextWindow != 1024 || cfg.ContextWindowSource != "flag") {
				t.Fatalf("expected 1024 ok, got cfg=%+v err=%v", cfg, err)
			}
			if !tc.ok && err == nil {
				t.Fatal("expected error for flag context_window 1023")
			}
		})
	}

	// Budget tier boundary values: 12288, 12289, 32767, 32768
	if b := BudgetForContextWindow(12288); b.SchemaBatchSize != 8 || b.QueryMaxLimit != 25 || b.ReserveOutputTokens != 2048 {
		t.Fatalf("unexpected 12288 tier: %+v", b)
	}
	if b := BudgetForContextWindow(12289); b.SchemaBatchSize != 16 || b.QueryMaxLimit != 50 || b.ReserveOutputTokens != 2048 {
		t.Fatalf("unexpected 12289 tier: %+v", b)
	}
	if b := BudgetForContextWindow(32767); b.SchemaBatchSize != 16 || b.QueryMaxLimit != 50 || b.ReserveOutputTokens != 2048 {
		t.Fatalf("unexpected 32767 tier: %+v", b)
	}
	if b := BudgetForContextWindow(32768); b.SchemaBatchSize != 30 || b.QueryMaxLimit != 100 || b.ReserveOutputTokens != 2048 {
		t.Fatalf("unexpected 32768 tier: %+v", b)
	}

	// Unhyphenated phi3 / phi4 and granite prefix heuristics
	for _, m := range []string{"phi3", "phi4", "granite", "granite3.1"} {
		tokens, src := DefaultContextWindowForModel(m)
		if tokens != 8192 || src != "model_heuristic" {
			t.Fatalf("DefaultContextWindowForModel(%q) = (%d, %q), want (8192, model_heuristic)", m, tokens, src)
		}
	}
}

func TestStreamConfigPrecedence(t *testing.T) {
	// 1. Default is true even when .dendro.json omits "stream"
	clearProviderEnv(t)
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()
	cfgPath := filepath.Join(workDir, ".dendro.json")
	if err := os.WriteFile(cfgPath, []byte(`{"model":"m1"}`), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := LoadFromDir(workDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir: %v", err)
	}
	if !cfg.Stream {
		t.Fatalf("expected Stream=true when omitted in .dendro.json, got false")
	}

	// 2. .dendro.json "stream": false disables streaming
	if err := os.WriteFile(cfgPath, []byte(`{"stream":false}`), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err = LoadFromDir(workDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir: %v", err)
	}
	if cfg.Stream {
		t.Fatalf("expected Stream=false from .dendro.json, got true")
	}

	// 3. DENDRO_STREAM env var overrides config file (true/1/false/0, case-insensitive)
	for _, tc := range []struct {
		envVal string
		want   bool
	}{
		{"true", true},
		{"TRUE", true},
		{"1", true},
		{"false", false},
		{"FALSE", false},
		{"0", false},
	} {
		clearProviderEnv(t)
		t.Setenv("DENDRO_STREAM", tc.envVal)
		cfg, err = LoadFromDir(workDir, FlagOverrides{})
		if err != nil {
			t.Fatalf("LoadFromDir(DENDRO_STREAM=%q): %v", tc.envVal, err)
		}
		if cfg.Stream != tc.want {
			t.Fatalf("DENDRO_STREAM=%q: got Stream=%v, want %v", tc.envVal, cfg.Stream, tc.want)
		}
	}

	// Invalid DENDRO_STREAM returns error
	clearProviderEnv(t)
	t.Setenv("DENDRO_STREAM", "maybe")
	if _, err := LoadFromDir(workDir, FlagOverrides{}); err == nil {
		t.Fatal("expected error for invalid DENDRO_STREAM")
	}

	// 4. CLI flags (--stream / --no-stream) override DENDRO_STREAM and .dendro.json
	clearProviderEnv(t)
	t.Setenv("DENDRO_STREAM", "false")
	var opts FlagOverrides
	fs := flag.NewFlagSet("dendro", flag.ContinueOnError)
	BindFlags(fs, &opts)
	if err := fs.Parse([]string{"--stream"}); err != nil {
		t.Fatalf("parse --stream: %v", err)
	}
	cfg, err = LoadFromDir(workDir, opts)
	if err != nil {
		t.Fatalf("LoadFromDir(--stream): %v", err)
	}
	if !cfg.Stream {
		t.Fatalf("expected --stream to override DENDRO_STREAM=false")
	}

	clearProviderEnv(t)
	t.Setenv("DENDRO_STREAM", "true")
	opts = FlagOverrides{}
	fs = flag.NewFlagSet("dendro", flag.ContinueOnError)
	BindFlags(fs, &opts)
	if err := fs.Parse([]string{"--no-stream"}); err != nil {
		t.Fatalf("parse --no-stream: %v", err)
	}
	cfg, err = LoadFromDir(workDir, opts)
	if err != nil {
		t.Fatalf("LoadFromDir(--no-stream): %v", err)
	}
	if cfg.Stream {
		t.Fatalf("expected --no-stream to override DENDRO_STREAM=true")
	}

	// Check String() and LogValue() include stream
	if !strings.Contains(cfg.String(), "Stream=false") {
		t.Errorf("cfg.String() missing Stream=false: %s", cfg.String())
	}
	if !strings.Contains(cfg.LogValue().String(), "stream=false") {
		t.Errorf("cfg.LogValue() missing stream=false: %s", cfg.LogValue().String())
	}

	// 5. Conflicting/repeated CLI flags: last flag wins, and --stream=false disables streaming.
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"--stream", "--no-stream"}, false},
		{[]string{"--no-stream", "--stream"}, true},
		{[]string{"--stream=false"}, false},
		{[]string{"--no-stream=false"}, true},
	} {
		clearProviderEnv(t)
		var fOpts FlagOverrides
		ffs := flag.NewFlagSet("dendro", flag.ContinueOnError)
		BindFlags(ffs, &fOpts)
		if err := ffs.Parse(tc.args); err != nil {
			t.Fatalf("parse %v: %v", tc.args, err)
		}
		gotCfg, err := LoadFromDir(workDir, fOpts)
		if err != nil {
			t.Fatalf("LoadFromDir(%v): %v", tc.args, err)
		}
		if gotCfg.Stream != tc.want {
			t.Fatalf("args %v: got Stream=%v, want %v", tc.args, gotCfg.Stream, tc.want)
		}
	}
}

func TestConfigPathsAndWriteFileRoundTrip(t *testing.T) {
	clearProviderEnv(t)
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	globalPath, err := DefaultGlobalConfigPath()
	if err != nil {
		t.Fatalf("DefaultGlobalConfigPath failed: %v", err)
	}
	wantGlobal := filepath.Join(homeDir, ".config", "dendro", "config.json")
	if globalPath != wantGlobal {
		t.Fatalf("DefaultGlobalConfigPath = %q, want %q", globalPath, wantGlobal)
	}

	workDir := t.TempDir()
	localPath := LocalConfigPath(workDir)
	wantLocal := filepath.Join(workDir, ".dendro.json")
	if localPath != wantLocal {
		t.Fatalf("LocalConfigPath = %q, want %q", localPath, wantLocal)
	}

	streamFalse := false
	fc := FileConfig{
		BaseURL:        "http://127.0.0.1:8080/v1/",
		Model:          "phi-4-mini",
		APIKey:         "secret-roundtrip-key",
		TimeoutSeconds: 45,
		MaxTurns:       8,
		ContextWindow:  16384,
		Stream:         &streamFalse,
	}
	if err := WriteFile(globalPath, fc); err != nil {
		t.Fatalf("WriteFile(globalPath) failed: %v", err)
	}

	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("ReadFile(globalPath) failed: %v", err)
	}
	if !strings.HasSuffix(string(raw), "\n") {
		t.Fatalf("expected trailing newline in written config JSON: %q", string(raw))
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(globalPath)
		if err != nil {
			t.Fatalf("Stat(globalPath) failed: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected 0600 permissions on config file, got %04o", perm)
		}
		dirInfo, err := os.Stat(filepath.Dir(globalPath))
		if err != nil {
			t.Fatalf("Stat(parent dir) failed: %v", err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Fatalf("expected 0700 permissions on config dir, got %04o", perm)
		}
	}

	// LoadFromDir from an empty workDir should resolve DefaultGlobalConfigPath.
	cfg, err := LoadFromDir(workDir, FlagOverrides{})
	if err != nil {
		t.Fatalf("LoadFromDir failed: %v", err)
	}
	if cfg.ConfigPath != globalPath {
		t.Fatalf("ConfigPath = %q, want %q", cfg.ConfigPath, globalPath)
	}
	if cfg.BaseURL != "http://127.0.0.1:8080/v1" ||
		cfg.Model != "phi-4-mini" ||
		cfg.APIKey != "secret-roundtrip-key" ||
		cfg.Timeout != 45*time.Second ||
		cfg.MaxTurns != 8 ||
		cfg.ContextWindow != 16384 ||
		cfg.Stream {
		t.Fatalf("round-trip LoadFromDir mismatch: %+v", cfg)
	}

	// Optional unset fields stay omitted via omitempty.
	minimalPath := filepath.Join(t.TempDir(), "minimal.json")
	if err := WriteFile(minimalPath, FileConfig{BaseURL: "http://localhost:11434/v1", Model: "m1"}); err != nil {
		t.Fatalf("WriteFile(minimalPath) failed: %v", err)
	}
	minRaw, err := os.ReadFile(minimalPath)
	if err != nil {
		t.Fatalf("ReadFile(minimalPath) failed: %v", err)
	}
	for _, omittedKey := range []string{"api_key", "timeout_seconds", "max_turns", "context_window", "stream"} {
		if strings.Contains(string(minRaw), omittedKey) {
			t.Fatalf("expected %q to be omitted when unset, got:\n%s", omittedKey, string(minRaw))
		}
	}

	// Overwriting an existing 0644 file enforces 0600 permissions and leaves no temp files.
	overwriteDir := t.TempDir()
	overwritePath := filepath.Join(overwriteDir, ".dendro.json")
	if err := os.WriteFile(overwritePath, []byte(`{"base_url":"http://old.example/v1"}`), 0o644); err != nil {
		t.Fatalf("seed overwrite file: %v", err)
	}
	if err := WriteFile(overwritePath, FileConfig{BaseURL: "http://localhost:11434/v1", Model: "m2"}); err != nil {
		t.Fatalf("WriteFile overwrite failed: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(overwritePath)
		if err != nil {
			t.Fatalf("Stat(overwritePath) failed: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected 0600 permissions after overwrite, got %04o", perm)
		}
	}
	entries, err := os.ReadDir(overwriteDir)
	if err != nil {
		t.Fatalf("ReadDir(overwriteDir) failed: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".dendro-config-") {
			t.Fatalf("unexpected leftover temp file %q", entry.Name())
		}
	}
}

func TestWriteFileValidationErrors(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		path string
		fc   FileConfig
	}{
		{"empty_path", "   ", FileConfig{BaseURL: "http://localhost:11434/v1"}},
		{"empty_base_url", filepath.Join(dir, "a.json"), FileConfig{BaseURL: "   "}},
		{"slash_only_base_url", filepath.Join(dir, "b.json"), FileConfig{BaseURL: "///"}},
		{"negative_timeout", filepath.Join(dir, "c.json"), FileConfig{BaseURL: "http://localhost:11434/v1", TimeoutSeconds: -1}},
		{"negative_max_turns", filepath.Join(dir, "d.json"), FileConfig{BaseURL: "http://localhost:11434/v1", MaxTurns: -1}},
		{"negative_context_window", filepath.Join(dir, "e.json"), FileConfig{BaseURL: "http://localhost:11434/v1", ContextWindow: -10}},
		{"too_small_context_window", filepath.Join(dir, "f.json"), FileConfig{BaseURL: "http://localhost:11434/v1", ContextWindow: 512}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := WriteFile(tc.path, tc.fc); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
		})
	}
}

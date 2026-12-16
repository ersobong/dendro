package config

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Default constants for public, local-first configuration.
const (
	DefaultBaseURL       = "http://localhost:11434/v1"
	DefaultModel         = "ggml-org/gpt-oss-20b-GGUF:mxfp4"
	DefaultAPIKey        = "local-key"
	DefaultTimeout       = 180 * time.Second
	DefaultMaxTurns      = 12
	DefaultContextWindow = 65536
	SmallContextWindow   = 8192
	MinContextWindow     = 1024
	DefaultStream        = true
)

// Config holds resolved runtime and LLM provider configuration values.
type Config struct {
	BaseURL             string
	Model               string
	APIKey              string `json:"-"`
	Timeout             time.Duration
	MaxTurns            int
	NoLLM               bool
	JSONOutput          bool
	Plain               bool
	Stream              bool
	ConfigPath          string
	ContextWindow       int
	ContextWindowSource string
}

// LogValue returns a slog.Value with APIKey redacted.
func (c Config) LogValue() slog.Value {
	redacted := ""
	if c.APIKey != "" {
		redacted = "[REDACTED]"
	}
	return slog.GroupValue(
		slog.String("base_url", c.BaseURL),
		slog.String("model", c.Model),
		slog.String("api_key", redacted),
		slog.Duration("timeout", c.Timeout),
		slog.Int("max_turns", c.MaxTurns),
		slog.Bool("no_llm", c.NoLLM),
		slog.Bool("json_output", c.JSONOutput),
		slog.Bool("plain", c.Plain),
		slog.Bool("stream", c.Stream),
		slog.String("config_path", c.ConfigPath),
		slog.Int("context_window", c.ContextWindow),
	)
}

// String returns a human-readable representation with APIKey redacted.
func (c Config) String() string {
	redacted := ""
	if c.APIKey != "" {
		redacted = "[REDACTED]"
	}
	return fmt.Sprintf(
		"BaseURL=%s Model=%s APIKey=%s Timeout=%s MaxTurns=%d NoLLM=%t JSONOutput=%t Plain=%t Stream=%t ConfigPath=%s ContextWindow=%d",
		c.BaseURL, c.Model, redacted, c.Timeout, c.MaxTurns, c.NoLLM, c.JSONOutput, c.Plain, c.Stream, c.ConfigPath, c.ContextWindow,
	)
}

// FlagOverrides holds values parsed from CLI flags.
type FlagOverrides struct {
	BaseURL       string
	Model         string
	APIKey        string
	Timeout       time.Duration
	MaxTurns      int
	NoLLM         bool
	JSONOutput    bool
	Plain         bool
	Stream        *bool
	ConfigPath    string
	ContextWindow int
}

// BindFlags binds CLI flags to FlagOverrides on the provided FlagSet.
func BindFlags(fs *flag.FlagSet, opts *FlagOverrides) {
	fs.StringVar(&opts.BaseURL, "base-url", "", "Base URL for the OpenAI-compatible LLM API")
	fs.StringVar(&opts.Model, "model", "", "Model identifier to use")
	fs.StringVar(&opts.APIKey, "api-key", "", "API key for the LLM API")
	fs.DurationVar(&opts.Timeout, "timeout", 0, "HTTP timeout for LLM requests")
	fs.IntVar(&opts.MaxTurns, "max-turns", 0, "Maximum tool-calling turns per query")
	fs.BoolVar(&opts.NoLLM, "no-llm", false, "Disable LLM usage for deterministic-only inspection")
	fs.BoolVar(&opts.JSONOutput, "json", false, "Emit machine-readable JSON output")
	fs.BoolVar(&opts.Plain, "plain", false, "Force plain-text REPL instead of TUI for chat")
	fs.BoolFunc("stream", "Enable token-by-token streaming in interactive TUI chat (default true)", func(s string) error {
		v, err := strconv.ParseBool(s)
		if err != nil {
			return err
		}
		opts.Stream = &v
		return nil
	})
	fs.BoolFunc("no-stream", "Disable token-by-token streaming in interactive TUI chat", func(s string) error {
		v, err := strconv.ParseBool(s)
		if err != nil {
			return err
		}
		inv := !v
		opts.Stream = &inv
		return nil
	})
	fs.StringVar(&opts.ConfigPath, "config", "", "Path to explicit JSON configuration file")
	fs.IntVar(&opts.ContextWindow, "context-window", 0, "Maximum context window in tokens (0 = auto-detect)")
}

// Load loads configuration using the current working directory.
func Load(opts FlagOverrides) (Config, error) {
	wd, err := os.Getwd()
	if err != nil {
		return Config{}, err
	}
	return LoadFromDir(wd, opts)
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if val, ok := os.LookupEnv(k); ok {
			if trimmed := strings.TrimSpace(val); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func parsePositiveIntEnv(key string) (int, bool, error) {
	val, ok := os.LookupEnv(key)
	if !ok {
		return 0, false, nil
	}
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return 0, false, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n <= 0 {
		return 0, false, fmt.Errorf("invalid %s=%q: must be a positive integer", key, val)
	}
	return n, true, nil
}

func parsePositiveIntEnvFirst(keys ...string) (int, bool, error) {
	for _, key := range keys {
		val, ok := os.LookupEnv(key)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			continue
		}
		n, err := strconv.Atoi(trimmed)
		if err != nil || n <= 0 {
			return 0, false, fmt.Errorf("invalid %s=%q: must be a positive integer", key, val)
		}
		return n, true, nil
	}
	return 0, false, nil
}

func parseBoolEnv(key string) (bool, bool, error) {
	val, ok := os.LookupEnv(key)
	if !ok {
		return false, false, nil
	}
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return false, false, nil
	}
	switch strings.ToLower(trimmed) {
	case "true", "1":
		return true, true, nil
	case "false", "0":
		return false, true, nil
	default:
		return false, false, fmt.Errorf("invalid %s=%q: must be true, false, 1, or 0", key, val)
	}
}

// LoadFromDir loads configuration using workDir for local .dendro.json discovery.
// Precedence: built-in defaults -> config file -> env vars -> CLI flags.
func LoadFromDir(workDir string, opts FlagOverrides) (Config, error) {
	cfg := Config{
		BaseURL:  DefaultBaseURL,
		Model:    DefaultModel,
		APIKey:   DefaultAPIKey,
		Timeout:  DefaultTimeout,
		MaxTurns: DefaultMaxTurns,
		Stream:   DefaultStream,
	}

	explicitPath := strings.TrimSpace(opts.ConfigPath)
	var candidatePaths []string
	if explicitPath != "" {
		candidatePaths = []string{explicitPath}
	} else {
		candidatePaths = append(candidatePaths, filepath.Join(workDir, ".dendro.json"))
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidatePaths = append(candidatePaths, filepath.Join(home, ".config", "dendro", "config.json"))
		}
	}

	for _, p := range candidatePaths {
		data, err := os.ReadFile(p)
		if err != nil {
			if explicitPath != "" || !errors.Is(err, os.ErrNotExist) {
				return Config{}, fmt.Errorf("failed to read config file %s: %w", p, err)
			}
			continue
		}

		type jsonCfg struct {
			BaseURL        string `json:"base_url"`
			Model          string `json:"model"`
			APIKey         string `json:"api_key"`
			TimeoutSeconds int    `json:"timeout_seconds"`
			MaxTurns       int    `json:"max_turns"`
			ContextWindow  int    `json:"context_window"`
			Stream         *bool  `json:"stream"`
		}
		var jc jsonCfg
		if err := json.Unmarshal(data, &jc); err != nil {
			return Config{}, fmt.Errorf("invalid config file %s: %w", p, err)
		}
		if jc.TimeoutSeconds < 0 {
			return Config{}, fmt.Errorf("invalid timeout_seconds=%d in %s: must be non-negative", jc.TimeoutSeconds, p)
		}
		if jc.MaxTurns < 0 {
			return Config{}, fmt.Errorf("invalid max_turns=%d in %s: must be non-negative", jc.MaxTurns, p)
		}
		if jc.ContextWindow < 0 || (jc.ContextWindow > 0 && jc.ContextWindow < MinContextWindow) {
			return Config{}, fmt.Errorf("invalid context_window=%d in %s: must be 0 or >= %d", jc.ContextWindow, p, MinContextWindow)
		}

		if v := strings.TrimSpace(jc.BaseURL); v != "" {
			cfg.BaseURL = v
		}
		if v := strings.TrimSpace(jc.Model); v != "" {
			cfg.Model = v
		}
		if v := strings.TrimSpace(jc.APIKey); v != "" {
			cfg.APIKey = v
		}
		if jc.TimeoutSeconds > 0 {
			cfg.Timeout = time.Duration(jc.TimeoutSeconds) * time.Second
		}
		if jc.MaxTurns > 0 {
			cfg.MaxTurns = jc.MaxTurns
		}
		if jc.ContextWindow > 0 {
			cfg.ContextWindow = jc.ContextWindow
			cfg.ContextWindowSource = "config_file"
		}
		if jc.Stream != nil {
			cfg.Stream = *jc.Stream
		}
		cfg.ConfigPath = p
		break
	}

	// Environment variables (DENDRO_* takes precedence over OPENAI_*).
	if v := firstNonEmptyEnv("DENDRO_BASE_URL", "OPENAI_BASE_URL"); v != "" {
		cfg.BaseURL = v
	}
	if v := firstNonEmptyEnv("DENDRO_MODEL", "OPENAI_MODEL"); v != "" {
		cfg.Model = v
	}
	if v := firstNonEmptyEnv("DENDRO_API_KEY", "OPENAI_API_KEY"); v != "" {
		cfg.APIKey = v
	}
	if sec, ok, err := parsePositiveIntEnv("DENDRO_TIMEOUT_SECONDS"); err != nil {
		return Config{}, err
	} else if ok {
		cfg.Timeout = time.Duration(sec) * time.Second
	}
	if mt, ok, err := parsePositiveIntEnv("DENDRO_MAX_TURNS"); err != nil {
		return Config{}, err
	} else if ok {
		cfg.MaxTurns = mt
	}
	if cw, ok, err := parsePositiveIntEnvFirst("DENDRO_CONTEXT_WINDOW", "OPENAI_CONTEXT_WINDOW"); err != nil {
		return Config{}, err
	} else if ok {
		if cw < MinContextWindow {
			return Config{}, fmt.Errorf("invalid context_window=%d from environment: must be >= %d", cw, MinContextWindow)
		}
		cfg.ContextWindow = cw
		cfg.ContextWindowSource = "env"
	}
	if streamVal, ok, err := parseBoolEnv("DENDRO_STREAM"); err != nil {
		return Config{}, err
	} else if ok {
		cfg.Stream = streamVal
	}

	// CLI flag overrides.
	if opts.Timeout < 0 {
		return Config{}, fmt.Errorf("invalid --timeout=%s: must be non-negative", opts.Timeout)
	}
	if opts.MaxTurns < 0 {
		return Config{}, fmt.Errorf("invalid --max-turns=%d: must be non-negative", opts.MaxTurns)
	}
	if opts.ContextWindow < 0 || (opts.ContextWindow > 0 && opts.ContextWindow < MinContextWindow) {
		return Config{}, fmt.Errorf("invalid --context-window=%d: must be 0 or >= %d", opts.ContextWindow, MinContextWindow)
	}
	if v := strings.TrimSpace(opts.BaseURL); v != "" {
		cfg.BaseURL = v
	} else if opts.BaseURL != "" {
		return Config{}, errors.New("base_url cannot be empty")
	}
	if v := strings.TrimSpace(opts.Model); v != "" {
		cfg.Model = v
	}
	if v := strings.TrimSpace(opts.APIKey); v != "" {
		cfg.APIKey = v
	}
	if opts.Timeout > 0 {
		cfg.Timeout = opts.Timeout
	}
	if opts.MaxTurns > 0 {
		cfg.MaxTurns = opts.MaxTurns
	}
	if opts.ContextWindow > 0 {
		cfg.ContextWindow = opts.ContextWindow
		cfg.ContextWindowSource = "flag"
	}
	if opts.NoLLM {
		cfg.NoLLM = true
	}
	if opts.JSONOutput {
		cfg.JSONOutput = true
	}
	if opts.Plain {
		cfg.Plain = true
	}
	if opts.Stream != nil {
		cfg.Stream = *opts.Stream
	}

	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if cfg.BaseURL == "" {
		return Config{}, errors.New("base_url cannot be empty")
	}

	return cfg, nil
}

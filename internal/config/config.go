package config

import (
	"encoding/json"

	"flag"
	"fmt"

	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Default constants
const (
	DefaultBaseURL  = "http://localhost:11434/v1"
	DefaultModel    = "ggml-org/gpt-oss-20b-GGUF:mxfp4"
	DefaultAPIKey   = "local-key"
	DefaultTimeout  = 180 * time.Second
	DefaultMaxTurns = 12
)

// Config holds configuration values.
type Config struct {
	BaseURL    string
	Model      string
	APIKey     string
	Timeout    time.Duration
	MaxTurns   int
	NoLLM      bool
	JSONOutput bool
	ConfigPath string
}

// FlagOverrides holds values from CLI flags.
type FlagOverrides struct {
	BaseURL    string
	Model      string
	APIKey     string
	Timeout    time.Duration
	MaxTurns   int
	NoLLM      bool
	JSONOutput bool
	ConfigPath string
}

// BindFlags binds CLI flags to FlagOverrides.
func BindFlags(fs *flag.FlagSet, opts *FlagOverrides) {
	fs.StringVar(&opts.BaseURL, "base-url", "", "Base URL for the LLM API")
	fs.StringVar(&opts.Model, "model", "", "Model to use")
	fs.StringVar(&opts.APIKey, "api-key", "", "API key for the LLM API")
	fs.DurationVar(&opts.Timeout, "timeout", 0, "Timeout for LLM requests")
	fs.IntVar(&opts.MaxTurns, "max-turns", 0, "Maximum number of turns")
	fs.BoolVar(&opts.NoLLM, "no-llm", false, "Disable LLM usage")
	fs.BoolVar(&opts.JSONOutput, "json", false, "Output JSON")
	fs.StringVar(&opts.ConfigPath, "config", "", "Path to config file")
}

// Load loads configuration using current working directory.
func Load(opts FlagOverrides) (Config, error) {
	wd, err := os.Getwd()
	if err != nil {
		return Config{}, err
	}
	return LoadFromDir(wd, opts)
}

// LoadFromDir loads configuration from the specified working directory.
func LoadFromDir(workDir string, opts FlagOverrides) (Config, error) {
	cfg := Config{
		BaseURL:    DefaultBaseURL,
		Model:      DefaultModel,
		APIKey:     DefaultAPIKey,
		Timeout:    DefaultTimeout,
		MaxTurns:   DefaultMaxTurns,
		NoLLM:      false,
		JSONOutput: false,
	}

	// Determine config file path
	var configPath string
	// Trim whitespace from ConfigPath
	opts.ConfigPath = strings.TrimSpace(opts.ConfigPath)
	if opts.ConfigPath != "" {
		configPath = opts.ConfigPath
	} else {
		// try workDir/.dendro.json
		if _, err := os.Stat(filepath.Join(workDir, ".dendro.json")); err == nil {
			configPath = filepath.Join(workDir, ".dendro.json")
		} else {
			// try $HOME/.config/dendro/config.json
			home, err := os.UserHomeDir()
			if err == nil {
				configPath = filepath.Join(home, ".config", "dendro", "config.json")
			}
		}
	}

	// Load from config file if exists
	if configPath != "" {
		data, err := os.ReadFile(configPath)
		if err != nil {
			if opts.ConfigPath != "" {
				return Config{}, fmt.Errorf("failed to read config file %s: %w", configPath, err)
			}
			// ignore missing file
		} else {
			type jsonCfg struct {
				BaseURL        string `json:"base_url"`
				Model          string `json:"model"`
				APIKey         string `json:"api_key"`
				TimeoutSeconds int    `json:"timeout_seconds"`
				MaxTurns       int    `json:"max_turns"`
			}
			var jc jsonCfg
			if err := json.Unmarshal(data, &jc); err != nil {
				return Config{}, fmt.Errorf("invalid config file %s: %w", configPath, err)
			}
			if jc.BaseURL != "" {
				cfg.BaseURL = jc.BaseURL
			}
			if jc.Model != "" {
				cfg.Model = jc.Model
			}
			if jc.APIKey != "" {
				cfg.APIKey = jc.APIKey
			}
			if jc.TimeoutSeconds != 0 {
				cfg.Timeout = time.Duration(jc.TimeoutSeconds) * time.Second
			}
			if jc.MaxTurns != 0 {
				cfg.MaxTurns = jc.MaxTurns
			}
			cfg.ConfigPath = configPath
		}
	}

	// Environment variables
	// Environment variables
	if val, ok := os.LookupEnv("DENDRO_BASE_URL"); ok {
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			cfg.BaseURL = trimmed
		}
	} else if val, ok := os.LookupEnv("OPENAI_BASE_URL"); ok {
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			cfg.BaseURL = trimmed
		}
	}
	if val, ok := os.LookupEnv("DENDRO_MODEL"); ok {
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			cfg.Model = trimmed
		}
	} else if val, ok := os.LookupEnv("OPENAI_MODEL"); ok {
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			cfg.Model = trimmed
		}
	}
	if val, ok := os.LookupEnv("DENDRO_API_KEY"); ok {
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			cfg.APIKey = trimmed
		}
	} else if val, ok := os.LookupEnv("OPENAI_API_KEY"); ok {
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			cfg.APIKey = trimmed
		}
	}
	if val, ok := os.LookupEnv("DENDRO_TIMEOUT_SECONDS"); ok {
		if sec, err := strconv.Atoi(val); err == nil && sec > 0 {
			cfg.Timeout = time.Duration(sec) * time.Second
		}
	}
	if val, ok := os.LookupEnv("DENDRO_MAX_TURNS"); ok {
		if mt, err := strconv.Atoi(val); err == nil && mt > 0 {
			cfg.MaxTurns = mt
		}
	}

	// CLI flag overrides
	if opts.BaseURL != "" {
		cfg.BaseURL = opts.BaseURL
	}
	if opts.Model != "" {
		cfg.Model = opts.Model
	}
	if opts.APIKey != "" {
		cfg.APIKey = opts.APIKey
	}
	if opts.Timeout != 0 {
		cfg.Timeout = opts.Timeout
	}
	if opts.MaxTurns != 0 {
		cfg.MaxTurns = opts.MaxTurns
	}
	if opts.NoLLM {
		cfg.NoLLM = true
	}
	if opts.JSONOutput {
		cfg.JSONOutput = true
	}

	// Trim whitespace and trailing slash from BaseURL
	cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")

	return cfg, nil
}

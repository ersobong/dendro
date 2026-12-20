package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/ersobong/dendro/internal/config"
	"github.com/ersobong/dendro/internal/llm"
)

const defaultInitDiscoveryTimeout = 30 * time.Second

type initOptions struct {
	Local bool
	Yes   bool
	Force bool
}

type initJSONOutput struct {
	Path           string `json:"path"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	APIKey         string `json:"api_key,omitempty"`
	Stream         bool   `json:"stream"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	MaxTurns       int    `json:"max_turns,omitempty"`
	ContextWindow  int    `json:"context_window,omitempty"`
}

func runInit(ctx context.Context, pos []string, overrides config.FlagOverrides, initOpts initOptions, stdin io.Reader, stdout, stderr io.Writer, loopbackFn func(string) bool) error {
	if loopbackFn == nil {
		loopbackFn = isLoopbackURL
	}
	if len(pos) > 1 {
		return fmt.Errorf("init accepts no positional arguments, got %d", len(pos)-1)
	}
	if overrides.NoLLM {
		return errors.New("--no-llm cannot be used with 'init'")
	}
	if overrides.Plain {
		return errors.New("--plain can only be used with 'chat'")
	}
	if overrides.Timeout < 0 {
		return fmt.Errorf("invalid --timeout=%s: must be non-negative", overrides.Timeout)
	}
	if overrides.Timeout > 0 && overrides.Timeout < time.Second {
		return fmt.Errorf("invalid --timeout=%s: must be at least 1s", overrides.Timeout)
	}
	if overrides.MaxTurns < 0 {
		return fmt.Errorf("invalid --max-turns=%d: must be non-negative", overrides.MaxTurns)
	}
	if overrides.ContextWindow < 0 || (overrides.ContextWindow > 0 && overrides.ContextWindow < config.MinContextWindow) {
		return fmt.Errorf("invalid --context-window=%d: must be 0 or >= %d", overrides.ContextWindow, config.MinContextWindow)
	}

	targetPath, err := resolveInitTargetPath(overrides.ConfigPath, initOpts.Local)
	if err != nil {
		return err
	}

	exists := false
	if info, statErr := os.Stat(targetPath); statErr == nil {
		if info.IsDir() {
			return fmt.Errorf("target config path %s is a directory", targetPath)
		}
		exists = true
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("failed to inspect target config path %s: %w", targetPath, statErr)
	}

	if exists && !initOpts.Force && initOpts.Yes {
		return fmt.Errorf("config file %s already exists; pass --force to overwrite", targetPath)
	}

	if stdin == nil {
		stdin = strings.NewReader("")
	}
	reader := bufio.NewReader(stdin)
	promptOut := stdout
	if overrides.JSONOutput {
		promptOut = stderr
	}

	if exists && !initOpts.Force {
		overwrite, promptErr := promptYesNo(reader, promptOut, fmt.Sprintf("Config file %s already exists. Overwrite? [y/N]: ", targetPath), false)
		if promptErr != nil {
			return promptErr
		}
		if !overwrite {
			if overrides.JSONOutput {
				abortOut := struct {
					Aborted bool   `json:"aborted"`
					Path    string `json:"path"`
				}{
					Aborted: true,
					Path:    targetPath,
				}
				b, marshalErr := json.MarshalIndent(abortOut, "", "  ")
				if marshalErr != nil {
					return fmt.Errorf("failed to marshal abort JSON: %w", marshalErr)
				}
				fmt.Fprintln(stdout, string(b))
				return nil
			}
			fmt.Fprintf(promptOut, "Aborted; existing configuration at %s left unchanged.\n", targetPath)
			return nil
		}
	}

	baseURL, err := resolveInitBaseURL(reader, promptOut, overrides.BaseURL, initOpts.Yes)
	if err != nil {
		return err
	}

	loopback := loopbackFn(baseURL)
	flagKey := strings.TrimSpace(overrides.APIKey)
	envKey := config.FirstNonEmptyEnv("DENDRO_API_KEY", "OPENAI_API_KEY")

	runtimeAPIKey := flagKey
	if runtimeAPIKey == "" {
		runtimeAPIKey = envKey
	}

	enteredKey := false
	if loopback {
		if runtimeAPIKey == "" {
			runtimeAPIKey = config.DefaultAPIKey
		}
	} else if runtimeAPIKey == "" && !initOpts.Yes {
		k, readErr := promptSecretLine(stdin, reader, promptOut, "API key for remote endpoint (optional, press Enter to skip): ")
		if readErr != nil {
			return readErr
		}
		if k != "" {
			runtimeAPIKey = k
			enteredKey = true
		}
	}

	if !loopback && strings.HasPrefix(strings.ToLower(baseURL), "http://") && runtimeAPIKey != "" {
		fmt.Fprintf(stderr, "warning: sending Bearer API key over unencrypted http:// to non-loopback endpoint %s\n", baseURL)
	}

	timeout, err := resolveInitDiscoveryTimeout(overrides.Timeout)
	if err != nil {
		return err
	}
	client := llm.NewClient(config.Config{
		BaseURL: baseURL,
		APIKey:  runtimeAPIKey,
		Timeout: timeout,
	})

	models, err := client.ListModels(ctx)
	if err != nil {
		safeErr := redactSecret(err.Error(), runtimeAPIKey)
		var statusErr *llm.HTTPStatusError
		if errors.As(err, &statusErr) && (statusErr.StatusCode == http.StatusUnauthorized || statusErr.StatusCode == http.StatusForbidden) {
			return fmt.Errorf("authentication failed (HTTP %d) querying %s/models: supply a valid API key with --api-key or DENDRO_API_KEY (%s)", statusErr.StatusCode, baseURL, safeErr)
		}
		return fmt.Errorf("failed to discover models from %s/models: %s", baseURL, safeErr)
	}

	selectedModel, err := selectInitModel(reader, promptOut, stderr, baseURL, overrides.Model, initOpts.Yes, models)
	if err != nil {
		return err
	}

	fileAPIKey, err := resolveInitFileAPIKey(reader, promptOut, stderr, loopback, initOpts.Yes, flagKey, envKey, runtimeAPIKey, enteredKey)
	if err != nil {
		return err
	}

	streamVal := config.DefaultStream
	if overrides.Stream != nil {
		streamVal = *overrides.Stream
	}

	fc := config.FileConfig{
		BaseURL: baseURL,
		Model:   selectedModel,
		APIKey:  fileAPIKey,
		Stream:  &streamVal,
	}
	if overrides.Timeout > 0 {
		fc.TimeoutSeconds = int(overrides.Timeout.Round(time.Second) / time.Second)
	}
	if overrides.MaxTurns > 0 {
		fc.MaxTurns = overrides.MaxTurns
	}
	if overrides.ContextWindow > 0 {
		fc.ContextWindow = overrides.ContextWindow
	}

	if err := config.WriteFile(targetPath, fc); err != nil {
		return err
	}

	if overrides.JSONOutput {
		out := initJSONOutput{
			Path:           targetPath,
			BaseURL:        fc.BaseURL,
			Model:          fc.Model,
			Stream:         streamVal,
			TimeoutSeconds: fc.TimeoutSeconds,
			MaxTurns:       fc.MaxTurns,
			ContextWindow:  fc.ContextWindow,
		}
		if fc.APIKey != "" {
			out.APIKey = "[REDACTED]"
		}
		b, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal init JSON: %w", err)
		}
		fmt.Fprintln(stdout, string(b))
		return nil
	}

	fmt.Fprintf(stdout, "Configuration saved to %s\n", targetPath)
	fmt.Fprintf(stdout, "  Base URL: %s\n", fc.BaseURL)
	fmt.Fprintf(stdout, "  Model:    %s\n", fc.Model)
	fmt.Fprintf(stdout, "  Stream:   %t\n", streamVal)
	fmt.Fprintln(stdout, "Next step: dendro chat <path>")
	return nil
}

func resolveInitTargetPath(configPath string, local bool) (string, error) {
	explicit := strings.TrimSpace(configPath)
	if local && explicit != "" {
		return "", errors.New("--local and --config cannot be used together")
	}
	if explicit != "" {
		return explicit, nil
	}
	if local {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("failed to resolve working directory: %w", err)
		}
		return config.LocalConfigPath(wd), nil
	}
	return config.DefaultGlobalConfigPath()
}

func resolveInitDiscoveryTimeout(flagTimeout time.Duration) (time.Duration, error) {
	if flagTimeout > 0 {
		return flagTimeout, nil
	}
	if val, ok := os.LookupEnv("DENDRO_TIMEOUT_SECONDS"); ok {
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			sec, err := strconv.Atoi(trimmed)
			if err != nil || sec <= 0 {
				return 0, fmt.Errorf("invalid DENDRO_TIMEOUT_SECONDS=%q: must be a positive integer", val)
			}
			return time.Duration(sec) * time.Second, nil
		}
	}
	return defaultInitDiscoveryTimeout, nil
}

func resolveInitBaseURL(reader *bufio.Reader, promptOut io.Writer, flagBaseURL string, yes bool) (string, error) {
	raw := strings.TrimSpace(flagBaseURL)
	if raw == "" {
		if flagBaseURL != "" {
			return "", errors.New("base_url cannot be empty")
		}
		envURL := config.FirstNonEmptyEnv("DENDRO_BASE_URL", "OPENAI_BASE_URL")
		if yes {
			if envURL != "" {
				raw = envURL
			} else {
				raw = config.DefaultBaseURL
			}
		} else {
			fmt.Fprintln(promptOut, "Local OpenAI-compatible endpoint examples:")
			fmt.Fprintln(promptOut, "  - Ollama:        http://localhost:11434/v1")
			fmt.Fprintln(promptOut, "  - LM Studio:     http://localhost:1234/v1")
			fmt.Fprintln(promptOut, "  - llama-server:  http://localhost:8080/v1")
			fmt.Fprintln(promptOut, "  - Foundry Local: run \"foundry service status\"")
			defaultURL := envURL
			if defaultURL == "" {
				defaultURL = config.DefaultBaseURL
			}
			line, err := promptLine(reader, promptOut, fmt.Sprintf("Base URL [%s]: ", defaultURL))
			if err != nil {
				return "", err
			}
			if line == "" {
				raw = defaultURL
			} else {
				raw = line
			}
		}
	}
	return validateAndNormalizeBaseURL(raw)
}

func validateAndNormalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", errors.New("base_url cannot be empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid base URL %q: %w", raw, err)
	}
	if u.User != nil {
		return "", errors.New("invalid base URL: embedded credentials are not allowed; use --api-key or DENDRO_API_KEY")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("invalid base URL %q: scheme must be http or https", raw)
	}
	if strings.TrimSpace(u.Host) == "" || strings.TrimSpace(u.Hostname()) == "" {
		return "", fmt.Errorf("invalid base URL %q: host cannot be empty", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("invalid base URL: query strings and fragments are not supported")
	}
	return trimmed, nil
}

func isLoopbackURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.TrimSpace(u.Hostname())
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func resolveInitFileAPIKey(reader *bufio.Reader, promptOut, stderr io.Writer, loopback, yes bool, flagKey, envKey, runtimeAPIKey string, enteredKey bool) (string, error) {
	if loopback {
		if flagKey != "" {
			return flagKey, nil
		}
		return config.DefaultAPIKey, nil
	}

	if yes {
		// Never copy DENDRO_API_KEY / OPENAI_API_KEY into plaintext JSON for remote endpoints.
		if flagKey != "" {
			fmt.Fprintln(stderr, "warning: writing --api-key in plaintext to config file (and CLI flags may be visible in shell history); prefer DENDRO_API_KEY at runtime")
		}
		return flagKey, nil
	}

	if flagKey != "" || enteredKey {
		candidate := flagKey
		if candidate == "" {
			candidate = runtimeAPIKey
		}
		fmt.Fprintln(promptOut, "Warning: storing an API key in plaintext on disk is discouraged; prefer setting DENDRO_API_KEY at runtime.")
		omit, err := promptYesNo(reader, promptOut, "Omit api_key from the saved config file? [Y/n]: ", true)
		if err != nil {
			return "", err
		}
		if omit {
			return "", nil
		}
		return candidate, nil
	}

	if envKey != "" {
		fmt.Fprintln(promptOut, "Using API key from environment; omitting api_key from config file.")
	}
	return "", nil
}

func selectInitModel(reader *bufio.Reader, promptOut, stderr io.Writer, baseURL, flagModel string, yes bool, models []llm.ModelInfo) (string, error) {
	if explicit := strings.TrimSpace(flagModel); explicit != "" {
		found := false
		for _, m := range models {
			if m.ID == explicit {
				found = true
				break
			}
		}
		if !found {
			fmt.Fprintf(stderr, "warning: model %q was not found in %s/models response\n", explicit, baseURL)
		}
		return explicit, nil
	}

	if yes {
		if len(models) == 0 {
			return "", fmt.Errorf("no models returned by %s/models; specify a model explicitly with --model", baseURL)
		}
		return models[0].ID, nil
	}

	if len(models) == 0 {
		fmt.Fprintln(promptOut, "No models returned by /models. Enter a model name manually (e.g., phi-4-mini).")
		name, err := promptLine(reader, promptOut, "Model name: ")
		if err != nil {
			return "", err
		}
		if name == "" {
			return "", errors.New("model name cannot be empty")
		}
		return name, nil
	}

	fmt.Fprintln(promptOut, "Discovered models:")
	for i, m := range models {
		if m.ContextWindow > 0 {
			fmt.Fprintf(promptOut, "  %d. %s (context_window: %d)\n", i+1, m.ID, m.ContextWindow)
		} else {
			fmt.Fprintf(promptOut, "  %d. %s\n", i+1, m.ID)
		}
	}

	choice, err := promptLine(reader, promptOut, "Select model [1] (number or custom model name): ")
	if err != nil {
		return "", err
	}
	if choice == "" {
		return models[0].ID, nil
	}
	if idx, convErr := strconv.Atoi(choice); convErr == nil {
		if idx < 1 || idx > len(models) {
			return "", fmt.Errorf("invalid model selection %d: must be between 1 and %d", idx, len(models))
		}
		return models[idx-1].ID, nil
	}
	return choice, nil
}

func promptSecretLine(stdin io.Reader, reader *bufio.Reader, promptOut io.Writer, prompt string) (string, error) {
	if inFile, ok := stdin.(*os.File); ok && term.IsTerminal(inFile.Fd()) {
		fmt.Fprint(promptOut, prompt)
		b, err := term.ReadPassword(inFile.Fd())
		fmt.Fprintln(promptOut)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return "", errors.New("interactive input closed (EOF); pass --yes for non-interactive setup")
			}
			return "", fmt.Errorf("failed to read input: %w", err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	return promptLine(reader, promptOut, prompt)
}

func redactSecret(s, secret string) string {
	if secret == "" || secret == config.DefaultAPIKey {
		return s
	}
	return strings.ReplaceAll(s, secret, "[REDACTED]")
}

func promptLine(reader *bufio.Reader, promptOut io.Writer, prompt string) (string, error) {
	fmt.Fprint(promptOut, prompt)
	line, err := reader.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) {
			if line == "" {
				return "", errors.New("interactive input closed (EOF); pass --yes for non-interactive setup")
			}
			return strings.TrimSpace(line), nil
		}
		return "", fmt.Errorf("failed to read input: %w", err)
	}
	return strings.TrimSpace(line), nil
}

func promptYesNo(reader *bufio.Reader, promptOut io.Writer, prompt string, defaultYes bool) (bool, error) {
	for {
		ans, err := promptLine(reader, promptOut, prompt)
		if err != nil {
			return false, err
		}
		if ans == "" {
			return defaultYes, nil
		}
		switch strings.ToLower(ans) {
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		default:
			fmt.Fprintln(promptOut, "Please answer y or n.")
		}
	}
}

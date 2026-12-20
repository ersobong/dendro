# Track 009 Specification: Interactive & Scriptable Configuration Setup (`009-config-init`)

## 1. Objective
Provide a streamlined, zero-dependency onboarding command (`dendro init`) that discovers available models from any OpenAI-compatible `/models` endpoint, handles loopback vs. remote API key hygiene safely, and writes a validated `.dendro.json` or `~/.config/dendro/config.json` file interactively or non-interactively (`--yes`).

---

## 2. Functional Requirements

### FR-1: Config Schema & Safe Writer (`internal/config`)
- Export `FileConfig` (`base_url`, `model`, `api_key`, `timeout_seconds`, `max_turns`, `context_window`, `stream *bool` with `omitempty` for clean generated JSON) and reuse `FileConfig` inside `LoadFromDir` as the single source of truth.
- Add `DefaultGlobalConfigPath() (string, error)` (`~/.config/dendro/config.json`) and `LocalConfigPath(dir string) string` (`<dir>/.dendro.json`), reusing them in `LoadFromDir`.
- Add `WriteFile(path string, fc FileConfig) error`:
  - Validates `BaseURL` (non-empty after normalization), `TimeoutSeconds >= 0`, `MaxTurns >= 0`, and `ContextWindow == 0 || ContextWindow >= MinContextWindow`.
  - Creates parent directories with `0o700`.
  - Writes indented JSON with a trailing newline atomically via same-directory temporary file (`0o600`) + rename (with clean fallback) and enforces `0o600` permissions on POSIX.

### FR-2: OpenAI-Compatible Model Discovery (`internal/llm`)
- Add `ModelInfo` (`ID string`, `ContextWindow int`) and `HTTPStatusError` (`StatusCode int`, `Body string`).
- Add `ListModels(ctx context.Context) ([]ModelInfo, error)` on `*Client`, sharing `/models` HTTP request execution, Bearer authorization header, 10 MiB response cap, and `modelContextWindow` parsing with `CheckHealth`.
- Surface HTTP status codes (including `401`/`403`) cleanly via `HTTPStatusError` so `dendro init` can provide actionable authentication guidance.

### FR-3: `dendro init` Subcommand (`internal/cli`)
- Route `init` in `internal/cli/cli.go` **before** `config.Load(overrides)` so a missing or malformed pre-existing config file never prevents running `dendro init`.
- Support `--local`, `--yes`, `--force`, plus shared configuration flags (`--config`, `--base-url`, `--api-key`, `--model`, `--stream`, `--no-stream`, `--timeout`, `--context-window`, `--max-turns`, `--json`). Reject init-only flags (`--local`, `--yes`, `--force`) on other subcommands.
- **Endpoint & API Key Hygiene**:
  - Interactive base URL prompt lists local provider examples (Ollama, LM Studio, `llama-server`, Microsoft Foundry Local via `foundry service status`); validates `http`/`https` URLs with non-empty host and trims trailing slashes.
  - Loopback hosts (`localhost`, `127.0.0.1`, `::1`) default to `config.DefaultAPIKey` (`"local-key"`) without prompting when no key is supplied.
  - Non-loopback hosts prompt for an optional API key interactively, warn against plaintext key storage on disk (defaulting to omitting `api_key` in favor of `DENDRO_API_KEY` at runtime), and in `--yes` mode never silently copy `DENDRO_API_KEY` / `OPENAI_API_KEY` into JSON.
- **Model Discovery & Selection**:
  - Query `/models` via `client.ListModels(ctx)`; translate `401`/`403` errors into actionable `--api-key` / `DENDRO_API_KEY` guidance.
  - Support `--model` override (with non-fatal `stderr` warning if absent from `/models`), `--yes` first-model auto-selection (erroring clearly on 0 models), and interactive numbered selection (showing detected context windows, defaulting to `1`, accepting custom model names, and falling back to manual entry when 0 models are returned).
- **Target Path, Overwrite Protection & Output**:
  - Resolve target path via `--config` > `--local` (`./.dendro.json`) > `DefaultGlobalConfigPath()`.
  - Protect existing files unless `--force` is passed (error with `--force` guidance in `--yes` mode; interactive `Overwrite <path>? [y/N]` aborting cleanly if declined).
  - Emit concise confirmation with next step (`dendro chat <path>`), or clean JSON with `api_key` redacted/omitted when `--json` is passed.

---

## 3. Acceptance Criteria
1. `internal/config` unit tests verify `WriteFile` + `LoadFromDir` round-trip, `0o600`/`0o700` POSIX permissions, validation errors, `omitempty` cleanliness, and path helpers.
2. `internal/llm` unit tests verify `ListModels` (multi-model context metadata, empty list, HTTP 401, malformed JSON, 10 MiB response cap).
3. `internal/cli` tests using `httptest.Server` and `t.TempDir()` verify interactive discovery/selection, `--yes`/`--force`, loopback vs. non-loopback key safety, `--json` redaction, HTTP 401 guidance, invalid URLs, empty `/models` fallback, and recovery from malformed `.dendro.json`.
4. `gofmt -s`, `go vet ./...`, `CGO_ENABLED=0 go test -count=1 ./...`, `CGO_ENABLED=0` cross-builds (`linux/amd64`, `windows/amd64`, `darwin/arm64`, `darwin/amd64`), and `git diff --check` pass with zero external dependencies added (`go.mod`/`go.sum` untouched).

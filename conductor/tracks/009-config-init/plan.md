# Track 009 Implementation Plan (`009-config-init`)

## Deliverables & Verification
- [x] Author Track 009 specification (`spec.md`), plan (`plan.md`), and register `009-config-init` in `conductor/tracks.md`.
- [x] Export `FileConfig`, `DefaultGlobalConfigPath`, `LocalConfigPath`, and atomic `0o600` `WriteFile` in `internal/config/config.go` (reusing `FileConfig` in `LoadFromDir`).
- [x] Add round-trip, permission, path-helper, and validation tests in `internal/config/config_test.go`.
- [x] Add `HTTPStatusError`, `ModelInfo`, shared `fetchModels`, and `ListModels` in `internal/llm/client.go`.
- [x] Add `TestListModels` (metadata, empty list, HTTP 401, malformed JSON, 10 MiB cap) in `internal/llm/client_test.go`.
- [x] Implement `dendro init` in `internal/cli/init.go` and route `init` before `config.Load` in `internal/cli/cli.go` (updating `usage()` and flag bindings).
- [x] Add comprehensive `TestInitCommand` tests in `internal/cli/cli_test.go` (interactive discovery, `--yes`/`--force`, loopback vs. remote key safety, `--json` redaction, 401, invalid URL, empty `/models`, malformed config overwrite).
- [x] Update `README.md`, `conductor/product.md`, and `conductor/tech-stack.md` with `dendro init` quickstart examples (Ollama, Microsoft Foundry Local, LM Studio, llama.cpp, OpenAI/cloud) and architecture docs.
- [x] Verify `gofmt -s`, `go vet ./...`, `CGO_ENABLED=0 go test -count=1 ./...`, all 4 `CGO_ENABLED=0` cross-builds, `git diff --check`, and untouched `go.mod`/`go.sum`.

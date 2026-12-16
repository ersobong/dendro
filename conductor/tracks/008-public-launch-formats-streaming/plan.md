# Track 008 Implementation Plan (`008-public-launch-formats-streaming`)

## Overview
This plan breaks Track 008 (Public-Launch Formats, Configurable TUI Streaming & OSS Community Polish) into 4 sequential, independently testable checkpoints—each delivered via its own Pull Request and verified by `code-reviewer` and GitHub Actions CI.

---

## Checkpoint 1: Apache/Nginx Access Logs (`CLF`/`Combined`) & CSV/TSV Parsers + Store Integration (`internal/parser`, `internal/store`, `internal/schema`)
- [x] Add `FormatAccessLog = "access_log"`, `FormatCSV = "csv"`, and `FormatTSV = "tsv"` to `internal/parser/record.go`.
- [x] Create `internal/parser/accesslog.go` implementing Common & Combined Apache/Nginx log parsing (UTC timestamp, HTTP status -> canonical severity, `remote_ip`, `method`, `path`, `protocol`, `status`, `bytes`, `referer`, `user_agent`).
- [x] Create `internal/parser/csv.go` implementing RFC 4180 CSV & TSV header/row parsing via stdlib `encoding/csv` with case-insensitive canonical column mapping (`Timestamp`, `Severity`, `Service`, `Host`, `PID`, `Message`) and dynamic `Fields`.
- [x] Integrate `FormatAccessLog`, `FormatCSV`, and `FormatTSV` auto-detection, header-aware indexing (`LineNum` preserving 1-based file line numbers), `ReadRecord`, `Query`, `Aggregate`, and `GetContext` in `internal/store` + `internal/schema`.
- [x] Add comprehensive table-driven unit & integration tests in `internal/parser/` and `internal/store/` (including mixed-directory cross-file UTC correlation).
- [x] **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./... && CGO_ENABLED=0 go test -v -count=1 ./internal/parser/... ./internal/store/... ./internal/schema/...`

---

## Checkpoint 2: Transparent Gzip (`.gz`) Log Ingestion & Decompression Safety (`internal/store`)
- [x] Add gzip magic-header (`0x1f 0x8b`) detection in `internal/store` before `isBinaryFile` so single `.gz` files and mixed directories containing `.log.gz` / `.jsonl.gz` / `.csv.gz` are ingested transparently via stdlib `compress/gzip` (`Multistream(true)`).
- [x] Implement bounded decompression-bomb protection (per-file uncompressed cap) and corrupt/truncated gzip partial-line salvage with non-fatal `FileOverview.Warnings`.
- [x] Ensure `ReadRawLine`, `ReadRecord`, `Query`, `Aggregate`, and `GetContext` work seamlessly on `.gz` files with `[file.gz:line]` citations and cross-file UTC correlation.
- [x] Add unit & integration tests in `internal/store/store_test.go` covering `.jsonl.gz`, `.log.gz` (syslog), `.csv.gz`, multi-stream gzip, truncated/corrupt `.gz` salvage, decompression limit enforcement, and mixed-directory correlation.
- [x] **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./... && CGO_ENABLED=0 go test -v -count=1 ./internal/store/... && CGO_ENABLED=0 go test -count=1 ./...`

---

## Checkpoint 3: Configurable Token-by-Token LLM Streaming (`internal/config`, `internal/llm`, `internal/agent`, `internal/tui`, `internal/cli`)
- [x] Add `Stream bool` (default `true`) to `config.Config`, `--stream` / `--no-stream` CLI flags, `DENDRO_STREAM` env var, and `.dendro.json` `"stream"` override in `internal/config/config.go` + tests.
- [x] Implement `ChatCompletionStream` in `internal/llm/client.go` parsing OpenAI-compatible SSE (`text/event-stream`) `delta.content` and incremental `delta.tool_calls` chunks, with graceful non-SSE `application/json` fallback and `ctx` cancellation; add mock SSE `httptest.Server` tests in `internal/llm/client_test.go`.
- [x] Add `EventTokenDelta` and `AgentOptions.Stream` in `internal/agent/agent.go` so `Agent.Ask` streams content tokens via `OnEvent` while preserving tool calls, compaction, and context-overflow retry; add tests in `internal/agent/agent_test.go`.
- [x] Update `internal/tui/model.go` & `render.go` to render live streaming assistant tokens smoothly in the viewport (with smart auto-scroll and clean `Ctrl+C` cancel) and display streaming status in `/model`; wire `cfg.Stream` in `internal/cli/cli.go`; add headless streaming TUI tests in `internal/tui/tui_test.go`.
- [x] **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./... && CGO_ENABLED=0 go test -v -count=1 ./internal/config/... ./internal/llm/... ./internal/agent/... ./internal/tui/... ./internal/cli/...`

---

## Checkpoint 4: GitHub Community Standards, TUI Demo Visual & Documentation (`CODE_OF_CONDUCT.md`, `.github/ISSUE_TEMPLATE/*`, `docs/assets/*`, `README.md`, `conductor/*`)
- [x] Add `CODE_OF_CONDUCT.md` (Contributor Covenant v2.1) at repository root.
- [x] Add `.github/ISSUE_TEMPLATE/bug_report.yml` and `.github/ISSUE_TEMPLATE/feature_request.yml` (valid GitHub Issue Forms YAML, keeping `config.yml` security advisory redirect intact).
- [x] Create a crisp, reproducible TUI demo visual at `docs/assets/dendro-chat-tui.svg` and embed it near the top of `README.md`.
- [x] Update `README.md`, `conductor/product.md`, and `conductor/tech-stack.md` to document Apache/Nginx access logs, CSV/TSV, transparent `.gz` ingestion, configurable `--stream`/`--no-stream` TUI streaming, and community docs.
- [x] Check off all Track 008 items in `plan.md` and mark `008-public-launch-formats-streaming` completed (`[x]`) in `conductor/tracks.md`.
- [x] **Verification**: Validate all `.github/ISSUE_TEMPLATE/*.yml`, run `git diff --check main...HEAD`, `gofmt -s`, `go vet ./...`, `CGO_ENABLED=0 go test -count=1 ./...`, and all 4 `CGO_ENABLED=0` cross-builds (`linux/amd64`, `windows/amd64`, `darwin/arm64`, `darwin/amd64`).

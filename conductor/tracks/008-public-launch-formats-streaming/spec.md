# Track 008 Specification: Public-Launch Formats (Access Logs, CSV/TSV, Gzip), Configurable TUI Streaming & OSS Community Polish (`008-public-launch-formats-streaming`)

## 1. Objective
Deliver the final set of high-impact analyst features and open-source community polish ahead of switching `ersobong/dendro` to public visibility:
1. Native pure-Go ingestion of **Apache/Nginx Common & Combined Access Logs**, **CSV/TSV** tabular logs, and **gzip-compressed (`.gz`)** log files.
2. **Configurable token-by-token LLM streaming** (SSE `text/event-stream`) in `dendro chat` TUI for responsive real-time answers, with clean opt-out (`--no-stream` / config) and automatic fallback.
3. **GitHub Community Standards** (`CODE_OF_CONDUCT.md`, structured Bug Report & Feature Request issue forms) and a crisp **TUI demo visual** embedded in `README.md`.

All new features remain **100% pure Go (`CGO_ENABLED=0`)** with zero additional external dependencies (`compress/gzip`, `encoding/csv`, `bufio`, `net/http` from Go stdlib).

---

## 2. Functional Requirements

### FR-1: Apache/Nginx Access Log (`CLF` / `Combined`) & CSV/TSV Ingestion (`internal/parser`, `internal/store`, `internal/schema`)
- **Apache / Nginx Access Logs (`FormatAccessLog = "access_log"`)**:
  - Parse Common Log Format (`CLF`) and Combined Log Format (with optional trailing `referer`, `user_agent`, and Nginx/proxy extensions such as request time or upstream address).
  - Auto-detect in `internal/parser` / `internal/store` before generic text fallback (requiring high-confidence CLF/Combined line structure).
  - Canonical mappings:
    - `Timestamp`: parsed from `[02/Jan/2006:15:04:05 -0700]` and normalized to UTC.
    - `Severity`: derived from HTTP status code (`5xx` → `ERROR`, `4xx` → `WARN`, `2xx`/`3xx`/`1xx` → `INFO`).
    - `Host`: client/remote IP (`remote_ip`).
    - `Service`: `"http"` (or `"access_log"`).
    - `Message`: concise human summary (e.g., `"GET /api/login 401 (512B)"`).
  - Dynamic fields: `remote_ip`, `ident`, `auth_user`, `method`, `path`, `protocol`, `status`, `bytes`, plus `referer` and `user_agent` when present (omitting `"-"` placeholders cleanly or normalizing).
- **CSV / TSV Tabular Logs (`FormatCSV = "csv"`, `FormatTSV = "tsv"`)**:
  - Auto-detect `.csv` / `.tsv` files (and content-sniffed delimited header files with consistent column counts across sampled rows) using Go stdlib `encoding/csv` (with `Comma = '\t'` for TSV and `LazyQuotes = true` / tolerant handling).
  - Treat row 1 as column headers (preserving 1-based line numbers so data rows start at line 2, matching `[events.csv:2]` citations!).
  - Canonical mappings (case-insensitive header heuristics):
    - `Timestamp`: detect common timestamp headers (`timestamp`, `time`, `ts`, `datetime`, `date`, `created_at`, `@timestamp`, `event_time`) or first column matching `ParseTimestamp`.
    - `Severity`: detect `level`, `severity`, `log_level`, `status_level` (normalized to canonical severities).
    - `Service`, `Host`, `PID`, `Message`: detect common header aliases (`service`/`app`/`component`, `host`/`hostname`/`computer`, `pid`, `message`/`msg`/`description`/`summary`).
    - All remaining columns mapped to `Fields[headerName]` (skipping empty cells).
  - Integrate both formats cleanly into `store.Open`, `Query`, `Aggregate` (`group_by: "field:status"`, `"field:method"`, CSV columns), `GetContext` (line-range & cross-file UTC window correlation), and `schema.ProfileStore`.

### FR-2: Transparent Gzip (`.gz`) Log Ingestion (`internal/store`)
- Detect `.gz` files by **2-byte gzip magic header (`0x1f 0x8b`)** before `isBinaryFile` during `store.Open` (both single `.gz` files and recursive mixed directories alongside plain text, JSONL, syslog, CSV, access logs, and `.evtx`).
- Decompress transparently using Go stdlib `compress/gzip` (supporting multi-stream concatenated gzip files via `gz.Multistream(true)`).
- Enforce a **safety cap / bomb guard** (configurable or bounded per-file uncompressed limit, e.g., 256 MiB default, plus graceful warning on truncated/corrupt gzip trailers so partial valid lines are salvaged without crashing `store.Open`).
- Support all inner text-based formats (JSONL, RFC 5424/3164 syslog, Apache/Nginx access logs, CSV/TSV, timestamped text/`logfmt`) and full random-access `ReadRawLine` / `ReadRecord` / `Query` / `Aggregate` / `GetContext` with `[auth.log.1.gz:42]` citations.
- Record `Compressed: true` (or format metadata / warning if truncated) cleanly in `FileOverview` without breaking existing JSON consumers.

### FR-3: Configurable Token-by-Token LLM Streaming (`internal/config`, `internal/llm`, `internal/agent`, `internal/tui`, `internal/cli`)
- **Configuration**:
  - Add `Stream bool` (with pointer/override support so default is `true`) to `config.Config`:
    - CLI flags: `--stream` and `--no-stream`
    - Environment variable: `DENDRO_STREAM` (`true`/`false`/`1`/`0`)
    - Config file (`.dendro.json` / `~/.config/dendro/config.json`): `"stream": true|false`
- **SSE Streaming Client (`internal/llm/client.go`)**:
  - Add `ChatCompletionStream(ctx context.Context, req ChatRequest, onDelta func(contentDelta string)) (ChatResponse, error)` setting `req.Stream = true` and parsing OpenAI-compatible Server-Sent Events (`data: {...}\n\n` until `data: [DONE]`).
  - Reassemble both streamed `delta.content` and streamed `delta.tool_calls` (indexed incremental `id`, `function.name`, `function.arguments` fragments) into a complete, standard `ChatResponse`.
  - Gracefully handle servers that ignore `"stream": true` and return a standard `application/json` `ChatResponse` instead of `text/event-stream`.
  - Preserve full context-cancellation (`ctx.Done()`) responsiveness and existing `ContextLengthExceededError` parsing.
- **Agent Streaming Hook (`internal/agent/agent.go`)**:
  - Add `EventTokenDelta AgentEventType = "token_delta"` and `Stream bool` in `AgentOptions`.
  - When `Stream == true` and `OnEvent != nil`, use `client.ChatCompletionStream`, emitting `EventTokenDelta` (with `Message: delta`, `Turn: turn`) as content tokens arrive—while keeping tool-call execution, fallback tool-call parsing, rolling history compaction, and context-overflow retry 100% intact.
  - When `Stream == false` (e.g., `--no-stream`, `dendro ask`, `dendro inspect`), use existing non-streaming `client.ChatCompletion`.
- **Live TUI Rendering (`internal/tui/model.go`, `internal/tui/render.go`)**:
  - Accumulate incoming `EventTokenDelta` chunks into an active streaming assistant message buffer and re-render the transcript viewport smoothly in real time (respecting smart auto-scroll when the user hasn't scrolled up).
  - Replace the streaming buffer cleanly with the finalized Markdown-rendered assistant turn on `askResultMsg` (or clear/mark cancelled on `Ctrl+C`).
  - Show streaming status (`stream: on/off`) in `/model` output.

### FR-4: GitHub Community Standards & README TUI Demo (`CODE_OF_CONDUCT.md`, `.github/ISSUE_TEMPLATE/*`, `docs/assets/*`, `README.md`, `conductor/*`)
- Add **Contributor Covenant v2.1** `CODE_OF_CONDUCT.md` at repository root.
- Add structured GitHub Issue Forms:
  - `.github/ISSUE_TEMPLATE/bug_report.yml` (collects `dendro --version --json`, OS/arch, log format, sanitized reproduction steps, expected vs. actual behavior).
  - `.github/ISSUE_TEMPLATE/feature_request.yml` (collects problem statement, proposed solution, alternatives).
  - Keep `.github/ISSUE_TEMPLATE/config.yml` security advisory redirect intact.
- Add a crisp, reproducible **TUI Demo Visual** (`docs/assets/dendro-chat-tui.svg`) showing `dendro chat` (3-zone layout, live citations, and Inspector overview) and embed it near the top of `README.md`.
- Update `README.md`, `conductor/product.md`, `conductor/tech-stack.md`, `conductor/tracks/008-public-launch-formats-streaming/plan.md`, and `conductor/tracks.md`.

---

## 3. Acceptance Criteria
1. **Access Logs & CSV/TSV**: Table-driven parser, store, query, aggregation, and schema tests pass for Apache/Nginx CLF & Combined logs and CSV/TSV files (including mixed directories and UTC cross-file correlation).
2. **Gzip Logs**: Unit and integration tests verify single `.gz` and mixed-directory `.gz` ingestion (JSONL, syslog, access log, CSV), multi-stream gzip, corrupt/truncated gzip partial salvage with warnings, decompression-bomb cap protection, and `[file.gz:line]` citations.
3. **Configurable Streaming**: Mock SSE `httptest.Server` tests verify `ChatCompletionStream` (content deltas, incremental tool-call fragments, non-SSE JSON fallback, cancellation), `Agent` `EventTokenDelta` emission + `--no-stream` toggle, and headless Bubble Tea TUI live streaming rendering.
4. **Community Polish & Verification**: Valid YAML on all `.github/ISSUE_TEMPLATE/*.yml`, crisp TUI SVG rendered and linked in `README.md`, `git diff --check main...HEAD`, `gofmt -s`, `go vet ./...`, `go test -race -count=1 ./...` (CI), and all 4 `CGO_ENABLED=0` cross-builds (`linux/amd64`, `windows/amd64`, `darwin/arm64`, `darwin/amd64`) pass cleanly.

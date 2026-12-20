# Technical Blueprint & Stack (`dendro`)

## 1. Language & Runtime
- **Language**: Go (`go 1.26+`, standard module layout)
- **Binary & Module Name**: `dendro` (module `github.com/ersobong/dendro`; supports `go install github.com/ersobong/dendro/cmd/dendro@latest`)
- **License**: MIT (`LICENSE`)
- **Design Philosophy**:
  - Fast, single-binary distribution with **zero external runtime server dependencies** (apart from the configured OpenAI-compatible LLM endpoint).
  - Prefer Go's standard library (`net/http`, `encoding/json`, `bufio`, `regexp`, `time`, `context`, `log/slog`, `os`, `path/filepath`) for all core ingestion, parsing, `.evtx` decoding, indexing, and LLM HTTP communication.
  - **Curated Pure-Go UI Dependency Policy**: For the interactive terminal UI, `dendro` uses a minimal, MIT-licensed, pure-Go Bubble Tea stack (`github.com/charmbracelet/bubbletea`, `github.com/charmbracelet/bubbles`, `github.com/charmbracelet/lipgloss`, `github.com/charmbracelet/x/ansi`, `github.com/charmbracelet/x/term`), preserving effortless `CGO_ENABLED=0` static cross-compilation across Linux and Windows amd64 with zero CGo or external runtime dependencies.

---

## 2. Architecture Overview

```mermaid
flowchart TD
    CLI["CLI & --plain REPL (cmd/dendro, internal/cli)"] --> Engine["Workspace & Store Engine (internal/store)"]
    CLI --> TUI["Interactive Chat TUI (internal/tui)"]
    CLI --> Transcript["Transcript Recorder & Exporter (internal/transcript)"]
    TUI --> Transcript
    CLI --> Agent["Tool-Calling LLM Agent (internal/agent)"]
    TUI --> Agent
    Agent -. AgentEvent hooks .-> TUI

    Engine --> Detector["Format & Timestamp Detector (internal/parser)"]
    Detector --> JSONL["JSON / JSONL Parser"]
    Detector --> Syslog["Syslog (RFC 3164 / 5424) & Logfmt Parser"]
    Detector --> AccessCSV["Access Log (CLF/Combined) & CSV/TSV Parsers"]
    Engine --> Gzip["Transparent Gzip Adapter (compress/gzip)"]
    Gzip --> Detector
    Engine --> EVTX["Offline EVTX & BinXml Parser (internal/evtx)"]

    Engine --> Profiler["Field & Schema Profiler (internal/schema)"]

    Profiler --> LLMClient["OpenAI-Compatible Client (internal/llm)"]
    Agent --> LLMClient
    Agent --> Tools["Deterministic Log Query Tools (internal/agent/tools.go)"]
    Tools --> Engine
    Tools --> Profiler
```

### 2.1 Streaming Ingestion & Hybrid Storage (`internal/ingest`, `internal/store`)
To handle both small files (a few KB) and very large files (multi-GB) without exhausting RAM or LLM context windows:
- **Streaming Scanner**:
  - Uses `bufio.Reader` / custom resizable buffer scanner capable of reading long JSONL lines (up to several MB per line) without crashing on `bufio.Scanner`'s default 64KB token limit.
- **Two-Tier / Hybrid Indexing & Streaming Architecture**:
  - **Lightweight Line Offset & Metadata Index**:
    - Indexes each log record's file ID, line number, byte offset + length, normalized UTC timestamp (`int64` epoch nanos), detected severity level, and top-level/extracted keys.
    - Backed by a pure-Go embedded engine or compact index + direct file random-access (`os.File.ReadAt` via byte offsets) so raw log lines don't need to be duplicated in memory.
  - **Reservoir & Stratified Sampling**:
    - During the initial scan (or fast sampling pass on multi-GB files), collects a statistically representative sample across beginning/middle/end and across severity levels for instant schema profiling.

### 2.2 Format & Timestamp Parser (`internal/parser`)
- **Format Auto-Detection**:
  - Inspects lines per file (and falls back per-line for mixed logs):
    1. **JSONL / JSON**: Lines starting with `{` and valid JSON objects. Extracts standard fields via heuristic synonym maps (`timestamp`/`@timestamp`/`ts`/`time`/`date`, `level`/`severity`/`lvl`/`log.level`, `message`/`msg`/`log`, `service`/`app`/`logger`, `host`/`hostname`, `pid`/`procid`) and treats all remaining keys (including flattened dotted paths like `http.status_code`) as candidate dynamic fields.
    2. **Syslog RFC 5424**: `<PRI>VERSION TIMESTAMP HOSTNAME APP-NAME PROCID MSGID [STRUCTURED-DATA] MSG`. Parses structured data `[id k="v" ...]` and any trailing `key=value` or JSON payload in `MSG`.
    3. **Syslog RFC 3164 & Common Text Logs**: `TIMESTAMP HOSTNAME APP[PID]: MSG` or `TIMESTAMP [LEVEL] APP: MSG`. Extracts trailing `key=value` pairs (logfmt) or inline patterns (IP addresses, HTTP status/method, durations, UUIDs) as candidate fields.
    4. **Apache / Nginx Access Logs (`FormatAccessLog`, `internal/parser/accesslog.go`)**: Parses CLF and Combined formats (plus optional trailing Nginx/proxy `key=value` attributes), normalizes `[02/Jan/2006:15:04:05 -0700]` to UTC, derives canonical severity from HTTP status codes, and populates `remote_ip`, `ident`, `auth_user`, `method`, `path`, `protocol`, `status`, `bytes`, `referer`, and `user_agent`.
    5. **CSV & TSV (`FormatCSV` / `FormatTSV`, `internal/parser/csv.go`)**: Uses Go stdlib `encoding/csv` (`LazyQuotes = true`), treats row 1 as headers while preserving 1-based file line numbers (`[events.csv:2]`), maps canonical column aliases, and records all remaining non-empty columns in `Fields`.
    6. **Transparent Gzip Ingestion (`internal/store/gzip_adapter.go`)**: Detects `0x1f 0x8b` gzip magic bytes prior to binary screening, decompresses via stdlib `compress/gzip` (`Multistream(true)`), enforces a 256 MiB per-file uncompressed cap (`DefaultMaxGzipBytes`), salvages partial lines with `FileOverview.Warnings` on corrupt/truncated trailers, and supports all text-based formats with `[file.gz:line]` citations.
    7. **Native Offline Windows Event Logs (`.evtx`, `internal/evtx`)**: Detected by the 8-byte `ElfFile\x00` magic header before text/binary classification during `store.Open`. Pure-Go stdlib `[MS-EVEN6]` `ElfChnk\x00` chunk scanner and `BinXml` decoder with zero third-party dependencies, `FILETIME` sentinel guards (`0` / `0x7fffffffffffffff`), audit `Keywords` decoding (`Audit Failure` / `Audit Success`), forensic corrupt/truncated chunk resilience, and `os.File.ReadAt` random-access record retrieval (`ChunkOffset`, `RecordOffset`, `RecordSize`).
- **Zero-Prompt Timestamp Engine**:
  - Ordered layout matcher + fast path caching per file: Once a file's timestamp layout is identified on the first lines, subsequent lines try the cached layout first (`O(1)` layout selection) before falling back to the full parser chain.
  - Handles ISO-8601 / RFC 3339, RFC 3164 (with smart year inference from file `ModTime`), Apache/Nginx CLF, custom date-times, and numeric/string Unix epochs (auto-distinguishing seconds, milliseconds, microseconds, and nanoseconds by magnitude).

### 2.3 Schema Discovery & Educated Field Inference (`internal/schema`)
- **Deterministic Field Profiler**:
  - Tracks field name, source (`canonical`, `json_key`, `syslog_sd`, `logfmt_kv`, `extracted_token`), value data type distribution, non-null presence %, approximate distinct count, min/max (for numbers/timestamps), and up to 5 anonymized/truncated sample values.
- **Batched & Context-Budgeted LLM Semantic Inference**:
  - Uses `config.ContextBudget` (`EnrichWithLLMBudget`) to split dynamic fields into context-sized batches (`SchemaBatchSize` = 8 in 8K mode vs. 30 in 64K mode) and cap sample lines (`SchemaSampleLines` / `SchemaSampleChars`) with a compact prompt for 3B–8B models and graceful partial-batch fallback.
  - Produces for each field:
    - `field_name`
    - `category` (`core` vs `inferred`)
    - `inferred_meaning` (concise human description)
    - `semantic_type` (e.g., `timestamp`, `severity`, `hostname`, `process_id`, `request_id`, `latency_ms`, `http_status`, `user_identifier`, `error_code`, etc.)
    - `confidence` (`high`, `medium`, `low`)
    - `evidence` (why the guess was made)

### 2.4 OpenAI-Compatible Client & Tool-Calling Agent (`internal/llm`, `internal/agent`)
- **Pure-Go HTTP Client (`internal/llm`)**:
  - Talks directly to `<base_url>/chat/completions`, `<base_url>/models`, `<origin>/props`, and `<origin>/api/show` using standard `net/http`.
  - Provides `ListModels` (`[]ModelInfo` with optional detected `ContextWindow` and typed `HTTPStatusError` surfacing) alongside `CheckHealth` via a shared `/models` fetch helper.
  - Supports OpenAI tool-calling (`tools`, `tool_calls`, `role: "tool"`), OpenAI-compatible Server-Sent Events (`ChatCompletionStream` parsing `text/event-stream` `delta.content` and incremental `delta.tool_calls` fragments with automatic non-SSE `application/json` fallback and context cancellation), and automatic context-window probing (`DetectContextWindow`).
  - Supports configurable parameters (resolved from code defaults -> local/global config file `.dendro.json` / `~/.config/dendro/config.json` managed via `config.FileConfig` & atomic `0o600` `config.WriteFile` -> environment variables -> CLI flags):
    - `BaseURL`: default `http://localhost:11434/v1`
    - `Model`: default `ggml-org/gpt-oss-20b-GGUF:mxfp4`
    - `APIKey`: default `local-key`
    - `Timeout`: default `180s`
    - `MaxTurns`: default `12` tool-calling turns per question
    - `ContextWindow`: `--context-window` (`0` = auto-detect, falling back to `8192` for `granite`/`3b`/`7b`/`8b`/`mini`/`phi` and `65536` otherwise)
    - `Stream`: default `true` (overridden by `.dendro.json` `"stream"`, `DENDRO_STREAM`, or `--stream` / `--no-stream`)
- **Adaptive Context-Window Guardrails & Small-Model Resilience (`8K`–`64K+`)**:
  - `config.BudgetForContextWindow` scales `MaxInputBytes`, `QueryDefaultLimit` (`15` in 8K vs. `50` in 64K), `QueryMaxLimit` (`25` vs. `100`), `ContextMaxLines`, `ContextMaxWindowResults`, and `MaxLinePreviewRunes` (`200` vs. `500`).
  - **Compact Tool Schemas**: All 5 tool definitions stay flat and concise (< 800 tokens / < 2,800 JSON bytes).
  - **Rolling History Compaction & Atomic Eviction (`internal/agent/compaction.go`)**: Summarizes older `role: "tool"` payloads (`[truncated older tool output to fit context window; re-query if needed]`) and atomically evicts oldest completed Q&A turns before exceeding `MaxInputBytes`.
  - **Empty-Response & Length Recovery**: Never appends blank assistant messages; triggers aggressive compaction + single retry on empty or `finish_reason: "length"` responses, with defensive snapshot rollback on failure.
  - **Resilient Tool-Call Parsing (`internal/agent/tool_parser.go`)**: Extracts `<tool_call>`, `[TOOL_CALLS]`, and standalone fenced/raw JSON tool calls emitted in `message.content` by 3B–8B models (such as IBM Granite 4.2 8B/3B) and normalizes object, double-encoded, and null arguments.

### 2.5 Interactive Chat TUI, Agent Lifecycle Hooks & Transcript Export (`internal/tui`, `internal/agent`, `internal/transcript`)
- **Agent Lifecycle Event Hooks (`internal/agent`)**:
  - `AgentOptions.OnEvent` (`func(AgentEvent)`) emits ordered lifecycle events (`EventLLMStart`, `EventTokenDelta`, `EventToolStart`, `EventToolEnd`, `EventComplete`, `EventError`) during `Agent.Ask`. When `OnEvent` is `nil`, behavior is completely unchanged, keeping `internal/agent` decoupled from Bubble Tea. When `AgentOptions.Stream` is `true` and `OnEvent != nil`, `Agent.Ask` calls `ChatCompletionStream` to emit real-time `EventTokenDelta` chunks.
- **Bubble Tea Chat TUI (`internal/tui`) & `--plain` / Non-TTY Fallback (`internal/cli`)**:
  - `internal/cli` detects interactive TTY streams via `github.com/charmbracelet/x/term` and launches the full-screen Bubble Tea UI (`internal/tui`), automatically falling back to the line-based REPL when non-TTY or when `--plain` is specified.
  - `internal/tui` (`model.go`, `render.go`, `styles.go`, `inspector.go`, `markdown.go`) implements a 3-zone layout (pinned status bar, scrollable transcript viewport with Markdown & `[file:line]` citation highlighting, multi-line composer & keybind footer), live spinner + `AgentEvent` activity, `Ctrl+T` collapsible tool-call traces, `Tab`/`F2` tabbed Inspector overlay (`Overview`, `Files`, `Schema`), `Ctrl+C` turn cancellation, `Ctrl+E` export prompt, and `?` help overlay, verified via headless `tui_test.go` tests.
- **Markdown Transcript Recorder & Exporter (`internal/transcript`)**:
  - Thread-safe `Recorder` (`SessionMeta`, `Turn`, `AddTurn`, `Turns`, `Reset`) captures conversation history for both TUI and `--plain` REPL sessions.
  - `RenderMarkdown` and `WriteMarkdownFile` emit structured Markdown reports with session metadata, Q&A turns, and collapsible `<details>` tool-call traces using dynamic backtick fence escaping (`--clean` omits tool traces).

---

## 3. Project Directory Structure

```text
 dendro/
 ├── cmd/
 │   └── dendro/
 │       └── main.go              # Entrypoint & CLI subcommand routing (init, inspect, ask, chat, version)
 ├── conductor/
 │   ├── product.md               # Product vision & requirements
 │   ├── tech-stack.md            # Technical architecture & stack decisions
 │   ├── workflow.md              # Spec-driven development & testing workflow
 │   ├── tracks.md                # Registry of development tracks
 │   └── tracks/                  # Detailed per-track spec.md & plan.md files
 ├── docs/
 │   └── assets/
 │       └── dendro-chat-tui.svg  # Reproducible dark-theme TUI demo visual embedded in README.md
 ├── internal/
 │   ├── config/                  # CLI flags, env vars, FileConfig/WriteFile (0600) & ContextBudget policy loader
 │   ├── evtx/                    # Pure-Go stdlib [MS-EVEN6] .evtx & BinXml parser (corrupt-chunk resilient)
 │   ├── evtxtest/                # Deterministic synthetic .evtx binary fixture builder for tests
 │   ├── parser/                  # Timestamp auto-detector, JSONL, RFC3164/5424, access_log, CSV/TSV & logfmt parsers
 │   ├── schema/                  # Deterministic field profiler & batched LLM semantic field inferrer
 │   ├── store/                   # Streaming log indexer, transparent gzip adapter, byte-offset reader & query/aggregation engine
 │   ├── llm/                     # OpenAI-compatible HTTP client (model discovery, SSE streaming & context-window auto-detection)
 │   ├── agent/                   # Tool-calling investigation loop, compaction, fallback parser & AgentEvent hooks
 │   ├── transcript/              # Thread-safe session recorder & Markdown transcript exporter
 │   ├── tui/                     # Bubble Tea 3-zone chat TUI, live streaming renderer & tabbed Inspector overlay
 │   └── cli/                     # CLI subcommands (init via init.go, inspect, ask, chat, version), 3-layer versioning (VERSION), TTY detection & chat (TUI / --plain REPL)
 ├── testdata/                    # Fixtures: syslog, JSONL, mixed multi-file directories
 ├── CODE_OF_CONDUCT.md           # Contributor Covenant v2.1
 ├── CONTRIBUTING.md              # Contribution guidelines
 ├── LICENSE                      # MIT License
 ├── Makefile                     # Local build/test/vet/fmt targets with git describe & branch ldflags
 ├── SECURITY.md                  # Security vulnerability reporting policy
 ├── go.mod
 └── README.md
```

---

## 4. Coding & Testing Standards
- **Standard Formatting & Linting**: `gofmt -s -w .` (`test -z "$(gofmt -s -l .)"`) and `go vet ./...` must pass with zero warnings.
- **Unit & Integration Tests**:
  - Every package under `internal/` must have comprehensive table-driven unit tests (`*_test.go`).
  - LLM interactions (`internal/llm`, `internal/schema`, `internal/agent`) must be tested against deterministic `httptest.Server` mock OpenAI servers so `go test ./...` passes offline in milliseconds, plus optional live integration checks against the configured provider endpoint when available.

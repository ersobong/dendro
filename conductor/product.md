# Product Vision & Specification (`dendro`)

## 1. Overview
- **License**: MIT License

`dendro` is a local-first, AI-assisted CLI and interactive log analysis tool written in Go. Named after *dendrochronology* (the science of reading rings in timber/logs to reconstruct timelines of events), it combines deterministic, high-throughput streaming log parsing and indexing with an OpenAI-compatible tool-calling LLM agent (defaulting to a locally hosted `gpt-oss-20b` endpoint at `http://localhost:11434/v1`, while configurable via local config file, environment variables, or CLI flags for any OpenAI-compatible provider).

The tool allows engineers, SREs, and operators to point at a single log file or a directory of heterogeneous log files and immediately inspect inferred schemas, correlate events across timelines, and ask natural-language questions backed by exact file and line citations—without pre-defining log schemas or timestamp formats, and without blowing past LLM context window budgets on multi-gigabyte log files.

---

## 2. Target Audience & Use Cases
- **Developers & SREs debugging incidents**: Quickly correlate events across multiple log files (e.g., application JSONL logs, system `/var/log/syslog` files, and Windows `.evtx` artifacts) within a specific time window.
- **Security & Operations analysts exploring unfamiliar logs**: Discover what fields exist in an unknown log dump or offline `.evtx` triage directory, distinguish standard fields (timestamp, severity, host, service, pid, message) from domain-specific or opaque fields, and get educated, confidence-scored semantic guesses for custom keys or positional tokens.
- **Privacy- and cost-conscious engineering teams**: Analyze sensitive production logs completely on-premises/LAN using local models (from 3B–8B 8K-context models like IBM Granite 4.2 8B/3B up to 20B+ 64K-context models) with optional fallback to any OpenAI-compatible cloud endpoint.

---

## 3. Core Capabilities

### 3.1 Zero-Prompt Multi-Format Log Ingestion
- **Single-File & Directory Ingestion**: Accept a path to a single file or a directory (recursively scanning or filtering relevant log files).
- **Supported Log Families**:
  - **JSON / JSONL (NDJSON)**: Nested or flat JSON objects per line, with varied key naming conventions (`ts`, `timestamp`, `@timestamp`, `time`, `level`, `severity`, `msg`, `message`, etc.).
  - **Syslog-style & Unstructured/Semi-structured Text Logs**:
    - RFC 3164 (BSD syslog: `Mmm dd hh:mm:ss host app[pid]: message`)
    - RFC 5424 (`<pri>version timestamp host app procid msgid [structured-data] msg`)
    - Common application text logs and `key=value` (logfmt) tails embedded inside syslog/text lines.
  - **Apache / Nginx Access Logs (`access_log`)**:
    - Common Log Format (CLF) and Combined Log Format (with optional trailing `referer`, `user_agent`, and Nginx/proxy key-value extensions).
    - Maps HTTP status codes to canonical severity (`5xx` → `ERROR`, `4xx` → `WARN`, `1xx–3xx` → `INFO`) and extracts `remote_ip`, `ident`, `auth_user`, `method`, `path`, `protocol`, `status`, `bytes`, `referer`, and `user_agent`.
  - **CSV & TSV Tabular Logs (`csv`, `tsv`)**:
    - Auto-detected via extension or delimited header sniffing using Go stdlib `encoding/csv` (with `LazyQuotes` tolerance).
    - Uses row 1 as column headers while preserving 1-based file line numbers (`[events.csv:2]`), mapping common timestamp, severity, service, host, PID, and message columns plus all dynamic fields.
  - **Transparent Gzip (`.gz`) Ingestion**:
    - Detected via the 2-byte gzip magic header (`0x1f 0x8b`) before binary classification for single `.gz` files and mixed directories (`*.log.gz`, `*.jsonl.gz`, `*.csv.gz`).
    - Supports multi-stream concatenated gzip archives (`Multistream(true)`), enforces a 256 MiB per-file uncompressed cap (bomb guard), salvages partial valid lines with non-fatal warnings on truncated/corrupt streams, and preserves `[file.gz:line]` citations.
  - **Native Offline Windows Event Logs (`.evtx`)**:
    - Pure-Go, stdlib-only `[MS-EVEN6]` binary and `BinXml` parser (`internal/evtx`) running on both Linux and Windows (`CGO_ENABLED=0`, zero third-party dependencies).
    - Extracts `System`, `EventData`, and `UserData` fields (including `event_id`, `event_record_id`, `channel`, `keywords` decoded to `Audit Failure`/`Audit Success`, and structured event parameters), normalizes `FILETIME` / `SystemTime` timestamps to UTC, salvages valid records from corrupt/truncated chunks, and indexes records with `os.File.ReadAt` for cross-file timeline correlation.
- **Scale-Agnostic Processing**: Handle both small log snippets (KB) and very large log files (hundreds of MB to multi-GB) via streaming line readers, reservoir/stratified sampling for schema inference, and indexed/streaming query execution so the LLM never ingests raw multi-megabyte payloads directly.

### 3.2 Automatic Timestamp Detection & Normalization
- Detect and parse timestamps automatically without user format prompts across common representations:
  - ISO-8601 / RFC 3339 (with/without timezone offsets, fractional seconds: nano/micro/milli)
  - RFC 3164 BSD syslog timestamps (`Nov 27 18:58:37`, inferring year intelligently from file mtime or current clock)
  - RFC 2822 / RFC 1123 / Apache Common Log timestamps
  - Unix epoch timestamps (seconds, milliseconds, microseconds, nanoseconds—both numeric and stringified)
  - Common custom date-time layouts (`YYYY/MM/DD HH:MM:SS`, `YYYY-MM-DD HH:MM:SS,mmm`, etc.)
- Normalize all detected timestamps internally to UTC (`time.Time` / Unix epoch nanoseconds) while preserving raw strings and detected format descriptors for display and auditability.

### 3.3 Schema Discovery & Educated Field Inference
- **Deterministic Core Field Identification**:
  - Automatically identify canonical fields: `timestamp`, `level`/`severity`, `host`, `service`/`app`, `pid`/`procid`, `message`, and structured key-value attributes.
  - Collect statistical profiles per field: presence ratio (% of lines), inferred primitive type (`string`, `int`, `float`, `bool`, `ip`, `uuid`, `timestamp`, `url`, `enum`), cardinality estimate, and representative sample values.
- **LLM-Assisted Semantic Field Guesses**:
  - Feed a compact statistical summary + representative log samples to the configured LLM to generate **educated semantic guesses** for non-obvious or domain-specific fields (e.g., `req_dur_ms` -> *"HTTP request latency in milliseconds"*, `x_trace_id` / positional token #4 -> *"Distributed trace correlation ID"*, confidence score `high`/`medium`/`low`, and rationale).
- **Batched Inference for Small Models (8K Context Windows)**:
  - Automatically splits dynamic field inference into context-budgeted batches (e.g., 8 fields/batch with 3 truncated sample lines in 8K mode for 3B–8B models like IBM Granite 4.2 8B/3B) and merges partial batch successes cleanly.

### 3.4 Hybrid Agentic Natural-Language Q&A & Timeline Correlation
- **Tool-Calling Investigation Loop**:
  - Instead of stuffing entire log files into the prompt, the LLM agent is equipped with deterministic local query tools using compact flat schemas (< 800 tokens total across all 5 tools):
    - `get_log_overview`: Summary of ingested files, line counts, format types, time bounds, and severity breakdown.
    - `get_inferred_schema`: Canonical and inferred fields with sample values and semantic descriptions.
    - `query_logs`: Filter across one or all files by normalized time range (`start_time`, `end_time`), severity level, file path, field key/value predicates, or substring/regex match, with budget-scaled pagination/limits.
    - `aggregate_logs`: Group and count records by field, severity, file, or time bucket (e.g., error counts per minute or top status codes).
    - `get_log_context`: Retrieve surrounding lines (`±N` lines by line number or `±Δt` window across files) around a specific file and line number for cross-file root-cause correlation.
- **8K Context Management & Small-Model Resilience**:
  - Automatically compacts older `role: "tool"` outputs and atomically evicts oldest completed Q&A turns before exceeding the resolved input byte budget.
  - Recovers from empty or `finish_reason: "length"` responses via aggressive compaction and a single retry, rolling back cleanly on repeated failure without poisoning session history.
  - Extracts fallback tool calls (`<tool_call>`, `[TOOL_CALLS]`, standalone fenced/raw JSON, and object/double-encoded arguments) emitted by 3B–8B models.
- **Grounded Answers with Citations**:
  - Every factual claim or event referenced in an answer must cite the source file path and line number(s) (e.g., `[auth.log:1420]`, `[api.jsonl:88-92]`).

### 3.5 CLI & Interactive Chat Experience
- **One-Shot CLI Commands**:
  - `dendro inspect <path>`: Output the discovered schema, timestamp format, time range, severity breakdown, and LLM-inferred field descriptions (supports human-readable table/Markdown and `--json`, plus `--no-llm` for deterministic offline inspection).
  - `dendro ask <path> "<question>"`: Run a one-shot natural-language query against the file or directory and print the grounded answer with citations (supports `--json`).
- **Interactive Chat TUI (`dendro chat <path>`)**:
  - Automatically launches a full-screen 3-zone Bubble Tea TUI (`internal/tui`) on interactive TTYs:
    - **Pinned status bar**: Target path, file/line counts, detected formats, active model, context window, and turn count.
    - **Scrollable transcript viewport**: Markdown rendering with `[file:line]` citation highlighting, configurable token-by-token SSE streaming (`--stream` enabled by default, `--no-stream` opt-out, automatic non-SSE JSON fallback, and `stream: on/off` indicator in `/model`), live spinner + `AgentEvent` activity during turns, and `Ctrl+T` collapsible tool-call trace cards.
    - **Multi-line composer & keybind footer**: Supports `Enter` submit, `Alt+Enter`/`Shift+Enter` newline, `↑`/`↓` prompt history, `Ctrl+C` turn cancellation without exiting, `Ctrl+D` quit, and `?` help overlay.
  - **Toggleable Tabbed Inspector Overlay (`Tab` / `F2`)**: Inspect **Overview**, **Files**, and **Schema** tabs mid-session without losing transcript scroll position.
  - **Non-TTY & `--plain` Fallback**: Automatically falls back to a line-based REPL when stdin/stdout is not a TTY or when `--plain` is passed (`dendro chat <path> --plain`) for piped/scripted workflows.
  - **Slash Commands**: `/overview`, `/files`, `/schema`, `/model`, `/version`, `/export [--clean] [path]`, `/reset`, `/clear`, `/help`, `/quit` (`/exit`).
  - **Markdown Transcript Export (`Ctrl+E` or `/export [--clean] [path]`)**: Powered by `internal/transcript`, writes a self-contained Markdown report containing session metadata, Q&A turns, and collapsible `<details>` tool-call traces by default (`--clean` omits tool traces).

### 3.6 OpenAI-Compatible Provider Configuration & Onboarding (`dendro init`)
- **Interactive & Scriptable Setup (`dendro init`)**:
  - Discovers available models from `<base_url>/models` (surfacing detected context window metadata and actionable `401`/`403` auth errors) and writes validated configuration to `~/.config/dendro/config.json` (or `./.dendro.json` with `--local`, or `--config <path>`) atomically with `0o600` permissions.
  - Supports `--yes` non-interactive setup (auto-selecting the first discovered model), `--force` overwrite protection, `--json` output (with `api_key` redacted/omitted), and loopback vs. remote API key hygiene (never silently copying `DENDRO_API_KEY` into plaintext JSON for remote hosts).
- **Default Configuration**:
  - Base URL: `http://localhost:11434/v1`
  - Model: `ggml-org/gpt-oss-20b-GGUF:mxfp4`
  - API Key: `local-key`
  - Context Window: `0` (auto-detect via `/v1/models`, `/props`, `/api/show`, falling back to `8192` for `granite`/`3b`/`7b`/`8b`/`mini`/`phi` and `65536` otherwise)
- **Universal Compatibility & Local Overrides**:
  - Supports **8K to 64K+ context windows** (including 3B–8B models such as **IBM Granite 4.2 8B / 3B**) via `--context-window`, `DENDRO_CONTEXT_WINDOW` / `OPENAI_CONTEXT_WINDOW`, `.dendro.json` `"context_window"`, or automatic provider detection.
  - Configurable via a local configuration file (e.g., `.dendro.json` / `~/.config/dendro/config.json`, gitignored in the workspace for machine-specific endpoints; supports `"stream": true|false`), environment variables (`DENDRO_BASE_URL`, `DENDRO_MODEL`, `DENDRO_API_KEY`, `DENDRO_CONTEXT_WINDOW`, `DENDRO_STREAM` or standard `OPENAI_BASE_URL`, `OPENAI_API_KEY`, `OPENAI_CONTEXT_WINDOW`), or CLI flags (`--config`, `--base-url`, `--model`, `--api-key`, `--timeout`, `--context-window`, `--stream`, `--no-stream`) so it works seamlessly with any OpenAI-compatible local or cloud server.

---

## 4. Non-Goals (Initial Scope)
- Real-time distributed log shipping / daemon ingestion (e.g., acting as a network syslog server or Fluentd replacement).
- Graphical web frontend or heavy external database servers (e.g., Elasticsearch/ClickHouse clusters).
- Requiring vector embeddings or an external embedding model to function.
- Relying on external services for core parsing or indexing.

---

## 5. Roadmap & Milestones
- **MVP (v0.1)**: Basic CLI, JSONL ingestion, timestamp parsing, schema inference, simple LLM query.
- **v0.2**: Syslog support, logfmt parsing, multi-file indexing.
- **v0.3**: Agentic tool-calling, citation generation, context window handling.
- **v0.4**: Interactive REPL, advanced query tools, performance tuning.
- **v0.5**: Full feature set, documentation, CI/CD, packaging.

---

## 6. Contributing & Community
- All contributions welcome! Please use the structured GitHub Issue Forms (`.github/ISSUE_TEMPLATE/bug_report.yml`, `.github/ISSUE_TEMPLATE/feature_request.yml`) or open a Pull Request.
- Community participation is governed by the Contributor Covenant v2.1 (`CODE_OF_CONDUCT.md`); security vulnerabilities must be reported privately per `SECURITY.md`.
- Follow the coding standards, `gofmt -s`, `go vet`, and `CGO_ENABLED=0` test gates described in `CONTRIBUTING.md`.

---

## 7. License
MIT

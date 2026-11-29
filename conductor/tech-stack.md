# Technical Blueprint & Stack (`dendro`)

## 1. Language & Runtime
- **Language**: Go (`go 1.26+`, standard module layout)
- **Binary & Module Name**: `dendro` (module `dendro`)
- **License**: MIT (`LICENSE`)
- **Design Philosophy**:
  - Fast, single-binary distribution with **zero external runtime server dependencies** (apart from the configured OpenAI-compatible LLM endpoint).
  - Prefer Go's standard library (`net/http`, `encoding/json`, `bufio`, `regexp`, `time`, `context`, `log/slog`, `os`, `path/filepath`) wherever clean and practical, using pure-Go packages so cross-compilation (`CGO_ENABLED=0`) remains effortless.

---

## 2. Architecture Overview

```mermaid
flowchart TD
    CLI["CLI / Interactive REPL (cmd/dendro)"] --> Engine["Workspace & Ingestion Engine (internal/ingest)"]
    CLI --> Agent["Tool-Calling LLM Agent (internal/agent)"]
    
    Engine --> Detector["Format & Timestamp Detector (internal/parser)"]
    Detector --> JSONL["JSON / JSONL Parser"]
    Detector --> Syslog["Syslog (RFC 3164 / 5424) & Logfmt Parser"]
    
    Engine --> Store["Hybrid Query & Index Engine (internal/store)"]
    Engine --> Profiler["Field & Schema Profiler (internal/schema)"]
    
    Profiler --> LLMClient["OpenAI-Compatible Client (internal/llm)"]
    Agent --> LLMClient
    Agent --> Tools["Deterministic Log Query Tools (internal/tools)"]
    Tools --> Store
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
    1. **JSONL / JSON**: Lines starting with `{` and valid JSON objects. Extracts standard fields via heuristic synonym maps (`timestamp`/`@timestamp`/`ts`/`time`/`date`, `level`/`severity`/`lvl`/`log.level`, `message`/`msg`/`log`, `service`/`app`/`logger`, `host`/`hostname`, `pid`) and treats all remaining keys (including flattened dotted paths like `http.status_code`) as candidate dynamic fields.
    2. **Syslog RFC 5424**: `<PRI>VERSION TIMESTAMP HOSTNAME APP-NAME PROCID MSGID [STRUCTURED-DATA] MSG`. Parses structured data `[id k="v" ...]` and any trailing `key=value` or JSON payload in `MSG`.
    3. **Syslog RFC 3164 & Common Text Logs**: `TIMESTAMP HOSTNAME APP[PID]: MSG` or `TIMESTAMP [LEVEL] APP: MSG`. Extracts trailing `key=value` pairs (logfmt) or inline patterns (IP addresses, HTTP status/method, durations, UUIDs) as candidate fields.
- **Zero-Prompt Timestamp Engine**:
  - Ordered layout matcher + fast path caching per file: Once a file's timestamp layout is identified on the first lines, subsequent lines try the cached layout first (`O(1)` layout selection) before falling back to the full parser chain.
  - Handles ISO-8601 / RFC 3339, RFC 3164 (with smart year inference from file `ModTime`), Apache/Nginx CLF, custom date-times, and numeric/string Unix epochs (auto-distinguishing seconds, milliseconds, microseconds, and nanoseconds by magnitude).

### 2.3 Schema Discovery & Educated Field Inference (`internal/schema`)
- **Deterministic Field Profiler**:
  - Tracks field name, source (`canonical`, `json_key`, `syslog_sd`, `logfmt_kv`, `extracted_token`), value data type distribution, non-null presence %, approximate distinct count, min/max (for numbers/timestamps), and up to 5 anonymized/truncated sample values.
- **LLM Semantic Inference**:
  - Sends the structured field profile + 5-10 diverse sample log lines to the OpenAI-compatible LLM using a structured JSON schema prompt.
  - Produces for each field:
    - `field_name`
    - `category` (`core` vs `inferred`)
    - `inferred_meaning` (concise human description)
    - `semantic_type` (e.g., `timestamp`, `severity`, `hostname`, `process_id`, `request_id`, `latency_ms`, `http_status`, `user_identifier`, `error_code`, etc.)
    - `confidence` (`high`, `medium`, `low`)
    - `evidence` (why the guess was made)

### 2.4 OpenAI-Compatible Client & Tool-Calling Agent (`internal/llm`, `internal/agent`)
- **Pure-Go HTTP Client (`internal/llm`)**:
  - Talks directly to `<base_url>/chat/completions` and `<base_url>/models` using standard `net/http`.
  - Supports OpenAI tool-calling (`tools`, `tool_calls`, `role: "tool"`).
  - Supports configurable parameters (resolved from code defaults -> local config file `.dendro.json` -> environment variables -> CLI flags):
    - `BaseURL`: default `http://localhost:11434/v1`
    - `Model`: default `ggml-org/gpt-oss-20b-GGUF:mxfp4`
    - `APIKey`: default `local-key`
    - `Timeout`: default `180s`
    - `MaxTurns`: default `12` tool-calling turns per question
- **Context-Window Guardrails**:
  - Designed specifically around a **64K token context budget** (typical for local `gpt-oss-20b`):
    - Tool outputs are automatically capped and paginated (e.g., max 50-100 matching log lines per tool call, with truncated ultra-long lines and summary counts of total matches).
    - Encourages the agent to use `aggregate_logs` and narrow `query_logs` filters (time windows, severities, field filters) rather than dumping raw logs.

---

## 3. Project Directory Structure

```text
dendro/
├── cmd/
│   └── dendro/
│       └── main.go              # Entrypoint & CLI subcommand routing (inspect, ask, chat)
├── conductor/
│   ├── product.md               # Product vision & requirements
│   ├── tech-stack.md            # Technical architecture & stack decisions
│   ├── workflow.md              # Spec-driven development & testing workflow
│   ├── tracks.md                # Registry of development tracks
│   └── tracks/                  # Detailed per-track spec.md & plan.md files
├── internal/
│   ├── config/                  # CLI flags & env var configuration loader
│   ├── parser/                  # Timestamp auto-detector, JSONL, RFC3164/5424 & logfmt parsers
│   ├── schema/                  # Deterministic field profiler & LLM semantic field inferrer
│   ├── store/                   # Streaming log indexer, byte-offset reader & query/aggregation engine
│   ├── llm/                     # OpenAI-compatible HTTP client (/models, /chat/completions with tools)
│   ├── agent/                   # Tool-calling log investigation loop & tool definitions
│   └── cli/                     # One-shot commands (inspect, ask) & interactive REPL (chat)
├── testdata/                    # Fixtures: syslog, JSONL, mixed multi-file directories
├── LICENSE                      # MIT License
├── go.mod
└── README.md
```

---

## 4. Coding & Testing Standards
- **Standard Formatting & Linting**: `gofmt -s -w .` (`test -z "$(gofmt -s -l .)"`) and `go vet ./...` must pass with zero warnings.
- **Unit & Integration Tests**:
  - Every package under `internal/` must have comprehensive table-driven unit tests (`*_test.go`).
  - LLM interactions (`internal/llm`, `internal/schema`, `internal/agent`) must be tested against deterministic `httptest.Server` mock OpenAI servers so `go test ./...` passes offline in milliseconds, plus optional live integration checks against the configured provider endpoint when available.

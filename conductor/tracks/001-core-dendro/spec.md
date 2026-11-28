# Track 001 Specification: Core Dendro Engine (`001-core-dendro`)

## 1. Objective
Build the complete v1 Go implementation of `dendro`: a single-binary CLI and interactive REPL that ingests single log files or directories of heterogeneous logs (JSON/JSONL and syslog/text), automatically detects and normalizes timestamps without user prompting, scales from small snippets to multi-gigabyte log files, discovers basic fields while providing LLM-assisted educated guesses for unknown/domain fields, and answers natural-language questions with exact file and line citations.

---

## 2. Functional Requirements

### FR-1: Provider & Runtime Configuration (`internal/config`)
- Precedence order (lowest to highest):
  1. Built-in public defaults:
     - `BaseURL`: `http://localhost:11434/v1`
     - `Model`: `ggml-org/gpt-oss-20b-GGUF:mxfp4`
     - `APIKey`: `local-key`
     - `Timeout`: `180s`
  2. Active configuration file (`.dendro.json` in current working directory, `~/.config/dendro/config.json`, or explicit `--config <path>`).
  3. Environment variables (`DENDRO_BASE_URL` / `OPENAI_BASE_URL`, `DENDRO_MODEL` / `OPENAI_MODEL`, `DENDRO_API_KEY` / `OPENAI_API_KEY`).
  4. CLI flags (`--base-url`, `--model`, `--api-key`, `--timeout`, `--no-llm`, `--json`).
- `NoLLM`: `--no-llm` flag on `inspect` to allow instant deterministic-only schema inspection when offline.

### FR-2: Automatic Timestamp Detection & Normalization (`internal/parser`)
- Automatically detect and parse timestamps from both structured keys and unstructured line prefixes without user format configuration:
  - **ISO-8601 / RFC 3339**: `2026-11-27T18:58:37Z`, `2026-11-27T18:58:37.123456-05:00`, `2026-11-27 18:58:37.123`, `2026-11-27 18:58:37,123`
  - **Syslog RFC 3164**: `Nov 27 18:58:37` or `Nov  7 08:01:02` (infer missing year from reference/file modification time)
  - **Syslog RFC 5424**: `<165>1 2026-11-27T18:58:37.000Z ...`
  - **Apache / Nginx Common Log Format**: `27/Nov/2026:18:58:37 -0500`
  - **RFC 1123 / RFC 2822** and slash-delimited dates (`2026/11/27 18:58:37`)
  - **Unix Epochs**: numeric or string epoch values in seconds (`10` digits / float), milliseconds (`13` digits), microseconds (`16` digits), or nanoseconds (`19` digits).
- Cache the winning timestamp layout per file for fast-path parsing, falling back to full detection if a line diverges.
- Normalize all parsed timestamps to UTC (`time.Time`) and record the detected layout name (e.g., `rfc3339`, `rfc3164`, `unix_ms`, `iso8601_space_comma`).

### FR-3: Multi-Format Log Parsing (`internal/parser`)
- **JSON / JSONL Parser**:
  - Parse flat and nested JSON objects per line (flattening nested objects using dot notation, e.g., `http.request.method`, up to configurable depth).
  - Map well-known synonyms to canonical fields:
    - `Timestamp`: `timestamp`, `@timestamp`, `ts`, `time`, `date`, `datetime`, `logged_at`
    - `Severity`: `level`, `severity`, `lvl`, `log.level`, `loglevel`, `status` (normalized to `TRACE`, `DEBUG`, `INFO`, `WARN`, `ERROR`, `FATAL`, `UNKNOWN`)
    - `Host`: `host`, `hostname`, `node`, `server`, `host.name`
    - `Service`: `service`, `app`, `application`, `logger`, `component`, `program`, `service.name`
    - `PID`: `pid`, `procid`, `process_id`, `process.pid`
    - `Message`: `message`, `msg`, `log`, `text`, `body`
  - Preserve all remaining JSON keys in `Fields map[string]any` for profiling and querying.
- **Syslog & Semi-Structured Text Parser**:
  - **RFC 5424**: Extract `<PRI>` (decoding facility + severity), `VERSION`, `TIMESTAMP`, `HOSTNAME`, `APP-NAME`, `PROCID`, `MSGID`, `[STRUCTURED-DATA]` parameters, and `MSG`.
  - **RFC 3164**: Extract optional `<PRI>`, `TIMESTAMP`, `HOSTNAME`, `APP[PID]:`, and `MSG`. Infer severity from `<PRI>` if present or from severity keywords in `MSG` (`ERROR`, `WARN`, `INFO`, `DEBUG`, `CRITICAL`, `FATAL`, `panic`, `failed`).
  - **Generic Timestamped Text + Logfmt**: For non-syslog text lines starting with a timestamp (e.g., `2026-11-27 18:00:01 [WARN] auth-service: login failed user=alice ip=10.0.0.4 latency_ms=42`), extract timestamp, severity, component, message, and any embedded `key=value` pairs or inline tokens (IPv4/IPv6, UUIDs, HTTP status/methods) as dynamic fields.
  - **Multiline Continuation**: Attach stack-trace or continuation lines (lines without a leading timestamp and not valid JSON) to the preceding log entry or index them with the preceding entry's timestamp and file context.

### FR-4: Scale-Agnostic Streaming Index & Store (`internal/store`)
- Accept a single file path or a directory path (discovering readable log files while skipping binaries, `.git`, and compressed archives).
- **Compact In-Memory Metadata + Byte-Offset Index**:
  - Do **not** store full raw log text or full `map[string]any` for millions of lines in RAM.
  - Instead, store a compact per-record index entry:
    - `FileID uint16`, `LineNum uint32`, `ByteOffset int64`, `ByteLen uint32`, `TimestampUnixNano int64`, `Severity SeverityLevel`
  - Maintain inverted/summary statistics during the streaming scan and fetch/re-parse raw lines on demand via `os.File.ReadAt(buf, offset)` when returning query matches or context lines.
  - For files exceeding a fast-scan threshold or when sampling for schema profiling, use reservoir sampling + head/tail sampling so memory footprint remains bounded even on multi-GB logs.
- Support rich deterministic queries over the store:
  - Filter by `FilePattern`, `StartTime`, `EndTime`, `Severities`, `FieldEquals` / `FieldContains`, `QuerySubstring` / `Regex`, and `Limit` / `Offset`.
  - Aggregate counts grouped by `severity`, `file`, `service`, `host`, `field:<name>`, or `time_bucket` (`1m`, `5m`, `1h`, `1d`).
  - Fetch surrounding context by line number (`file`, `line`, `before`, `after`) or cross-file time window (`timestamp`, `window_duration`).

### FR-5: Schema Discovery & Educated Field Guesses (`internal/schema`)
- **Basic / Canonical Field Identification**:
  - Deterministically report which canonical fields (`timestamp`, `severity`, `host`, `service`, `pid`, `message`) are present in each file/dataset, which raw keys or syntax patterns mapped to them, and the detected timestamp format(s).
- **Dynamic Field Profiling**:
  - For all additional discovered fields (JSON keys, RFC 5424 structured data keys, logfmt `key=value` keys, and recurring extracted patterns), compute:
    - Presence percentage, inferred data/pattern type (`string`, `integer`, `float`, `boolean`, `ip_address`, `uuid`, `timestamp`, `duration`, `http_status`, `url`, `path`, `enum`), distinct value count (up to cap), and up to 5 representative sample values.
- **LLM Educated Field Guesses**:
  - Send the deterministic field statistics and a handful of representative sample lines to the configured LLM to synthesize:
    - **Educated Guess / Description**: What the field represents in context.
    - **Semantic Role**: e.g., `correlation_id`, `user_id`, `network_endpoint`, `performance_metric`, `error_detail`, `business_entity`.
    - **Confidence**: `high`, `medium`, or `low` with a short rationale.
  - Gracefully degrade to deterministic heuristics if the LLM is unreachable or `--no-llm` is passed.

### FR-6: Agentic Q&A & CLI Commands (`internal/agent`, `internal/cli`, `cmd/dendro`)
- Equip the tool-calling agent with 5 deterministic tools:
  1. `get_log_overview`
  2. `get_inferred_schema`
  3. `query_logs`
  4. `aggregate_logs`
  5. `get_log_context`
- Enforce citation formatting (`[relative/path.log:LINE]`) in the agent system prompt and tool responses.
- Provide three primary CLI subcommands:
  1. `dendro inspect <path> [--no-llm] [--json]`
  2. `dendro ask <path> "<question>"`
  3. `dendro chat <path>` (interactive REPL with multi-turn memory and `/schema`, `/files`, `/overview`, `/help`, `/quit` commands).

---

## 3. Acceptance Criteria
1. **Format & Timestamp Coverage**: Unit tests verify automatic parsing of JSONL logs, RFC 3164 syslog, RFC 5424 syslog, and text+logfmt logs across ISO-8601/RFC3339, BSD syslog timestamps, Apache CLF, and Unix epochs (s/ms/us/ns) without specifying format flags.
2. **Scale & Memory Efficiency**: Benchmarks/tests confirm that scanning and querying a synthetic large log file (e.g., 100,000+ lines) completes in seconds using byte-offset indexing and bounded sampling without loading all raw lines into memory.
3. **Field Identification & Educated Guesses**: `dendro inspect` identifies canonical fields (`timestamp`, `severity`, `host`, `service`, `pid`, `message`) and outputs educated semantic guesses (with confidence levels) for custom/non-standard fields.
4. **Grounded Agentic Q&A**: `dendro ask` and `dendro chat` execute multi-step tool calls against the local index (tested both via mock OpenAI server in `go test` and live against the active configured endpoint if online) and return answers citing `[file:line]`.
5. **Clean Build & Test Suite**: `go test -race ./...` and `go vet ./...` pass with 0 errors.

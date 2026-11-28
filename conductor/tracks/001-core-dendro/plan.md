# Track 001 Implementation Plan (`001-core-dendro`)

## Overview
This plan breaks Track 001 into 6 sequential, testable checkpoints. Each checkpoint has clear deliverables and verification commands.

---

## Checkpoint 1: Go Module Bootstrap & Configuration (`internal/config`)
- [x] Initialize `go.mod` (`module dendro`).
- [x] Create `.gitignore` (ignoring `.dendro.json`, `bin/`, etc.) and create the active local `.dendro.json` configuration file for local environment & testing.
- [x] Implement `internal/config`:
  - Configuration struct supporting `BaseURL` (built-in default `http://localhost:11434/v1`), `Model` (default `ggml-org/gpt-oss-20b-GGUF:mxfp4`), `APIKey` (default `local-key`), `Timeout` (`180s`), `MaxTurns` (`12`), `NoLLM` (`bool`), and `JSONOutput` (`bool`).
  - Automatic loading from `.dendro.json` (or `--config`), environment variable resolution (`DENDRO_*` with fallback to `OPENAI_*`), and CLI flag binding helpers.
- [x] Write unit tests in `internal/config/config_test.go` verifying defaults, config file loading, env overrides, and flag precedence.
- **Verification**: `go test ./internal/config/... -v`

---

## Checkpoint 2: Zero-Prompt Timestamp & Multi-Format Log Parser (`internal/parser`)
- [ ] Implement `internal/parser/timestamp.go`:
  - Auto-detection across RFC 3339 / ISO-8601 variants (with `T` or space, `.` or `,` fractional seconds, `Z` or `±HH:MM` or timezone-less), RFC 3164 BSD syslog (`Mmm dd hh:mm:ss` with reference year inference), Apache CLF, slash dates, and Unix epochs (s, ms, us, ns).
  - Per-file `TimestampDetector` that caches the last matched layout for `O(1)` fast-path parsing.
- [ ] Implement `internal/parser/record.go` & format parsers:
  - Unified `ParsedRecord` struct (`Format`, `Timestamp`, `TimestampLayout`, `RawTimestamp`, `Severity`, `Host`, `Service`, `PID`, `Message`, `Fields map[string]any`).
  - `jsonl.go`: JSON/JSONL parser with canonical synonym mapping (`ts`/`@timestamp`, `level`/`severity`, `msg`/`message`, etc.), nested dot-flattening, and dynamic field extraction.
  - `syslog.go`: RFC 5424 parser (PRI facility/severity decoding, structured data `[id k="v"]`), RFC 3164 parser (`Mmm dd hh:mm:ss host app[pid]: msg`), and generic timestamped text + logfmt (`key=value`) extractor.
- [ ] Write comprehensive table-driven unit tests in `internal/parser/parser_test.go` covering all log formats, timestamp layouts, severity normalizations, and edge cases (long lines, multiline continuations, malformed lines).
- **Verification**: `go test ./internal/parser/... -v`

---

## Checkpoint 3: Streaming Byte-Offset Store & Deterministic Query Engine (`internal/store`)
- [ ] Implement `internal/store/store.go`:
  - Single-file and recursive directory log file discovery (filtering out binary files and hidden directories).
  - Resizable streaming line reader (using `bufio.Reader`) that records exact byte offsets (`Offset int64`, `Length uint32`) and line numbers (`LineNum uint32`).
  - Compact in-memory index entry (`CompactEntry`: `FileID`, `LineNum`, `ByteOffset`, `ByteLen`, `TimestampNano`, `Severity`) plus `os.File.ReadAt` random-access line loader and on-demand parser.
  - Stratified/reservoir sampling buffer so schema discovery works rapidly even on multi-GB files without retaining every parsed `map[string]any` in memory.
- [ ] Implement `internal/store/query.go`:
  - `Overview()`: Per-file and global line counts, format breakdown, min/max timestamps, and severity distribution.
  - `Query(QueryFilter)`: Filter by time window (`StartTime`, `EndTime`), file glob/name, severity set, field key/value predicates, and substring/regex search with pagination (`Limit`, `Offset`).
  - `Aggregate(AggregateRequest)`: Group and count by `severity`, `file`, `service`, `host`, `field:<key>`, or `time_bucket` (`1m`, `5m`, `15m`, `1h`, `1d`).
  - `GetContext(ContextRequest)`: Retrieve `±N` lines around `file:line` or all cross-file events within `±Δt` of a target timestamp.
- [ ] Write unit and large-file scale tests in `internal/store/store_test.go` (including a 100k+ line synthetic benchmark/test).
- **Verification**: `go test ./internal/store/... -v`

---

## Checkpoint 4: OpenAI-Compatible Client & Educated Schema Inference (`internal/llm`, `internal/schema`)
- [ ] Implement `internal/llm/client.go`:
  - Pure-Go OpenAI-compatible HTTP client supporting `CheckHealth(ctx)` (`GET /models`) and `ChatCompletion(ctx, req)` (`POST /chat/completions` with `messages`, `tools`, `tool_calls`, `temperature`).
  - Clean error handling and timeout controls.
- [ ] Implement `internal/schema/profiler.go` & `infer.go`:
  - Deterministic field profiler that inspects canonical fields (`timestamp`, `severity`, `host`, `service`, `pid`, `message`) and dynamic fields (presence %, heuristic value pattern type: `ip`, `uuid`, `int`, `float`, `bool`, `duration`, `http_status`, `url`, `enum`, `string`, distinct cardinality, and top sample values).
  - Heuristic baseline guesser (provides instant baseline semantic descriptions for common patterns and key names even before/without LLM).
  - LLM semantic enhancer (`EnrichWithLLM`): sends compact field summaries + representative sample lines to the LLM and parses structured educated guesses (`inferred_meaning`, `semantic_type`, `confidence`, `evidence`) with graceful fallback if offline.
- [ ] Write unit tests in `internal/llm/client_test.go` and `internal/schema/schema_test.go` using `httptest.Server`.
- **Verification**: `go test ./internal/llm/... ./internal/schema/... -v`

---

## Checkpoint 5: Tool-Calling Investigation Agent (`internal/agent`)
- [ ] Implement `internal/agent/tools.go` & `agent.go`:
  - Register the 5 deterministic log tools (`get_log_overview`, `get_inferred_schema`, `query_logs`, `aggregate_logs`, `get_log_context`) with JSON schemas compatible with OpenAI tool-calling and `gpt-oss-20b`.
  - Cap tool output sizes (default max 50 lines per `query_logs` call, max 500 chars per line preview) so multi-turn investigations always stay within the 64K context window.
  - Multi-turn conversation loop supporting both one-shot questions and persistent chat history for the REPL, requiring `[file:line]` citations in answers.
- [ ] Write end-to-end agent tool-calling tests in `internal/agent/agent_test.go` using a mock OpenAI tool-calling server.
- **Verification**: `go test ./internal/agent/... -v`

---

## Checkpoint 6: CLI Commands, Interactive REPL & Sample Fixtures (`internal/cli`, `cmd/dendro`, `testdata/`)
- [ ] Create realistic sample log fixtures in `testdata/`:
  - `testdata/syslog/auth.log` (RFC 3164 BSD syslog)
  - `testdata/syslog/gateway.log` (RFC 5424 syslog with structured data)
  - `testdata/jsonl/api_server.jsonl` (JSONL with custom/opaque fields like `req_dur_ms`, `x_trace_id`, `uid`, `upstream_addr`)
  - `testdata/mixed/` (directory combining syslog + JSONL with overlapping timestamps for cross-file correlation).
- [ ] Implement `internal/cli` & `cmd/dendro/main.go`:
  - `dendro inspect <path> [--no-llm] [--json]`
  - `dendro ask <path> "<question>"`
  - `dendro chat <path>` (interactive REPL with `/schema`, `/overview`, `/files`, `/help`, `/quit`).
- [ ] Write CLI integration tests and README documentation.
- [ ] Run full test suite (`go test -race ./...`, `go vet ./...`) and perform a live test against the active local `.dendro.json` endpoint (if online).
- **Verification**: `go test -race ./... && go vet ./... && go build -o bin/dendro ./cmd/dendro`

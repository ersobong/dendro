# Dendro

## Overview / Etymology

**Dendro (`dendro`)** – named after *dendrochronology*, the science of reading rings in timber/logs to reconstruct timelines of events.  It is a local‑first, AI‑assisted log parser, schema discovery, and timeline Q&A CLI written in Go (`go 1.26+`).  The project is MIT‑licensed and has **zero external runtime dependencies** beyond an OpenAI‑compatible LLM endpoint.

## Key Features

- **Zero‑Prompt Multi‑Format Ingestion** – Accepts single files or recursive directories of:
  - JSON / JSONL
  - RFC 5424 syslog (with structured data)
  - RFC 3164 BSD syslog
  - Timestamped text + `logfmt`

- **Automatic Timestamp Detection & UTC Normalization** – Supports RFC 3339 / ISO‑8601, BSD syslog (with smart reference‑year and leap‑year/rollover inference), Apache CLF, RFC 1123/2822, slash dates, and Unix epochs (`s`, `ms`, `us`, `ns`).  Per‑file `O(1)` layout caching keeps detection fast.

- **Scale‑Agnostic Hybrid Architecture** – Compact in‑memory metadata + byte‑offset indexing (`os.File.ReadAt`) and bounded head+reservoir sampling.  Handles both small snippets and multi‑gigabyte logs within a 64K-token LLM context window.

- **Schema Discovery & Educated Field Inference** – Deterministic canonical field identification (`timestamp`, `severity`, `host`, `service`, `pid`, `message`) plus statistical dynamic field profiling.  LLM‑inferred semantic descriptions and confidence scores are attached.

- **Grounded Natural‑Language Q&A & Timeline Correlation** – A tool‑calling investigation agent with the following tools:
  - `get_log_overview`
  - `get_inferred_schema`
  - `query_logs`
  - `aggregate_logs`
  - `get_log_context`

  Answers include `[file:line]` citations.

## CLI Commands

```bash
# Inspect logs – deterministic, no LLM
$ dendro inspect <path> [--no-llm] [--json]

# Ask a question – uses LLM by default
$ dendro ask <path> "<question>"

# Interactive chat – REPL with commands
$ dendro chat <path>
# REPL commands: /overview, /files, /schema, /model, /reset, /help, /quit
```

All Track 001 CLI commands (`inspect`, `ask`, `chat`) and packages (`cmd/dendro`, `internal/config`, `internal/parser`, `internal/store`, `internal/llm`, `internal/schema`, `internal/agent`, `internal/cli`, and `testdata/`) are complete.  The `--no-llm` flag makes inspection fully offline.

## Configuration & Precedence

Dendro resolves configuration in the following order (highest precedence last):

1. **Built‑in defaults**
   ```json
   {
     "base_url": "http://localhost:11434/v1",
     "model": "ggml-org/gpt-oss-20b-GGUF:mxfp4",
     "api_key": "local-key",
     "timeout_seconds": 180,
     "max_turns": 12
   }
   ```
2. **Config file** – `.dendro.json` in the working directory, `~/.config/dendro/config.json`, or a path supplied with `--config <path>`.  Example:
   ```json
   {
     "base_url": "http://localhost:11434/v1"
   }
   ```
3. **Environment variables** – `DENDRO_BASE_URL` / `OPENAI_BASE_URL`, `DENDRO_MODEL` / `OPENAI_MODEL`, `DENDRO_API_KEY` / `OPENAI_API_KEY`, `DENDRO_TIMEOUT_SECONDS`, `DENDRO_MAX_TURNS`.
4. **CLI flags** – `--config`, `--base-url`, `--model`, `--api-key`, `--timeout`, `--max-turns`, `--no-llm`, `--json`.

## Project Structure & Development Quickstart

```
├── cmd/dendro/          # CLI entry point
├── conductor/           # Tracks, product docs, workflow
├── internal/config/     # Configuration handling
├── internal/parser/     # Log parsing logic
├── internal/store/      # In‑memory store & query engine
├── internal/schema/     # Schema inference
├── internal/llm/        # LLM abstraction
├── internal/agent/      # Investigation agent
├── internal/cli/        # CLI helpers
├── testdata/            # Sample logs for tests
├── LICENSE
├── go.mod
├── README.md
└── CONTRIBUTING.md
```

> **Status**: all 6 checkpoints of Track 001 are complete.

### Build, Format, Vet, Test

```bash
# Format source files
$ gofmt -s -w .

# Static analysis
$ go vet ./...

# Run tests
$ go test -v ./...

# Build the binary
$ go build -o bin/dendro ./cmd/dendro

# Quickstart examples against testdata/mixed
$ ./bin/dendro inspect testdata/mixed --no-llm
$ ./bin/dendro inspect testdata/mixed
$ ./bin/dendro ask testdata/mixed "Which trace_id experienced an upstream error or timeout, and what happened across the logs?"
$ ./bin/dendro chat testdata/mixed
```

For contribution guidelines, see the [CONTRIBUTING.md](CONTRIBUTING.md) file.  The project is licensed under the MIT license – see the [LICENSE](LICENSE) file.


# Dendro

**Dendro (`dendro`)** is a lightweight, local-first CLI for **consultants, IT engineers, and security analysts** who need to drop onto a set of unfamiliar log files and start asking questions right away—without writing custom parsers, normalizing timestamps, setting up a SIEM/pipeline, or manually slicing files with `grep`, `awk`, and `jq`.

Point `dendro` at a single log file or a directory of mixed logs and it automatically detects formats (JSON/JSONL, syslog, Apache/Nginx access logs, CSV/TSV, timestamped text/`logfmt`, gzip-compressed `.gz` logs, and native offline Windows Event Log `.evtx` files on both Linux and Windows), normalizes timestamps to UTC, infers field schemas, and lets you ask natural-language timeline and investigation questions backed by `[file:line]` citations. Because operational and security logs often contain sensitive organizational data, Dendro is **designed to run against a locally hosted LLM** (any OpenAI-compatible endpoint, including small 3B–8B models) so log files stay on your machine or private network. It ships as a single MIT-licensed `CGO_ENABLED=0` static Go binary with **zero external runtime dependencies** (using pure-Go MIT Bubble Tea packages for the interactive TUI) and supports fully offline deterministic inspection via `--no-llm`.

*Named after **dendrochronology**—the science of reading rings in timber to reconstruct timelines of events.*

![dendro interactive chat TUI](docs/assets/dendro-chat-tui.svg)

## Key Features

- **Zero‑Prompt Multi‑Format Ingestion** – Accepts single files or recursive directories of:
  - JSON / JSONL
  - RFC 5424 syslog (with structured data)
  - RFC 3164 BSD syslog
  - Apache / Nginx Common & Combined Access Logs (`access_log`) — parses UTC timestamps, maps HTTP status codes to canonical severity (`5xx` → `ERROR`, `4xx` → `WARN`, `1xx–3xx` → `INFO`), and extracts `remote_ip`, `method`, `path`, `protocol`, `status`, `bytes`, `referer`, `user_agent`, and trailing Nginx key-value attributes
  - CSV & TSV (`csv` / `tsv`) — RFC 4180 CSV and tab-delimited TSV via Go stdlib `encoding/csv`, mapping row-1 headers to canonical and dynamic fields while preserving 1-based file line numbers (`[events.csv:2]`)
  - Timestamped text + `logfmt`
  - Transparent Gzip (`.gz`) ingestion — detects `0x1f 0x8b` magic headers before binary classification, supports multi-stream `.gz` archives across all text-based formats (`*.log.gz`, `*.jsonl.gz`, `*.csv.gz`), enforces a 256 MiB per-file decompression cap (bomb guard), salvages partial valid lines with non-fatal warnings on truncated/corrupt streams, and preserves `[file.gz:line]` citations
  - Native offline Windows Event Log (`.evtx`) on both Linux and Windows — pure-Go `[MS-EVEN6]` `BinXml` parser with zero external dependencies, automatic `Audit Failure`/`Audit Success` keyword decoding, corrupt-chunk salvage, and cross-file UTC timeline correlation alongside Linux/application logs

- **Automatic Timestamp Detection & UTC Normalization** – Supports RFC 3339 / ISO‑8601, BSD syslog (with smart reference‑year and leap‑year/rollover inference), Apache CLF, RFC 1123/2822, slash dates, and Unix epochs (`s`, `ms`, `us`, `ns`).  Per‑file `O(1)` layout caching keeps detection fast.

- **Scale‑Agnostic Hybrid Architecture & Adaptive Context Budgeting** – Compact in‑memory metadata + byte‑offset indexing (`os.File.ReadAt`) and bounded head+reservoir sampling.  Automatically adapts prompt sizes, query limits, and line truncation across context windows from **8K tokens** (3B–8B models such as **IBM Granite 4.2 8B / 3B**) to **64K+ tokens**.

- **Batched Schema Discovery & Educated Field Inference** – Deterministic canonical field identification (`timestamp`, `severity`, `host`, `service`, `pid`, `message`) plus statistical dynamic field profiling.  LLM‑inferred semantic descriptions and confidence scores are attached using context-budgeted batching (`SchemaBatchSize` = 8 fields/batch in 8K mode) with graceful partial-batch fallback.

- **Grounded Natural‑Language Q&A & Small‑Model Resilience** – A tool‑calling investigation agent with compact flat schemas (< 800 tokens across all 5 tools):
  - `get_log_overview`
  - `get_inferred_schema`
  - `query_logs`
  - `aggregate_logs`
  - `get_log_context`

  Includes rolling tool-output compaction, atomic oldest-turn eviction, empty-response / `finish_reason: "length"` auto-compact retry with snapshot rollback, and resilient fallback tool-call parsing (`<tool_call>`, `[TOOL_CALLS]`, fenced/raw JSON, object/double-encoded arguments) for 3B–8B models.  Answers include `[file:line]` citations.

- **Modern Full‑Screen Chat TUI & Configurable SSE Streaming** – `dendro chat <path>` launches a 3-zone Bubble Tea terminal UI (pinned status bar, scrollable transcript viewport with Markdown rendering & `[file:line]` citation highlighting, multi-line composer & keybind footer) featuring token-by-token OpenAI-compatible SSE streaming (`--stream` on by default, `--no-stream` / `DENDRO_STREAM=false` / `"stream": false` opt-out, automatic non-SSE JSON fallback, and `stream: on/off` status in `/model`), a live spinner and real-time tool-call activity, `Ctrl+T` collapsible tool traces, a toggleable tabbed Inspector overlay (`Tab` / `F2` → Overview, Files, Schema), and automatic `--plain` / non-TTY REPL fallback.

- **Markdown Transcript Export** – Save investigations via `/export [--clean] [path]` or `Ctrl+E` as self-contained Markdown reports with session metadata, Q&A turns, and collapsible `<details>` tool-call traces by default (`--clean` omits tool traces).

## CLI Commands

```bash
# Configure an LLM endpoint & model interactively (or with --yes)
$ dendro init [--local] [--yes] [--force]

# Inspect logs – deterministic, no LLM
$ dendro inspect <path> [--no-llm] [--json]

# Ask a question – uses LLM by default (auto-detects context window or pass --context-window)
$ dendro ask <path> "<question>" [--context-window 8192] [--json]

# Interactive chat – full-screen Bubble Tea TUI (auto-falls back to --plain on non-TTY; --no-stream disables SSE streaming)
$ dendro chat <path> [--context-window 8192] [--plain] [--no-stream]
# Slash commands: /overview, /files, /schema, /model, /version, /export [--clean] [path], /reset, /clear (TUI), /help, /quit (/exit)
```

All CLI commands (`init`, `inspect`, `ask`, `chat`, `version`) and packages (`cmd/dendro`, `internal/config`, `internal/evtx`, `internal/evtxtest`, `internal/parser`, `internal/store`, `internal/llm`, `internal/schema`, `internal/agent`, `internal/transcript`, `internal/tui`, `internal/cli`, and `testdata/`) are complete. The `--no-llm` flag makes inspection fully offline, and `--plain` forces the classic line-based REPL.

### Chat TUI Keybindings

| Key | Action |
| :--- | :--- |
| `Enter` | Submit prompt or slash command |
| `Alt+Enter` / `Shift+Enter` | Insert newline in multi-line composer |
| `↑` / `↓` | Cycle prompt history (at top/bottom line of composer) |
| `PgUp` / `PgDn` / `Home` / `End` / Mouse | Scroll transcript viewport |
| `Tab` / `F2` | Toggle tabbed Inspector overlay (`Overview`, `Files`, `Schema`; switch tabs with `1`–`3` or `←`/`→`) |
| `Ctrl+T` | Expand / collapse tool-call traces in transcript |
| `Ctrl+E` | Export session transcript to Markdown (supports `--clean` and optional path) |
| `Ctrl+C` | Cancel active turn without exiting (or clear composer when idle) |
| `Ctrl+D` | Exit chat session |
| `?` | Toggle help overlay (when composer is empty) |

```bash
# Check version and build metadata
$ dendro --version
$ dendro version --json
# In chat REPL
$ dendro chat <path>
/version
```

### Windows Event Logs (`.evtx`)

Dendro natively ingests offline Windows Event Log (`.evtx`) files on both **Linux and Windows** using a pure-Go `[MS-EVEN6]` `BinXml` parser with zero external dependencies or Windows APIs. It decodes `System`, `EventData`, and `UserData` fields (including `event_id`, `channel`, `event_record_id`, `TargetUserName`, `IpAddress`, and `Audit Failure`/`Audit Success` `keywords`), indexes records with `os.File.ReadAt`, and correlates `.evtx` events in UTC alongside syslog and JSONL files:

```bash
# Inspect an offline .evtx file deterministically (works on Linux and Windows)
$ dendro inspect Security.evtx --no-llm

# Investigate mixed Windows .evtx + Linux syslog/JSONL artifacts in a triage directory
$ dendro ask ./triage-dir/ "Correlate failed Security logons with sshd auth failures around 14:31 UTC"
```

#### Optional: Exporting Live Windows Channels to JSONL for OS-Rendered Message Prose

`.evtx` files store event parameters rather than localized message prose (which Windows normally formats at display time using installed provider DLLs). When an analyst specifically wants Windows OS DLL-rendered English `Message` strings from a live Windows host, you can optionally export channels to BOM-free UTF-8 JSONL in PowerShell (Windows PowerShell 5.1 and PowerShell 7+):

```powershell
# Export from a live Windows channel (use an elevated prompt for Security)
$lines = Get-WinEvent -LogName System -MaxEvents 1000 | ForEach-Object { [pscustomobject]@{ timestamp = $(if ($_.TimeCreated) { $_.TimeCreated.ToUniversalTime().ToString("o") }); level = $(switch ($_.Level) { 1 { 'FATAL' } 2 { 'ERROR' } 3 { 'WARN' } 5 { 'DEBUG' } 0 { 'INFO' } 4 { 'INFO' } default { $_.LevelDisplayName } }); service = $_.ProviderName; host = $_.MachineName; pid = $_.ProcessId; event_id = $_.Id; record_id = $_.RecordId; message = $_.Message } | ConvertTo-Json -Compress }
[System.IO.File]::WriteAllLines((Join-Path $PWD 'system-events.jsonl'), [string[]]@($lines), [System.Text.UTF8Encoding]::new($false))

# Export from an offline .evtx file on a Windows host with matching provider DLLs (add -MaxEvents N for large files)
$lines = Get-WinEvent -Path .\Security.evtx | ForEach-Object { [pscustomobject]@{ timestamp = $(if ($_.TimeCreated) { $_.TimeCreated.ToUniversalTime().ToString("o") }); level = $(switch ($_.Level) { 1 { 'FATAL' } 2 { 'ERROR' } 3 { 'WARN' } 5 { 'DEBUG' } 0 { 'INFO' } 4 { 'INFO' } default { $_.LevelDisplayName } }); service = $_.ProviderName; host = $_.MachineName; pid = $_.ProcessId; event_id = $_.Id; record_id = $_.RecordId; message = $_.Message } | ConvertTo-Json -Compress }
[System.IO.File]::WriteAllLines((Join-Path $PWD 'security-events.jsonl'), [string[]]@($lines), [System.Text.UTF8Encoding]::new($false))
```

Then run `dendro inspect`, `dendro ask`, or `dendro chat` directly on the `.evtx` file, exported `.jsonl` file, or mixed directory.

## Configuration & Precedence

Run `dendro init` for guided setup (writes `~/.config/dendro/config.json` globally or `./.dendro.json` with `--local`, using `0600` file permissions), or use `--yes` for one-line provider configuration:

```bash
# Interactive setup wizard (discovers models from <base_url>/models)
$ dendro init

# Ollama (local default)
$ dendro init --yes --base-url http://localhost:11434/v1

# Microsoft Foundry Local (check port via `foundry service status`, e.g. with phi-4-mini)
$ dendro init --yes --base-url http://127.0.0.1:<port>/v1 --model phi-4-mini

# LM Studio
$ dendro init --yes --base-url http://localhost:1234/v1

# llama.cpp (llama-server)
$ dendro init --yes --base-url http://localhost:8080/v1

# OpenAI or remote endpoint (reads DENDRO_API_KEY at runtime without saving plaintext key)
$ DENDRO_API_KEY=sk-... dendro init --yes --base-url https://api.openai.com/v1
```

Dendro resolves configuration in the following order (highest precedence last):

1. **Built‑in defaults**
   ```json
   {
     "base_url": "http://localhost:11434/v1",
     "model": "ggml-org/gpt-oss-20b-GGUF:mxfp4",
     "api_key": "local-key",
     "timeout_seconds": 180,
     "max_turns": 12,
     "context_window": 0,
     "stream": true
   }
   ```
   When `context_window` is `0` (auto-detect), Dendro probes `<base_url>/models` (`max_model_len`, `context_length`, `context_window`, `n_ctx`, `meta.n_ctx_train`), `<origin>/props`, and `<origin>/api/show`, falling back to `8192` tokens for small-model identifiers (`granite`, `3b`, `7b`, `8b`, `mini`, `phi`) and `65536` otherwise.
2. **Config file** – `.dendro.json` in the working directory, `~/.config/dendro/config.json`, or a path supplied with `--config <path>`.  Example for an 8K local model:
   ```json
   {
     "base_url": "http://localhost:11434/v1",
     "model": "granite4.2:8b",
     "context_window": 8192,
     "stream": true
   }
   ```
3. **Environment variables** – `DENDRO_BASE_URL` / `OPENAI_BASE_URL`, `DENDRO_MODEL` / `OPENAI_MODEL`, `DENDRO_API_KEY` / `OPENAI_API_KEY`, `DENDRO_TIMEOUT_SECONDS`, `DENDRO_MAX_TURNS`, `DENDRO_CONTEXT_WINDOW` / `OPENAI_CONTEXT_WINDOW`, `DENDRO_STREAM`.
4. **CLI flags** – `--config`, `--base-url`, `--model`, `--api-key`, `--timeout`, `--max-turns`, `--context-window`, `--stream`, `--no-stream`, `--no-llm`, `--json`, `--plain`.

## Prebuilt Releases & Version Verification

- **Downloading Prebuilt Binaries or Installing with Go**:
  - **Prebuilt Releases**: GitHub Releases provides static binaries for **Linux x64** (`dendro-<version>-linux-amd64`), **Windows 11 x64** (`dendro-<version>-windows-amd64.exe`), **macOS Apple Silicon** (`dendro-<version>-darwin-arm64`), and **macOS Intel** (`dendro-<version>-darwin-amd64`), plus a tracked-only source snapshot (`dendro-<version>-source.tar.gz`) and `SHA256SUMS.txt` for checksum verification (`sha256sum -c --ignore-missing SHA256SUMS.txt` on Linux; `shasum -a 256 -c --ignore-missing SHA256SUMS.txt` on macOS; `Get-FileHash` in PowerShell on Windows). On macOS, unsigned downloads can be cleared for execution with `chmod +x ./dendro-... && xattr -d com.apple.quarantine ./dendro-...`.
  - **Go Install (once public)**: `go install github.com/ersobong/dendro/cmd/dendro@latest` automatically embeds the released module version via `debug.ReadBuildInfo()`.
- **Checking Version & Build Metadata**: Run `dendro --version`, `dendro version --json` (prints `version`, `build`, optional `branch`, `commit`, `build_date`, and `go_version`), or `/version` inside `dendro chat`.
- **Versioning Precedence**: `dendro` resolves its version in 3 layers: (1) explicit `-ldflags` (`make build` or CI/Release), (2) Go module/VCS version from `debug.ReadBuildInfo().Main.Version` (`go install ...@latest`, or bare `go build ./cmd/dendro` inside a Git checkout on Go 1.24+), and (3) `"dev"` when VCS metadata is unavailable (e.g., `go build -buildvcs=false` or a `source.tar.gz` archive without `.git`).
- **Triggering an On-Demand Release (Maintainers)**: Trigger from the GitHub Actions UI (**Actions** → **Release** → **Run workflow** on `main` with `version` and optional `prerelease`), or via the GitHub CLI:
  ```bash
  gh workflow run release.yml --ref main -f version=v0.1.0
  ```

## Project Structure & Development Quickstart

```
├── .github/
│   ├── ISSUE_TEMPLATE/  # Bug report & feature request forms + security redirect
│   ├── workflows/       # CI & on-demand multi-platform release workflows
│   └── dependabot.yml   # Automated GitHub Actions dependency updates
├── cmd/dendro/          # CLI entry point
├── conductor/           # Tracks, product docs, workflow
├── docs/assets/         # TUI visual assets (dendro-chat-tui.svg)
├── internal/config/     # Configuration & context-budget policy
├── internal/evtx/       # Pure-Go offline Windows Event Log (.evtx / BinXml) parser
├── internal/evtxtest/   # Deterministic synthetic .evtx binary fixture builder for tests
├── internal/parser/     # Log parsing logic (JSONL, syslog, access_log, CSV/TSV, logfmt)
├── internal/store/      # In‑memory store, gzip adapter & query engine
├── internal/schema/     # Schema inference & batched LLM enrichment
├── internal/llm/        # OpenAI-compatible client (SSE streaming & context auto-detection)
├── internal/agent/      # Investigation agent, compaction & tool parser
├── internal/transcript/ # Session recorder & Markdown transcript exporter
├── internal/tui/        # Bubble Tea 3-zone chat TUI, Markdown renderer & Inspector overlay
├── internal/cli/        # CLI subcommands (init, inspect, ask, chat, version), 3-layer versioning, TTY detection & --plain REPL fallback
├── testdata/            # Sample logs for tests
├── CODE_OF_CONDUCT.md   # Contributor Covenant v2.1
├── CONTRIBUTING.md
├── LICENSE
├── Makefile             # Local build/test/vet/fmt targets with git describe & branch ldflags
├── README.md
├── SECURITY.md
└── go.mod
```

> **Status**: Track 001 (Core Engine), Track 002 (Small LLM & 8K Context Window Support), Track 003 (GitHub Actions CI & On-Demand Release Pipeline), Track 004 (Offline Windows Event Log (`.evtx`) Support), Track 005 (Open-Source GitHub Security Policy & Workflow Hygiene), Track 006 (Modern Chat TUI & Markdown Transcript Export), Track 007 (Standard Go Versioning, Branch Metadata & Public Module Path), Track 008 (Access Logs, CSV/TSV, Transparent `.gz` Ingestion, Configurable TUI SSE Streaming & OSS Community Polish), and Track 009 (`dendro init` Interactive & Scriptable Configuration Setup) are complete.

### Build, Format, Vet, Test

```bash
# Format source files
$ make fmt   # or: gofmt -s -w .

# Static analysis
$ make vet   # or: go vet ./...

# Run tests
$ make test  # or: go test -v ./...

# Build the binary with git-describe version & branch metadata stamped via -ldflags
$ make build

# Or build directly with Go (Go 1.24+ stamps VCS version/commit from .git; falls back to "dev" without VCS)
$ go build -o bin/dendro ./cmd/dendro

# Quickstart examples against testdata/mixed
$ ./bin/dendro init --local --yes   # optional: discover model and write ./.dendro.json
$ ./bin/dendro inspect testdata/mixed --no-llm
$ ./bin/dendro inspect testdata/mixed
$ ./bin/dendro ask testdata/mixed "Which trace_id experienced an upstream error or timeout, and what happened across the logs?"
$ ./bin/dendro chat testdata/mixed
```

For contribution guidelines, see [CONTRIBUTING.md](CONTRIBUTING.md). Community participation is governed by our [Contributor Covenant Code of Conduct](CODE_OF_CONDUCT.md). To report a bug or propose a feature, open an issue via the [GitHub Issue Forms](https://github.com/ersobong/dendro/issues/new/choose). To report a security vulnerability privately, see [SECURITY.md](SECURITY.md). The project is licensed under the MIT license – see the [LICENSE](LICENSE) file.

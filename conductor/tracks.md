# Conductor Tracks Registry (`dendro`)

This file tracks all past, active, and planned development tracks for `dendro`.

## Status Legend
- `[ ]` Planned / Pending Approval
- `[~]` In Progress
- `[x]` Completed

---

## Tracks

| ID | Track Title | Status | Spec & Plan | Summary |
| :--- | :--- | :---: | :--- | :--- |
| `001-core-dendro` | **Core Dendro Engine: Multi-Format Ingestion, Auto-Timestamps, Schema Inference & Agentic Q&A CLI** | `[x]` | [spec.md](tracks/001-core-dendro/spec.md) · [plan.md](tracks/001-core-dendro/plan.md) | End-to-end foundation in Go: automatic timestamp detection, syslog & JSONL streaming parser, large-file byte-offset indexing & query engine, deterministic + LLM field inference, OpenAI-compatible tool-calling Q&A agent, and `inspect` / `ask` / `chat` CLI. |
| `002-small-llm-8k-support` | **Small LLM & 8K Context Window Support (3B–8B Models / IBM Granite 4.2)** | `[x]` | [spec.md](tracks/002-small-llm-8k-support/spec.md) · [plan.md](tracks/002-small-llm-8k-support/plan.md) | Adaptive context-window budgeting (`--context-window`, auto-preset `8192` for Granite 4.2 8B/3B & small models), batched dynamic field inference, rolling tool-output history compaction, and fallback tool-call parsing for 3B–8B models. |
| `003-github-ci-release` | **GitHub Actions CI & On-Demand Multi-Platform Release Pipeline** | `[x]` | [spec.md](tracks/003-github-ci-release/spec.md) · [plan.md](tracks/003-github-ci-release/plan.md) | Automated PR/`main` CI (`gofmt -s`, `go vet`, `go test -race`, Linux/Windows x64 builds) and manual `workflow_dispatch` release pipeline from `main` with SemVer tagging, Linux & Windows 11 x64 executables, `tar.gz` source snapshot, and `SHA256SUMS.txt`. |
| `004-windows-evtx-support` | **Offline Windows Event Log (`.evtx`) Support** | `[x]` | [spec.md](tracks/004-windows-evtx-support/spec.md) · [plan.md](tracks/004-windows-evtx-support/plan.md) | Pure-Go, MIT-licensed, cross-platform offline `.evtx` binary and `BinXml` parser (`CGO_ENABLED=0`, zero external dependencies) with forensic corrupt-chunk recovery, `internal/store` format-adapter indexing, and cross-file UTC timeline correlation alongside text/JSONL/syslog logs. |
| `005-github-security-policy` | **Open-Source GitHub Security Policy & Workflow Hygiene** | `[x]` | [spec.md](tracks/005-github-security-policy/spec.md) · [plan.md](tracks/005-github-security-policy/plan.md) | Public-release readiness: root `SECURITY.md` (relying solely on GitHub Private Vulnerability Reporting), `.github/ISSUE_TEMPLATE/config.yml` security redirect, minimal `.github/dependabot.yml` for `github-actions`, and `README.md` discoverability. |
| `006-chat-tui` | **Modern Chat TUI & Markdown Transcript Export** | `[x]` | [spec.md](tracks/006-chat-tui/spec.md) · [plan.md](tracks/006-chat-tui/plan.md) | Analyst-friendly full-screen Bubble Tea TUI for `dendro chat` (3-zone layout, live collapsible tool-call activity, toggleable Overview/Files/Schema Inspector overlay, `--plain`/non-TTY fallback) and `/export [--clean] [path]` Markdown transcript export with collapsible `<details>` tool traces. |
| `007-versioning-public-readiness` | **Standard Go Versioning, Branch Metadata & Public Module Path** | `[x]` | [spec.md](tracks/007-versioning-public-readiness/spec.md) · [plan.md](tracks/007-versioning-public-readiness/plan.md) | Switches module path to `github.com/ersobong/dendro` for `go install @latest`, implements 3-layer Go version resolution (`-ldflags` → `debug.ReadBuildInfo().Main.Version` → `//go:embed VERSION`) with optional `Branch` metadata, adds a `Makefile`, and updates CI/Release workflows and docs. |
| `008-public-launch-formats-streaming` | **Public-Launch Formats (Access Logs, CSV/TSV, Gzip), Configurable TUI Streaming & OSS Community Polish** | `[x]` | [spec.md](tracks/008-public-launch-formats-streaming/spec.md) · [plan.md](tracks/008-public-launch-formats-streaming/plan.md) | Pure-Go Apache/Nginx CLF & Combined access logs, CSV/TSV, transparent `.gz` ingestion with bomb-guard/salvage, configurable SSE token-by-token streaming in `dendro chat` TUI (`--stream`/`--no-stream`), plus `CODE_OF_CONDUCT.md`, GitHub issue forms, and a `README.md` TUI demo visual. |
| `009-config-init` | **Interactive & Scriptable Configuration Setup (`dendro init`) with OpenAI-Compatible Model Discovery** | `[x]` | [spec.md](tracks/009-config-init/spec.md) · [plan.md](tracks/009-config-init/plan.md) | Interactive and `--yes` scriptable `dendro init` onboarding command with `/models` discovery, `FileConfig` schema + atomic `0o600` config writer (`~/.config/dendro/config.json` or `./.dendro.json`), loopback vs. remote API key safety, and `--json` redaction. |

# Track 006 Implementation Plan (`006-chat-tui`)

## Overview
This plan breaks Track 006 (Modern Chat TUI & Markdown Transcript Export) into 3 sequential, testable checkpoints.

---

## Checkpoint 1: Agent Lifecycle Event Hooks & Markdown Transcript Exporter (`internal/agent`, `internal/transcript`)
- [x] Add `AgentEventType`, `AgentEvent`, and optional `OnEvent func(AgentEvent)` callback to `internal/agent/agent.go` (`EventLLMStart`, `EventToolStart`, `EventToolEnd`, `EventComplete`, `EventError`), keeping `Agent.Ask` fully backwards-compatible when `OnEvent == nil`.
- [x] Add unit tests in `internal/agent/agent_test.go` verifying ordered lifecycle event emission across multi-turn tool calls, `nil` callback safety, and clean `EventError` + history rollback on context cancellation.
- [x] Create `internal/transcript/transcript.go` providing `SessionMeta`, `Turn`, `Recorder` (`AddTurn`, `Turns`, `Reset`), `ExportOptions` (`IncludeTools`), `DefaultFilename`, `NormalizeExportPath`, `RenderMarkdown` (session metadata header, Q&A turns with `[file:line]` citations, collapsible `<details>` tool-call blocks with safe code-fence escaping, and `Clean` mode), and `WriteMarkdownFile`.
- [x] Create `internal/transcript/transcript_test.go` covering metadata rendering, default vs. clean export, backtick fence escaping inside tool outputs, `Reset()`, default/normalized filenames, and file write verification.
- [x] **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./... && CGO_ENABLED=0 go test -v -count=1 ./internal/agent/... ./internal/transcript/...`

---

## Checkpoint 2: Bubble Tea TUI (`internal/tui`) & CLI Integration (`internal/cli`)
- [x] Add MIT-licensed pure-Go Bubble Tea dependencies (`github.com/charmbracelet/bubbletea`, `github.com/charmbracelet/bubbles`, `github.com/charmbracelet/lipgloss`) to `go.mod` and verify `CGO_ENABLED=0` Linux/Windows x64 cross-compilation.
- [x] Create `internal/tui/` (`model.go`, `styles.go`, `inspector.go`, `markdown.go`, `tui_test.go`) implementing the 3-zone layout (pinned status bar, scrollable transcript viewport with Markdown & `[file:line]` highlighting, live tool-call spinner/cards, bottom multi-line composer & keybind bar), `Ctrl+T` collapsible tool traces, `Tab`/`F2` Inspector overlay (Overview/Files/Schema), `Ctrl+E` & `/export [--clean] [path]` Markdown export, `Ctrl+C` turn cancellation, and `?` help overlay.
- [x] Update `internal/cli/` (`cli.go`, `config` flag parsing) to add `--plain` for `dendro chat`, auto-detect TTY vs. non-TTY fallback, and add `/export [--clean] [path]` to both TUI and `--plain` REPL modes.
- [x] Add headless Bubble Tea unit tests in `internal/tui/tui_test.go` and CLI integration tests in `internal/cli/cli_test.go` (`--plain`, `/export`, `/export --clean`).
- [x] **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./... && CGO_ENABLED=0 go test -v -count=1 ./internal/tui/... ./internal/cli/... && CGO_ENABLED=0 go test -count=1 ./...`

---

## Checkpoint 3: Cross-Platform Polish, Verification & Documentation (`README.md`, `conductor/*`)
- [x] Run full cross-platform verification (`gofmt -s`, `go vet ./...`, `go test -race -count=1 ./...`, `CGO_ENABLED=0` `linux/amd64` & `windows/amd64` cross-builds) and smoke-test `./bin/dendro chat testdata/mixed --plain` + `/export`.
- [x] Update `README.md`, `conductor/product.md`, and `conductor/tech-stack.md` to document the modern `dendro chat` TUI, keybindings, Inspector overlay, `--plain` fallback, `/export` Markdown transcript workflow, and the curated pure-Go Bubble Tea dependency policy.
- [x] Check off all Track 006 items in `plan.md` and mark `006-chat-tui` completed (`[x]`) in `conductor/tracks.md`.
- [x] **Verification**: `git diff --check main...HEAD && test -z "$(gofmt -s -l .)" && go vet ./... && CGO_ENABLED=0 go test -count=1 ./...`

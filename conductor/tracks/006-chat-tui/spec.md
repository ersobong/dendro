# Track 006 Specification: Modern Chat TUI & Markdown Transcript Export (`006-chat-tui`)

## 1. Objective
Upgrade `dendro chat <path>` from a basic line-oriented prompt into a clean, professional, analyst-friendly full-screen Terminal User Interface (TUI) with live tool-call visibility, a toggleable log/schema inspector overlay, smooth keyboard and mouse navigation, and first-class Markdown transcript export—while preserving automatic plain-text REPL fallback for pipes, scripts, CI, and `--plain`.

---

## 2. Architecture & Dependency Policy
- **Curated Pure-Go TUI Stack** (`CGO_ENABLED=0`, MIT-licensed, single static binary on Linux and Windows 11 x64):
  - `github.com/charmbracelet/bubbletea` (event loop, alt-screen buffer, resize handling, mouse wheel, Windows Console VT support)
  - `github.com/charmbracelet/bubbles` (`viewport`, `textarea`, `spinner`)
  - `github.com/charmbracelet/lipgloss` (adaptive light/dark styling with `NO_COLOR` respect)
- **Zero Runtime / CGO Dependencies**: `CGO_ENABLED=0` cross-compilation for `linux/amd64` and `windows/amd64` must remain completely intact.
- **Automatic Plain-Text Fallback**:
  - `dendro chat <path>` launches the TUI when both stdin and stdout are interactive TTYs and `--plain` is not set.
  - Non-TTY stdin/stdout or `--plain` automatically runs the existing line-oriented REPL (keeping all scripted usage and existing CLI tests intact), enhanced with `/export [--clean] [path]` parity.

---

## 3. Functional Requirements

### FR-1: Agent Lifecycle Event Hooks (`internal/agent`)
- Add structured `AgentEvent` types (`EventLLMStart`, `EventToolStart`, `EventToolEnd`, `EventComplete`, `EventError`) carrying timestamp, turn index, tool name, arguments preview, error flag, and optional summary/duration.
- Add optional `OnEvent func(AgentEvent)` callback to `agent.AgentOptions`.
- Emit events during `Agent.Ask(ctx, question)` at each LLM call, before/after each tool execution (`get_log_overview`, `get_inferred_schema`, `query_logs`, `aggregate_logs`, `get_log_context`), and on completion/error.
- Preserve full backwards compatibility: when `OnEvent == nil`, behavior and return values of `Agent.Ask` are unchanged.
- Ensure `ctx` cancellation during an in-flight turn cleanly rolls back uncommitted history and emits `EventError` without corrupting session state.

### FR-2: Markdown Transcript Recorder & Exporter (`internal/transcript`)
- Provide a dedicated `internal/transcript` package that records a chat session cleanly independent of UI rendering:
  - **Session Metadata**: `Dendro` version/build/commit, target log path, file count, total lines, detected formats, model name, context window budget, session start UTC timestamp.
  - **Turns**: Chronological user prompts, assistant answers (preserving exact `[file:line]` citations), UTC timestamps, turn durations, and per-turn `ToolTrace` entries (`Name`, `Arguments`, `Output`, `IsError`).
  - **Reset Support**: `Reset()` clears recorded turns (matching `/reset`) while keeping session metadata.
- **Deterministic Markdown Export** (`RenderMarkdown(opts ExportOptions) string` and `WriteMarkdownFile(path string, opts ExportOptions) (string, error)`):
  - Default filename helper: `DefaultFilename(now time.Time) string` -> `dendro-chat-YYYYMMDD-HHMMSS.md`.
  - Auto-appends `.md` if a user-specified path has no `.md`/`.markdown` extension.
  - **Default mode (`IncludeTools: true`)**: Renders session metadata header, numbered turns (`## Turn N — User` / `### Assistant`), and per-turn collapsible `<details><summary>Tool Calls (N)</summary>...</details>` blocks with fenced JSON/text payloads (compatible with GitHub, GitLab, Obsidian, and Markdown importers).
  - **Clean mode (`IncludeTools: false`, via `/export --clean [path]`)**: Omits tool-call `<details>` blocks, outputting session metadata + Q&A only.
  - Safely escapes/fences tool output containing triple backticks (```` ``` ````) so exported Markdown never breaks code fences.

### FR-3: Modern 3-Zone Chat TUI (`internal/tui`)
- **Top Status Bar (Pinned)**: Target path, file/line counts, detected formats, active model, context window budget (`8K`/`64K`), and turn counter.
- **Main Transcript Viewport (Scrollable)**:
  - Styled blocks for User prompts, Assistant answers (clean terminal Markdown styling with highlighted `[file:line]` citations), System/slash-command outputs, and Errors.
  - Live animated spinner + real-time tool-call status while the agent investigates.
  - Collapsible tool-call trace summaries (`Ctrl+T` toggles expanded/collapsed tool details).
  - Keyboard scrolling (`PgUp`/`PgDn`, `Ctrl+U`/`Ctrl+D`, `Home`/`End`) and mouse wheel support, with smart auto-scroll that pauses when scrolled up.
- **Bottom Composer & Keybind Bar**:
  - Multi-line input (`Enter` to submit, `Shift+Enter` or `Alt+Enter` for newline), prompt history (`↑`/`↓`), and slash commands (`/help`, `/overview`, `/files`, `/schema`, `/model`, `/version`, `/export [--clean] [path]`, `/reset`, `/clear`, `/quit`, `/exit`).
  - `Ctrl+C` cancels an in-flight LLM turn (without exiting the app); `Ctrl+D` exits cleanly.
  - `Ctrl+E` opens an inline export path prompt pre-filled with the default Markdown filename.
  - `?` (when composer is empty, or `/help`) opens a concise keybinding & slash-command help overlay.
- **Toggleable Inspector Overlay (`Tab` / `F2`)**:
  - Tabbed overlay with **Overview**, **Files**, and **Schema** tabs (`←`/`→` or `1`/`2`/`3` to switch tabs, `Esc`/`Tab` to close) without losing chat viewport scroll position.

### FR-4: CLI Integration & `--plain` Mode (`internal/cli`)
- Add `--plain` flag to `dendro chat <path>` to force the classic line-oriented REPL even on interactive TTYs.
- Detect interactive TTY on stdin & stdout automatically (using standard terminal detection); fall back to `--plain` when non-TTY.
- Support `/export [--clean] [path]` in **both** TUI mode and `--plain` REPL mode.

### FR-5: Documentation & Track Completion (`README.md`, `conductor/*`)
- Document `dendro chat` TUI features, keybindings, `--plain` flag, and `/export [--clean] [path]` Markdown transcript export in `README.md`, `conductor/product.md`, and `conductor/tech-stack.md` (updating the dependency section to note the curated MIT Bubble Tea TUI stack).

---

## 4. Acceptance Criteria
1. **Backwards-Compatible Agent Events**: `Agent.Ask` emits ordered lifecycle events when `OnEvent` is provided, behaves identically when `OnEvent` is `nil`, and rolls back cleanly on context cancellation.
2. **Deterministic Markdown Export**: `internal/transcript` unit tests verify default export (with collapsible `<details>` tool traces), `--clean` export (without tool traces), triple-backtick fence escaping, default filename generation, and file writing.
3. **Headless TUI Verification**: `internal/tui` unit tests verify `Update`/`View` transitions across window resize, prompt submission, live `AgentEvent` updates, `Ctrl+T` tool-trace toggle, `Tab` Inspector tabs, `Ctrl+E` / `/export` Markdown export, `Ctrl+C` in-flight turn cancellation, and `/reset`.
4. **CLI Parity & Cross-Compilation**: Existing `internal/cli` tests continue to pass via non-TTY fallback, new tests cover `--plain` and `/export`, and `gofmt -s`, `go vet ./...`, `go test -race -count=1 ./...`, and `CGO_ENABLED=0` `linux/amd64` + `windows/amd64` builds all pass cleanly.

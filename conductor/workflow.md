# Development Workflow (`dendro`)

This project follows **Conductor Spec-Driven Development (SDD)**. All product requirements, technical constraints, and implementation plans live inside `conductor/` as version-controlled Markdown files.

---

## 1. Core Principles

1. **Spec First, Code Second**:
   - No feature or major change is implemented without an active track registered in `conductor/tracks.md` and backed by `spec.md` and `plan.md` under `conductor/tracks/<track-id>/`.
2. **Keep Plans Living**:
   - As tasks and phases are completed during implementation, check off `[x]` items in the track's `plan.md` and update track status in `conductor/tracks.md`.
3. **Token-Efficient Execution**:
   - Delegate routine Git operations, filesystem commands, multi-file implementations, and unit test verification loops within the project directory to the `desktop_worker` MCP (`desktop_worker_run_task`) to minimize cloud token usage.
   - Verify all packages and changes locally with `go test -race ./...` and `go vet ./...`.
4. **Pull-Request-First Git Workflow**:
   - Follow the global rule: never push directly to `main`/`master` on remote repositories. Use descriptive feature branches (`feat/<slug>` or `fix/<slug>`) and open Pull Requests via `gh pr create`.
   - All commit messages and Pull Request descriptions must be written for a technical manager audience (explaining business/engineering context, key deliverables, configuration/security hygiene, and verification results clearly without terse developer shorthand).
   - **Orchestrator Authorship**: The orchestrator agent must author all commit messages and Pull Request descriptions directly, even when `desktop_worker` executes the underlying `git commit` or `gh pr create` commands.

---

## 2. Track Lifecycle

### Phase 1: Specification (`spec.md`)
Each track directory `conductor/tracks/<track-id>/` contains a `spec.md` defining:
- **Objective & Scope**: What problem this track solves.
- **Functional Requirements**: Concrete inputs, outputs, CLI signatures, or data structures.
- **Acceptance Criteria**: Verifiable conditions that must hold true for the track to be marked complete.

### Phase 2: Implementation Plan (`plan.md`)
Each track directory contains a `plan.md` broken into sequential **Checkpoints / Phases**:
- Each checkpoint lists granular tasks (`- [ ] ...`) and an explicit **Verification Step** (e.g., `go test ./internal/parser/... -v`).

### Phase 3: Verification & Sign-off
Before marking a track complete (`[x]` in `conductor/tracks.md`):
- All unit and integration tests pass: `go test -race ./...`
- Static analysis passes: `go vet ./...`
- Binary builds cleanly: `go build ./cmd/dendro`
- CLI commands are smoke-tested against sample fixtures in `testdata/`.

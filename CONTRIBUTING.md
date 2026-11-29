# Contributing to Dendro (`dendro`)

## 1. Spec-Driven Development with Conductor

The `conductor/` directory is the version‑controlled Single Source of Truth for this project. It contains four key documents:

- **`conductor/product.md`** – Product vision, capabilities, and scope boundaries.
- **`conductor/tech-stack.md`** – Architectural blueprint, Go conventions, and package boundaries.
- **`conductor/workflow.md`** – Development lifecycle and verification gates.
- **`conductor/tracks.md`** – Registry of all tracks (`[ ]` Planned, `[~]` In Progress, `[x]` Completed).

### Adding a feature, fix, or refactor

1. **Register or select a track** in `conductor/tracks.md`.
2. **Create or update** the following files *before* writing production code:
   - `conductor/tracks/<track-id>/spec.md` – Objective, Functional Requirements, Acceptance Criteria.
   - `conductor/tracks/<track-id>/plan.md` – Sequential checkpoints with explicit verification commands.
3. **Implement checkpoint‑by‑checkpoint**:
   - Keep `plan.md` checkboxes (`[x]`) and `tracks.md` status (`[~]` → `[x]`) updated alongside the code.

## 2. Go Code Formatting & Quality Standards

- **Formatting** (the Go equivalent of Python's `black`): Run `gofmt -s -w .` (standard Go AST formatter with `-s` simplification). Every PR must pass `test -z "$(gofmt -s -l .)"`.
- **Static analysis**: `go vet ./...` must pass with zero warnings.
- **Testing**: Provide table‑driven unit tests (`*_test.go`) for all packages. Run `go test -race ./...` (or `go test -v -count=1 ./...` in environments without CGO/gcc). All LLM tests must use deterministic `httptest.Server` mocks so the test suite runs offline in milliseconds.

## 3. Pull‑Request‑First Workflow & Technical‑Manager Description Standard

- Never push directly to `main`. Create a descriptive branch (`feat/<slug>`, `fix/<slug>`, `docs/<slug>`).
- All commit messages and Pull Request descriptions **must be written for a technical‑manager audience**, structured with:
  - **Executive Summary**: Business/engineering context and high‑level impact.
  - **Key Deliverables**: Concrete modules, capabilities, and design decisions delivered.
  - **Operational & Security Hygiene**: Dependency footprint, configuration safety, and resource bounds.
  - **Verification Results**: Exact `gofmt -s`, `go vet`, and `go test` results.

### PR Description Template

```markdown
**Executive Summary**

- 

**Key Deliverables**

- 

**Operational & Security Hygiene**

- 

**Verification Results**

- `gofmt -s`: 
- `go vet`: 
- `go test`: 
```

## 4. Security & Configuration Hygiene

Never commit personal/LAN hostnames, non‑default ports, local API keys (`.dendro.json`, `*.local.json`), or local AI assistant workspace rules (`AGENTS.md`, `GEMINI.md`, `.agent/`, `.agents/`).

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

## 2. Go Code Formatting, Builds & Quality Standards

- **Module Path & Builds**: The Go module path is `github.com/ersobong/dendro`. Use `make build` to compile `bin/dendro` with `-ldflags` stamping `git describe` version, branch, commit, and build timestamp (on Go 1.24+, bare `go build ./cmd/dendro` inside a Git checkout stamps a VCS module version via `debug.ReadBuildInfo().Main.Version`, falling back to `"dev"` when VCS metadata is unavailable such as with `-buildvcs=false` or a `source.tar.gz` archive without `.git`).
- **Formatting** (the Go equivalent of Python's `black`): Run `make fmt` (`gofmt -s -w .`, standard Go AST formatter with `-s` simplification). Every PR must pass `test -z "$(gofmt -s -l .)"`.
- **Static analysis**: `make vet` (`go vet ./...`) must pass with zero warnings.
- **Testing**: Provide table‑driven unit tests (`*_test.go`) for all packages. Run `go test -race ./...` (or `make test` / `go test -v -count=1 ./...` in environments without CGO/gcc). All LLM tests must use deterministic `httptest.Server` mocks so the test suite runs offline in milliseconds.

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

## 4. Automated CI & On-Demand Release Process

### Automated CI Checks (`.github/workflows/ci.yml`)
- Trigger: `push` and `pull_request` events targeting the `main` branch.
- Steps:
  1. **Format** – `gofmt -s` verifies source formatting.
  2. **Static Analysis** – `go vet ./...` ensures no vet warnings.
  3. **Unit Tests** – `go test -race -v -count=1 ./...` runs all tests with race detection.
  4. **Cross‑Build Smoke Tests** – With `CGO_ENABLED=0` the workflow builds binaries for:
     - `linux/amd64`: runs `./dendro --version` and `./dendro --version --json` to confirm basic functionality.
     - `windows/amd64`: builds the Windows binary.
     - `darwin/arm64` & `darwin/amd64`: builds the macOS Apple Silicon and Intel binaries.

### Maintainer On‑Demand Release Process (`.github/workflows/release.yml`)
- **Single Source of Truth**: Annotated Git tags created by `.github/workflows/release.yml` are the single source of truth for release versions (no manual version file bump required).
- Trigger: `workflow_dispatch` on the `main` branch.
- Inputs:
  - `version` (required) – The new tag value, e.g. `v0.1.0`.
  - `prerelease` (optional) – Boolean flag to mark the release as pre‑release.
- Validation:
  - **Branch Guard** – Ensures the workflow runs only on `main`.
  - **SemVer Regex** – Validates the `version` input against `^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`.
  - **Duplicate‑Tag Protection** – Fails if the tag already exists.
- Quality Gates (executed before tagging):
  1. `gofmt -s`
  2. `go vet ./...`
  3. `go test -race -count=1 ./...`
- Build & Smoke Tests:
  - Cross‑build binaries for `linux/amd64`, `windows/amd64`, `darwin/arm64`, and `darwin/amd64`.
  - Smoke-test the Linux binary with `--version` and `--version --json` to verify embedded build metadata.
- Tagging:
  - Creates an annotated tag with the supplied `version` and pushes it to the repository.
- Release Artifacts:
  - `dendro-<version>-linux-amd64`
  - `dendro-<version>-windows-amd64.exe`
  - `dendro-<version>-darwin-arm64`
  - `dendro-<version>-darwin-amd64`
  - `dendro-<version>-source.tar.gz`
  - `SHA256SUMS.txt` (checksum file for all artifacts)
- Example CLI trigger:
  ```bash
  gh workflow run release.yml --ref main -f version=v0.1.0
  # Optional for pre‑release:
  gh workflow run release.yml --ref main -f version=v0.1.0 -f prerelease=true
  ```

## 5. Security & Configuration Hygiene

Never commit personal/LAN hostnames, non‑default ports, local API keys (`.dendro.json`, `*.local.json`), or local AI assistant workspace rules (`AGENTS.md`, `GEMINI.md`, `.agent/`, `.agents/`).

# Track 007 Specification: Standard Go Versioning, Branch Metadata & Public Module Path (`007-versioning-public-readiness`)

## 1. Objective
Adopt standard Go CLI versioning practices and prepare `dendro` for public `go install` distribution so that every binary—whether built by GitHub Actions, installed via `go install github.com/ersobong/dendro/cmd/dendro@latest`, built locally with `make build`, or built independently via bare `go build ./cmd/dendro`—accurately reports its version, commit, and (when provided) Git branch, with `main` representing the latest official/production version.

---

## 2. Functional Requirements

### FR-1: Public Go Module Path (`go.mod` & internal imports)
- Update `go.mod` from `module dendro` to `module github.com/ersobong/dendro`.
- Update all internal Go import paths across `cmd/` and `internal/` from `"dendro/internal/..."` to `"github.com/ersobong/dendro/internal/..."`.
- Update all `-ldflags` symbol paths in `.github/workflows/ci.yml`, `.github/workflows/release.yml`, `Makefile`, and documentation from `dendro/internal/cli.*` to `github.com/ersobong/dendro/internal/cli.*`.

### FR-2: Standard 3-Layer Go Version Resolution & Branch Metadata (`internal/cli/version.go`, `internal/cli/VERSION`)
- Add a single source-of-truth `VERSION` file embedded at compile time (`//go:embed VERSION` in `internal/cli/version.go`, initialized to `v0.2.0-beta` on `main` to reflect the latest official release, and updated as new official releases ship).
  - *Note*: Also keep or mirror a root `VERSION` file? Keep `internal/cli/VERSION` as the embedded canonical file (Go's `//go:embed` cannot traverse `..` above the package directory without a root package).
- Implement strict **3-layer precedence** in `CurrentBuildInfo()`:
  1. **Build-time `-ldflags`** (`Version != ""`, injected by `release.yml`, `ci.yml`, or `make build`): highest precedence.
  2. **Go Module Version** (`info.Main.Version` from `debug.ReadBuildInfo()` when non-empty and not `"(devel)"`, automatically stamped by `go install github.com/ersobong/dendro/cmd/dendro@vX.Y.Z` or `@latest`).
  3. **Embedded `VERSION` file** (`strings.TrimSpace(defaultVersion)` from `//go:embed VERSION`, falling back to `"unknown"` only if empty): used for bare `go build ./cmd/dendro` from a local clone.
- Add optional **`Branch`** field:
  - Package var `Branch = ""` (injectable via `-ldflags -X github.com/ersobong/dendro/internal/cli.Branch=...`).
  - `BuildMetadata.Branch string` with JSON tag ``json:"branch,omitempty"`` (omitted from JSON and human output when empty on bare `go build`, because Go's `debug.ReadBuildInfo()` intentionally omits Git branch names for commit-SHA reproducibility).
  - When `Branch != ""`:
    - `FormatVersion(meta)`: `dendro <version> (build <build>, branch <branch>, commit <commit>, built <build_date>)`
    - When `Branch == ""`: preserves existing format `dendro <version> (build <build>, commit <commit>, built <build_date>)`.
    - `dendro chat` banner / TUI header metadata includes branch when present.
- Preserve existing `vcs.revision` (7-char SHA + `-dirty` when `vcs.modified == "true"`), `vcs.time`, and `GoVersion` fallback logic.

### FR-3: Standard Local `Makefile` & CI/Release Workflow Integration (`Makefile`, `.github/workflows/ci.yml`, `.github/workflows/release.yml`)
- Create a clean, cross-platform `Makefile` at repository root with:
  - `make build`: computes `VERSION` (`git describe --tags --always --dirty`), `BRANCH` (`git rev-parse --abbrev-ref HEAD`), `COMMIT` (`git rev-parse --short=7 HEAD` with `-dirty` if modified), `BUILD_DATE` (UTC RFC3339), and builds `bin/dendro` with `-trimpath` and full `-ldflags` (`Version`, `BuildNumber=local`, `Branch`, `Commit`, `BuildDate`).
  - `make test`, `make vet`, `make fmt`, `make clean`.
- Update `.github/workflows/ci.yml`:
  - Update `-ldflags` package path to `github.com/ersobong/dendro/internal/cli.*` and inject `Branch=${GITHUB_HEAD_REF:-${GITHUB_REF_NAME}}`.
  - Update the `--version` and `--version --json` smoke-test assertions to verify `branch` as well.
- Update `.github/workflows/release.yml`:
  - Update `-ldflags` package path to `github.com/ersobong/dendro/internal/cli.*` and inject `Branch=main`.
  - Update the `--version` and `--version --json` smoke-test assertions to verify `branch == "main"`.

### FR-4: Unit Tests & Documentation (`internal/cli/cli_test.go`, `README.md`, `CONTRIBUTING.md`, `conductor/*`)
- Update and expand `internal/cli/cli_test.go` to test:
  - 3-layer version precedence: explicit `-ldflags` `Version` > `info.Main.Version` (`v0.3.0`) > embedded `VERSION` (`(devel)` / missing `BuildInfo`).
  - `Branch` set vs. empty in both `FormatVersion()` and `--version --json` (`omitempty` when empty, present when set).
- Update `README.md`, `CONTRIBUTING.md`, and `conductor/tech-stack.md` to document:
  - `go install github.com/ersobong/dendro/cmd/dendro@latest`
  - `make build` (with automatic `git describe` version + branch stamping) vs. bare `go build ./cmd/dendro`
  - Updated module path (`github.com/ersobong/dendro`) and `internal/cli/VERSION` + `Makefile` in Project Structure.
- Update `conductor/tracks.md` and `conductor/tracks/007-versioning-public-readiness/plan.md`.

---

## 3. Acceptance Criteria
1. **Public Module Path Clean**: `go.mod` declares `module github.com/ersobong/dendro` and zero stale `"dendro/internal/..."` imports or `-X dendro/internal/cli.*` ldflags remain anywhere in code or workflows.
2. **3-Layer Version Precedence Verified**: Unit tests prove `ldflags` > `info.Main.Version` > embedded `internal/cli/VERSION`, and `Branch` behaves cleanly both when injected and when omitted.
3. **Makefile & Binary Verified**: `make build && ./bin/dendro --version` prints the Git-described version and current branch; bare `go build -o bin/dendro ./cmd/dendro && ./bin/dendro --version` prints the embedded `VERSION` (`v0.2.0-beta`) + commit SHA.
4. **Full Verification & CI Green**: `git diff --check main...HEAD`, `gofmt -s`, `go vet ./...`, `CGO_ENABLED=0 go test -count=1 ./...`, `linux/amd64` + `windows/amd64` cross-builds, and GitHub Actions `build-and-test` (`go test -race` + `--version` smoke test) all pass.

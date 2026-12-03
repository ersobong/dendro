```markdown
# Track 003 Implementation Plan (`003-github-ci-release`)

## Overview
This plan breaks Track 003 (GitHub Actions CI & On-Demand Release Pipeline) into 2 sequential, verifiable checkpoints.

---

## Checkpoint 1: Build-Time Version & Build Metadata Injection + CI Workflow (`internal/cli`, `.github/workflows/ci.yml`)
- [x] Create `internal/cli/version.go` with injectable package-level vars (`Version = "0.1.0-dev"`, `BuildNumber = "local"`, `Commit = ""`, `BuildDate = ""`), `readBuildInfo` hook with automatic `runtime/debug.ReadBuildInfo()` VCS fallback (`vcs.revision`, `vcs.time`, `vcs.modified` -> `-dirty`, defaulting unresolved fields to `"unknown"`), `BuildMetadata`, `CurrentBuildInfo()`, and `FormatVersion()`.
- [x] Update `internal/cli/cli.go`:
  - Remove `const Version = "0.1.0"` and add `writeVersion(stdout io.Writer, jsonOut bool) error` supporting both human-readable text (`dendro <version> (build <build>, commit <commit>, built <build_date>)`) and JSON (`{"version", "build", "commit", "build_date", "go_version"}`).
  - Wire `--version` / `version` (with `--json` support) before `config.Load` so version output never fails on invalid/missing config.
  - Update `dendro chat` startup banner to show version, build, and commit, add `/version` slash command, and update `/help`.
- [x] Update `internal/cli/cli_test.go` for the updated `--version` format and add unit tests covering injected metadata (`--version` and `version`), `--version --json` / `version --json`, mocked `readBuildInfo` fallback (clean, dirty, missing), and `chat` banner + `/version` slash command.
- [x] Create `.github/workflows/ci.yml`:
  - Trigger on `push` to `main` and `pull_request` to `main`.
  - Least-privilege `permissions: contents: read`.
  - Run `gofmt -s -l .`, `go vet ./...`, `go test -race -v -count=1 ./...`, and `CGO_ENABLED=0` cross-builds (`linux/amd64` and `windows/amd64`) with `-trimpath` and `-ldflags` injecting `Version`, `BuildNumber`, `Commit`, and `BuildDate`, plus Linux `--version` and `--version --json` smoke tests.
- [x] **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./... && go test -v -count=1 ./...` and local `linux/amd64` + `windows/amd64` cross-builds with `-ldflags` verified.

---

## Checkpoint 2: On-Demand Release Workflow & Documentation (`.github/workflows/release.yml`, `README.md`, `CONTRIBUTING.md`)
- [ ] Create `.github/workflows/release.yml`:
  - Trigger via `workflow_dispatch` with `version` (required string) and `prerelease` (optional boolean, default `false`).
  - Set `permissions: contents: write`.
  - Enforce `github.ref == 'refs/heads/main'`, SemVer regex validation (`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`), and remote duplicate-tag checks.
  - Run `gofmt -s`, `go vet ./...`, and `go test -race -count=1 ./...` before tagging.
  - Create and push annotated Git tag `${VERSION}` on `main`.
  - Build `dist/dendro-${VERSION}-linux-amd64` and `dist/dendro-${VERSION}-windows-amd64.exe` with `CGO_ENABLED=0 -trimpath -ldflags="-s -w -X dendro/internal/cli.Version=${VERSION} -X dendro/internal/cli.BuildNumber=${GITHUB_RUN_NUMBER} -X dendro/internal/cli.Commit=${GITHUB_SHA::7} -X dendro/internal/cli.BuildDate=${BUILD_DATE}"`.
  - Create tracked-only source snapshot `dist/dendro-${VERSION}-source.tar.gz` via `git archive`.
  - Generate `dist/SHA256SUMS.txt` and publish the GitHub Release via `gh release create` with `--generate-notes` and all 4 artifacts attached.
- [ ] Update `README.md` and `CONTRIBUTING.md` to document CI checks and how to cut an on-demand release (GitHub UI + `gh workflow run`).
- [ ] Check off Track 003 items in `plan.md` and update status in `conductor/tracks.md`.
- [ ] **Verification**: Validate YAML syntax, verify cross-compilation with `-ldflags` locally (`./bin/dendro --version`), verify `git archive` source snapshot contents, and confirm GitHub Actions CI passes on the PR.
```
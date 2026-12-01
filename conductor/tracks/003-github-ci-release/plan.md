# Track 003 Implementation Plan (`003-github-ci-release`)

## Overview
This plan breaks Track 003 (GitHub Actions CI & On-Demand Release Pipeline) into 2 sequential, verifiable checkpoints.

---

## Checkpoint 1: Build-Time Version Injection & CI Workflow (`internal/cli`, `.github/workflows/ci.yml`)
- [ ] Update `internal/cli/cli.go` to change `const Version = "0.1.0"` to `var Version = "0.1.0-dev"` so release builds can inject the tagged version via `-ldflags="-X dendro/internal/cli.Version=..."`.
- [ ] Verify/update `internal/cli/cli_test.go` so `--version` tests work with the `var Version` variable (including testing that `Version` is printed accurately).
- [ ] Create `.github/workflows/ci.yml`:
  - Trigger on `push` to `main` and `pull_request` to `main`.
  - Least-privilege `permissions: contents: read`.
  - Run `gofmt -s -l .`, `go vet ./...`, `go test -race -v -count=1 ./...`, and `CGO_ENABLED=0` cross-builds for `linux/amd64` and `windows/amd64`.
- **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./... && go test -v -count=1 ./... && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /dev/null ./cmd/dendro && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o /dev/null ./cmd/dendro`

---

## Checkpoint 2: On-Demand Release Workflow & Documentation (`.github/workflows/release.yml`, `README.md`, `CONTRIBUTING.md`)
- [ ] Create `.github/workflows/release.yml`:
  - Trigger via `workflow_dispatch` with `version` (required string) and `prerelease` (optional boolean, default `false`).
  - Set `permissions: contents: write`.
  - Enforce `github.ref == 'refs/heads/main'`, SemVer regex validation (`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`), and remote duplicate-tag checks.
  - Run `gofmt -s`, `go vet ./...`, and `go test -race -count=1 ./...` before tagging.
  - Create and push annotated Git tag `${VERSION}` on `main`.
  - Build `dist/dendro-${VERSION}-linux-amd64` and `dist/dendro-${VERSION}-windows-amd64.exe` with `CGO_ENABLED=0 -trimpath -ldflags="-s -w -X dendro/internal/cli.Version=${VERSION}"`.
  - Create tracked-only source snapshot `dist/dendro-${VERSION}-source.tar.gz` via `git archive`.
  - Generate `dist/SHA256SUMS.txt` and publish the GitHub Release via `gh release create` with `--generate-notes` and all 4 artifacts attached.
- [ ] Update `README.md` and `CONTRIBUTING.md` to document CI checks and how to cut an on-demand release (GitHub UI + `gh workflow run`).
- [ ] Check off Track 003 items in `plan.md` and update status in `conductor/tracks.md`.
- **Verification**: Validate YAML syntax, verify cross-compilation with `-ldflags` locally (`./bin/dendro --version`), verify `git archive` source snapshot contents, and confirm GitHub Actions CI passes on the PR.

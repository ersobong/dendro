# Track 007 Implementation Plan (`007-versioning-public-readiness`)

## Overview
This plan implements Track 007 (Standard Go Versioning, Branch Metadata & Public Module Path) in a single atomic, verifiable checkpoint so module path updates, `-ldflags` symbol paths, CI/Release workflows, and version tests stay 100% synchronized.

---

## Checkpoint 1: Public Module Path, 3-Layer Versioning, Branch Metadata, `Makefile` & Workflow Updates
- [x] Update `go.mod` from `module dendro` to `module github.com/ersobong/dendro` and update all Go imports across `cmd/` and `internal/` from `"dendro/internal/..."` to `"github.com/ersobong/dendro/internal/..."`.
- [x] Create `internal/cli/VERSION` (initialized to `v0.2.0-beta`) and update `internal/cli/version.go` to implement 3-layer version resolution (`-ldflags` `Version` > `debug.ReadBuildInfo().Main.Version` > `//go:embed VERSION`) plus optional `Branch` field (`json:"branch,omitempty"` and conditional `branch <branch>` in `FormatVersion`).
- [x] Update `internal/cli/cli.go` (chat banner / TUI `BuildInfo` string) to include branch when present, and expand `internal/cli/cli_test.go` to cover 3-layer precedence and `Branch` set/empty formatting & JSON output.
- [x] Create `Makefile` (`build`, `test`, `vet`, `fmt`, `clean`) injecting `Version` (`git describe --tags --always --dirty`), `BuildNumber=local`, `Branch` (`git rev-parse --abbrev-ref HEAD`), `Commit`, and `BuildDate` via `-ldflags`.
- [x] Update `.github/workflows/ci.yml` and `.github/workflows/release.yml` to use `github.com/ersobong/dendro/internal/cli.*`, inject `Branch`, and assert `branch` in both `--version` and `--version --json` smoke tests.
- [x] Update `README.md`, `CONTRIBUTING.md`, and `conductor/tech-stack.md` to document `go install github.com/ersobong/dendro/cmd/dendro@latest`, `make build` vs. bare `go build`, `internal/cli/VERSION`, and `Makefile`.
- [x] Check off all Track 007 items in `plan.md` and mark `007-versioning-public-readiness` completed (`[x]`) in `conductor/tracks.md`.
- [x] **Verification**: Verify zero stale `dendro/internal/` references, test both `make build && ./bin/dendro --version` and bare `go build -o bin/dendro ./cmd/dendro && ./bin/dendro --version`, and confirm `git diff --check`, `gofmt -s`, `go vet ./...`, `CGO_ENABLED=0 go test -count=1 ./...`, and `linux/amd64` + `windows/amd64` cross-builds all pass.

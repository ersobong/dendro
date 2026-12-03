# Track 003 Specification: GitHub Actions CI & On-Demand Release Pipeline (`003-github-ci-release`)

## 1. Objective
Establish automated Continuous Integration (CI) and an on-demand, version-tagged multi-platform release pipeline on GitHub Actions for `dendro`.

Every pull request and push to `main` must automatically verify Go formatting, static analysis, race-detected unit/integration tests, and cross-compilation. On command, maintainers must be able to cut a verified, SemVer-tagged release directly from `main` that builds standalone x64 executables for Linux and Windows 11, packages a clean source-code `tar.gz` snapshot, and publishes a GitHub Release with SHA-256 checksums.

---

## 2. Functional Requirements

### FR-1: Continuous Integration Workflow (`.github/workflows/ci.yml`)
- **Triggers**:
  - `push` to `main`
  - `pull_request` targeting `main`
- **Permissions**: Least-privilege `contents: read`.
- **Environment**:
  - Runner: `ubuntu-latest`
  - Go toolchain configured via `actions/setup-go@v5` using `go-version-file: go.mod` (with module caching enabled).
- **Mandatory Quality Gates**:
  1. **Canonical Formatting**: `test -z "$(gofmt -s -l .)"`
  2. **Static Analysis**: `go vet ./...`
  3. **Race-Detected Test Suite**: `go test -race -v -count=1 ./...`
- **Cross-Platform Build Verification**:
  - Linux x64: `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -X dendro/internal/cli.Version=${VERSION} -X dendro/internal/cli.BuildNumber=${BUILD_NUMBER} -X dendro/internal/cli.Commit=${COMMIT} -X dendro/internal/cli.BuildDate=${BUILD_DATE}" -o /dev/null ./cmd/dendro`
  - Windows 11 x64: `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -X dendro/internal/cli.Version=${VERSION} -X dendro/internal/cli.BuildNumber=${BUILD_NUMBER} -X dendro/internal/cli.Commit=${COMMIT} -X dendro/internal/cli.BuildDate=${BUILD_DATE}" -o /dev/null ./cmd/dendro`
- **Smoke Tests** (Linux only):
  - `./dendro --version` should output the injected version string.
  - `./dendro --version --json` should output a JSON object containing the injected fields.

### FR-2: Build-Time Version Injection (`internal/cli`)
- Convert `const Version` in `internal/cli/cli.go` to a package-level variable `var Version = "0.1.0-dev"` so Go's linker can inject the exact release tags at build time via:
  ```bash
  -ldflags="-s -w -X dendro/internal/cli.Version=${VERSION} -X dendro/internal/cli.BuildNumber=${BUILD_NUMBER} -X dendro/internal/cli.Commit=${COMMIT} -X dendro/internal/cli.BuildDate=${BUILD_DATE}"
  ```
- The `internal/cli/version.go` file should expose:
  - `Version`, `BuildNumber`, `Commit`, `BuildDate` variables.
  - A `readBuildInfo` hook that uses `runtime/debug.ReadBuildInfo()` to populate `Commit` and `BuildDate` when building locally without explicit flags. If the build info indicates a dirty tree, `Commit` should be suffixed with `-dirty`. Unresolved fields default to `"unknown"`.
- Human‑readable output (`dendro --version` / `dendro version`): `dendro <version> (build <build>, commit <commit>, built <build_date>)`.
- JSON output (`dendro --version --json` / `dendro version --json`): `{"version":"<version>","build":"<build>","commit":"<commit>","build_date":"<build_date>","go_version":"<go_version>"}`.
- The `dendro chat` startup banner should display the version, build, and commit, and the `/version` slash command should return the same information.
- GitHub Actions `-ldflags` should inject:
  - `Version` = `0.1.0-ci` (CI) or release tag `${VERSION}` (Release)
  - `BuildNumber` = `${GITHUB_RUN_NUMBER}`
  - `Commit` = `${GITHUB_SHA::7}`
  - `BuildDate` = current UTC time in RFC3339 format.

### FR-3: On‑Demand Multi‑Platform Release Workflow (`.github/workflows/release.yml`)
- **Trigger**: Manual `workflow_dispatch` (via GitHub Actions UI or `gh workflow run release.yml --ref main -f version=v0.1.0`).
- **Permissions**: `contents: write` (to push the annotated Git tag and publish the GitHub Release).
- **Inputs**:
  - `version` (required `string`): Semantic version tag starting with `v` (e.g., `v0.1.0`, `v1.0.0-rc.1`).
  - `prerelease` (optional `boolean`, default `false`): Marks the GitHub Release as a pre‑release when `true`.
- **Safety Guards**:
  1. **Main‑Branch Enforcement**: Fail immediately if `github.ref != 'refs/heads/main'` so releases can only be cut from `main`.
  2. **SemVer Validation**: Validate `version` against `^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`.
  3. **Duplicate Tag Protection**: Fail immediately if tag `${VERSION}` already exists locally or on `origin` (never overwrite or move existing release tags).
  4. **Pre‑Release Quality Gate**: Run `test -z "$(gofmt -s -l .)"`, `go vet ./...`, and `go test -race -count=1 ./...` before creating the tag or building binaries.
- **Tagging**:
  - Create an annotated Git tag `git tag -a "${VERSION}" -m "Release ${VERSION}"` on the checked‑out `main` commit and push it to `origin`.
- **Release Artifacts** (built into `dist/`):
  1. **Linux x64 Executable**: `dendro-${VERSION}-linux-amd64` (`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -X dendro/internal/cli.Version=${VERSION} -X dendro/internal/cli.BuildNumber=${BUILD_NUMBER} -X dendro/internal/cli.Commit=${COMMIT} -X dendro/internal/cli.BuildDate=${BUILD_DATE}" -o dist/dendro-${VERSION}-linux-amd64 ./cmd/dendro`)
  2. **Windows 11 x64 Executable**: `dendro-${VERSION}-windows-amd64.exe` (`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -X dendro/internal/cli.Version=${VERSION} -X dendro/internal/cli.BuildNumber=${BUILD_NUMBER} -X dendro/internal/cli.Commit=${COMMIT} -X dendro/internal/cli.BuildDate=${BUILD_DATE}" -o dist/dendro-${VERSION}-windows-amd64.exe ./cmd/dendro`)
  3. **Source Code Snapshot**: `dendro-${VERSION}-source.tar.gz`, generated cleanly from the tagged commit via `git archive --format=tar.gz --prefix="dendro-${VERSION}/" -o "dist/dendro-${VERSION}-source.tar.gz" "${VERSION}"` (guaranteeing only tracked repository files are included).
  4. **Checksums**: `SHA256SUMS.txt` containing SHA‑256 digests for the Linux executable, Windows executable, and source `tar.gz` archive.
- **GitHub Release Publication**:
  - Publish via `gh release create "${VERSION}"` with `--title "dendro ${VERSION}"`, `--generate-notes`, optional `--prerelease`, and attach all four files from `dist/`.

### FR-4: Documentation Updates (`README.md`, `CONTRIBUTING.md`)
- Document CI workflow checks in `CONTRIBUTING.md`.
- Document how to download release binaries and how maintainers trigger an on‑demand release (via GitHub UI and `gh workflow run release.yml --ref main -f version=vX.Y.Z`) in `README.md` / `CONTRIBUTING.md`.

---

## 3. Acceptance Criteria
1. **CI Workflow Validity**: `.github/workflows/ci.yml` passes all checks (`gofmt -s`, `go vet`, `go test -race`, and `linux/amd64` + `windows/amd64` builds) on the PR itself once pushed to GitHub.
2. **Version Injection Verified**: Local build with `-ldflags="-X dendro/internal/cli.Version=v0.1.0-test -X dendro/internal/cli.BuildNumber=local -X dendro/internal/cli.Commit=abcdef0 -X dendro/internal/cli.BuildDate=2024-01-01T00:00:00Z"` causes `dendro --version` to print the injected values, and `dendro --version --json` outputs a JSON object containing the same fields. The `readBuildInfo` fallback correctly populates `Commit` and `BuildDate` when no flags are provided.
3. **Release Workflow Safety & Artifacts**: `.github/workflows/release.yml` enforces `refs/heads/main`, validates SemVer, rejects duplicate tags, runs full quality gates before tagging, and produces `dendro-${VERSION}-linux-amd64`, `dendro-${VERSION}-windows-amd64.exe`, `dendro-${VERSION}-source.tar.gz`, and `SHA256SUMS.txt`.
4. **Public Repository Hygiene**: Zero personal/LAN details, secrets, or hardcoded usernames in workflow YAML or docs; workflows use only GitHub's built‑in `GITHUB_TOKEN`.
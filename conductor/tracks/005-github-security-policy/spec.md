# Track 005 Specification: Open-Source GitHub Security Policy & Workflow Hygiene (`005-github-security-policy`)

## 1. Objective
Prepare `dendro` for public open-source release on GitHub by establishing a clear, discoverable vulnerability disclosure policy, preventing accidental public security issue reports, and automating GitHub Actions dependency updates—relying solely on **GitHub Private Vulnerability Reporting** with zero external disclosure infrastructure.

---

## 2. Functional Requirements

### FR-1: Security Policy (`SECURITY.md`)
Create `SECURITY.md` at the repository root (automatically surfaced by GitHub under **Security → Policy** and linked from the **New Issue** page) containing:
- **Supported Versions**:
  - State clearly that the latest release (`v0.2.x` pre-releases / latest minor release series) receives security fixes, while older pre-releases are unsupported.
- **Reporting a Vulnerability (Private Disclosure Only)**:
  - Rely **solely** on **GitHub Private Vulnerability Reporting** (`https://github.com/ersobong/dendro/security/advisories/new`, accessible via **Security → Advisories → Report a vulnerability**). Do not include a personal email address.
  - Explicitly instruct reporters **not** to open public GitHub issues, discussions, or pull requests for undisclosed security vulnerabilities.
  - List helpful report details: `dendro --version` output, OS/architecture, minimal *sanitized* reproduction input (without sensitive organizational or customer logs), and expected vs. observed security impact.
  - Document realistic open-source maintainer expectations: initial acknowledgement within 3–5 business days and coordinated disclosure (standard 90-day window or upon patch release).
- **Security Scope (Tailored to `dendro`)**:
  - **In scope**:
    - Untrusted input parsing bugs in `.evtx` / `BinXml`, JSONL, syslog, or text ingestion (e.g., unhandled panics, unbounded memory/CPU DoS, infinite loops, or path traversal during directory walks).
    - Prompt-injection or tool-argument bugs that escape `dendro`'s read-only log-store boundary.
    - Credential or secret leakage (`DENDRO_API_KEY`, `.dendro.json`, or auth headers printed to stdout/stderr or transmitted to unintended hosts).
    - Release pipeline and artifact supply-chain integrity (`.github/workflows/release.yml`, `SHA256SUMS.txt`).
  - **Out of scope**:
    - Vulnerabilities in external or locally hosted LLM servers/models (e.g., Ollama, llama.cpp, vLLM, cloud APIs).
    - LLM hallucinations or non-security answer quality issues.
    - Issues requiring existing local write access to the user's configuration files or binary.
- **Verifying Releases**:
  - Briefly note how users can verify downloaded release binaries using the `SHA256SUMS.txt` checksum file published with each GitHub Release.

### FR-2: GitHub Issue Chooser Security Redirect (`.github/ISSUE_TEMPLATE/config.yml`)
Create `.github/ISSUE_TEMPLATE/config.yml` with:
- `blank_issues_enabled: true` (preserving standard bug/feature issue filing).
- A `contact_links` entry titled **"Report a security vulnerability"** pointing directly to `https://github.com/ersobong/dendro/security/advisories/new` with a clear description instructing users not to file public issues for security vulnerabilities.

### FR-3: Minimal GitHub Actions Dependabot Configuration (`.github/dependabot.yml`)
Create `.github/dependabot.yml` (version `2`) configuring weekly automated pull requests for the `github-actions` package ecosystem at directory `/` (keeping `actions/checkout`, `actions/setup-go`, and future workflow actions patched and off deprecated Node runtimes). Because `dendro` has zero external Go module dependencies, only `github-actions` is required.

### FR-4: README Discoverability (`README.md`)
- Add a concise link to `SECURITY.md` in `README.md` alongside the `CONTRIBUTING.md` and `LICENSE` references in the footer.
- Update the `README.md` Status callout once Track 005 is complete.

### FR-5: Post-Public Repository Settings Checklist *(Operational / Manual)*
Document in `plan.md` (not in code) the one-time GitHub repository settings to enable immediately after switching `ersobong/dendro` from private to public:
1. Enable **Private vulnerability reporting** (`Settings → Code security` or `gh api -X PUT repos/ersobong/dendro/private-vulnerability-reporting`).
2. Enable **Secret scanning** and **Push protection**.
3. Enable **Dependabot alerts** and **Dependabot security updates**.

---

## 3. Acceptance Criteria
1. **`SECURITY.md` Completeness**: Covers supported versions, GitHub Private Vulnerability Reporting (exclusively, with no personal email), Dendro-specific in-scope/out-of-scope boundaries, and release checksum verification.
2. **Valid GitHub YAML Configurations**: `.github/ISSUE_TEMPLATE/config.yml` and `.github/dependabot.yml` parse cleanly as valid YAML and conform to GitHub's documented schemas.
3. **Documentation & Track Hygiene**: `README.md` links to `SECURITY.md`, `conductor/tracks/005-github-security-policy/plan.md` items are checked off (`[x]`), and `conductor/tracks.md` marks `005-github-security-policy` completed (`[x]`).
4. **Repository Quality & Hygiene**: `git diff --check main...HEAD` exits `0`, zero personal/LAN details or secrets are committed, and `gofmt -s`, `go vet ./...`, `CGO_ENABLED=0 go test -count=1 ./...`, and GitHub Actions CI all pass cleanly.

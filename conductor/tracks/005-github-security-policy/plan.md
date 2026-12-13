# Track 005 Implementation Plan (`005-github-security-policy`)

## Overview
This plan implements Track 005 (Open-Source GitHub Security Policy & Workflow Hygiene) in a single verifiable checkpoint so `dendro` is ready for public open-source release on GitHub.

---

## Checkpoint 1: Security Policy, Issue Redirect, Dependabot & Documentation (`SECURITY.md`, `.github/*`, `README.md`, `conductor/*`)
- [x] Create `SECURITY.md` at the repository root covering supported versions, private vulnerability reporting via GitHub Private Vulnerability Reporting (`https://github.com/ersobong/dendro/security/advisories/new`) exclusively, Dendro-specific in-scope/out-of-scope boundaries, coordinated disclosure expectations, and `SHA256SUMS.txt` release verification.
- [x] Create `.github/ISSUE_TEMPLATE/config.yml` with `blank_issues_enabled: true` and a security vulnerability contact link redirecting to `https://github.com/ersobong/dendro/security/advisories/new`.
- [x] Create `.github/dependabot.yml` (version `2`) with a weekly `github-actions` update schedule on `/`.
- [x] Update `README.md` to link `SECURITY.md` in the footer alongside `CONTRIBUTING.md` and `LICENSE`, and update the Status callout to include Track 005.
- [x] Check off all Track 005 items in `plan.md` and mark `005-github-security-policy` completed (`[x]`) in `conductor/tracks.md`.
- [x] **Verification**: Validate YAML syntax for `.github/ISSUE_TEMPLATE/config.yml` and `.github/dependabot.yml`, run `git diff --check main...HEAD`, verify public repo hygiene, and confirm `test -z "$(gofmt -s -l .)" && go vet ./... && CGO_ENABLED=0 go test -count=1 ./...` and GitHub Actions CI pass on the PR.

---

## Post-Public Operational Checklist *(Run after switching `ersobong/dendro` to Public)*
- [ ] Enable **Private vulnerability reporting** (`Settings → Code security` or `gh api -X PUT repos/ersobong/dendro/private-vulnerability-reporting`).
- [ ] Enable **Secret scanning** and **Push protection** under `Settings → Code security`.
- [ ] Confirm **Dependabot alerts** and **Dependabot security updates** are active.

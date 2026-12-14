# Security Policy

## Supported Versions

Security fixes are provided for the latest release series of `dendro`:

| Version | Supported |
| :--- | :---: |
| `v0.3.x` (latest release / pre-release) | Yes |
| `< v0.3.0` | No |

Once `v1.0.0` is released, security fixes will target the latest minor release series.

---

## Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub issues, discussions, or pull requests.**

Report suspected vulnerabilities privately using **GitHub Private Vulnerability Reporting**:

- Open a private report via **Security → Advisories → Report a vulnerability**, or directly at:
  https://github.com/ersobong/dendro/security/advisories/new

### What to Include
To help reproduce and resolve the issue quickly, please include:
- The output of `dendro --version` (or commit SHA if built from source)
- Your operating system and architecture (e.g., Linux `amd64`, Windows 11 `amd64`)
- A clear description of the vulnerability and its security impact
- A minimal, **sanitized** reproduction input (please remove any sensitive organizational, customer, or personal log data before sharing)

### Response & Disclosure Expectations
- **Initial acknowledgement**: Within 3–5 business days
- **Triage & updates**: Status updates as the issue is investigated and patched in a private advisory workspace
- **Coordinated disclosure**: Standard 90-day disclosure window, or earlier upon publication of a patched release and GitHub Security Advisory

---

## Scope

### In Scope
- **Untrusted log & binary parsing** (`internal/evtx`, `internal/parser`, `internal/store`): unhandled panics, unbounded memory/CPU denial-of-service, infinite loops, or path traversal during single-file or recursive directory ingestion (`.evtx` / `BinXml`, JSON/JSONL, syslog, timestamped text)
- **Read-only investigation boundary** (`internal/agent`): prompt-injection or tool-argument bugs that escape `dendro`'s read-only log-store tools
- **Credential & secret handling** (`internal/config`, `internal/llm`): leakage of `DENDRO_API_KEY`, `.dendro.json` values, or authorization headers to stdout/stderr or unintended hosts
- **Release & supply-chain integrity**: vulnerabilities in `.github/workflows/release.yml`, `.github/workflows/ci.yml`, or release artifact checksum generation

### Out of Scope
- Vulnerabilities in external or locally hosted LLM servers, runtimes, or models (e.g., Ollama, llama.cpp, vLLM, or hosted OpenAI-compatible APIs)
- LLM hallucinations, inaccuracies, or non-security answer quality issues
- Issues requiring an attacker to already have local write access to the user's configuration files or `dendro` binary

---

## Verifying Release Artifacts

Each GitHub Release includes a `SHA256SUMS.txt` file covering the Linux, Windows, and macOS binaries, and tracked-only source archive. Verify downloads before running them:

```bash
# Linux
sha256sum -c --ignore-missing SHA256SUMS.txt

# macOS
shasum -a 256 -c --ignore-missing SHA256SUMS.txt
```

```powershell
# Windows (PowerShell)
Get-FileHash .\dendro-<version>-windows-amd64.exe -Algorithm SHA256
```

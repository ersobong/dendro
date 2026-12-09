# Track 004 Specification: Offline Windows Event Log (`.evtx`) Support (`004-windows-evtx-support`)

## 1. Objective
Enable `dendro` to natively ingest, index, inspect, and investigate **offline Windows Event Log (`.evtx`) binary files** directly on **both Linux and Windows**—with **zero external runtime dependencies**, a **pure-Go MIT-licensed implementation** (`CGO_ENABLED=0`), and **no running Windows system or PowerShell required**.

Forensic consultants, incident responders, and security analysts are frequently handed triage directories of collected `.evtx` files (`Security.evtx`, `System.evtx`, `Application.evtx`, `Microsoft-Windows-PowerShell%4Operational.evtx`, `Microsoft-Windows-Sysmon%4Operational.evtx`, etc.) from offline, decommissioned, or compromised hosts, often needing to correlate them against Linux syslog, firewall, proxy, or JSON application logs on a single workstation.

---

## 2. Design Principles & Constraints
- **Cross-Platform Forensic Capability**: Must read `.evtx` files identically on Linux and Windows without calling Windows-only APIs (`wevtapi.dll`) or requiring a live Windows host.
- **MIT License & Zero External Dependencies**: Implement the `.evtx` binary and `BinXml` parser in pure Go standard library (`CGO_ENABLED=0`) to preserve Dendro's MIT license and single-binary simplicity (avoiding GPL-licensed third-party `.evtx` parsers).
- **Forensic Resilience**: Real-world forensic `.evtx` artifacts frequently have dirty headers, incomplete/unflushed trailing chunks, or partially corrupted records. Ingestion must emit non-fatal warnings and salvage all valid chunks/records rather than aborting the entire file.
- **Cross-File Timeline Correlation**: `.evtx` events must land in the exact same UTC `LogRecord` store as JSONL, syslog, and text logs so `get_log_context`, `aggregate_logs`, and `query_logs` correlate Windows events with non-Windows logs seamlessly.

---

## 3. Functional Requirements

### FR-1: Pure-Go Offline `.evtx` Binary & `BinXml` Parser (`internal/evtx`)
- **File & Chunk Framing**:
  - Detect `.evtx` files via the 8-byte magic signature `ElfFile\x00` (`0x45 0x6c 0x66 0x46 0x69 0x6c 0x65 0x00`).
  - Parse the 4,096-byte `ElfFile` header and iterate 64 KiB (`65536`-byte) `ElfChnk\x00` chunks.
  - Validate chunk magic and bounds; skip corrupt or zeroed chunks with non-fatal recovery rather than failing the whole file.
- **Event Record Decoding**:
  - Parse each event record header (`0x2a 0x2a 0x00 0x00`, record size, `EventRecordID`, Windows `FILETIME` 100-nanosecond ticks since `1601-01-01T00:00:00Z` -> UTC `time.Time`, guarding against `0` and `0x7fffffffffffffff` sentinel values, and trailing size copy).
  - Decode Binary XML (`BinXml`) token streams within each chunk:
    - Fragment headers, open/close elements, attributes, text nodes, entity references, template definitions, template instances (with chunk-relative template caching), and substitution arrays (including `NullType` `0x00` and nested `BinXml` `0x21` substitutions).
    - Support standard `BinXml` value types: UTF-16LE strings, ANSI strings, signed/unsigned integers (8/16/32/64-bit), hex integers, floats, booleans, binary blobs (hex-encoded), GUIDs, Windows SIDs (`S-1-...`), `FILETIME`, `SYSTEMTIME`, and string/integer arrays.
- **Random-Access Record Reader**:
  - Support indexed random-access decoding of an individual event record by `(chunkOffset, recordOffset)` using `io.ReaderAt` (`os.File.ReadAt`), preserving Dendro's bounded-memory hybrid architecture for large `.evtx` files.

### FR-2: Canonical & Dynamic Field Mapping (`internal/evtx`, `internal/parser`)
- Map each decoded `.evtx` event into Dendro's `parser.LogRecord`:
  - `Format`: `"evtx"`
  - `Timestamp`: `System.TimeCreated.SystemTime` (UTC), falling back to the binary record header `FILETIME` (UTC).
  - `Severity`: Map Windows Event `System.Level`:
    - `1` (Critical) -> `FATAL`
    - `2` (Error) -> `ERROR`
    - `3` (Warning) -> `WARN`
    - `4` (Information) / `0` (LogAlways) -> `INFO`
    - `5` (Verbose) -> `DEBUG`
  - `Service`: `System.Provider.Name` (e.g., `Microsoft-Windows-Security-Auditing`).
  - `Host`: `System.Computer`.
  - `PID`: `System.Execution.ProcessID` (when non-zero).
  - `Fields` (dynamic fields):
    - Core system metadata: `event_id`, `event_record_id`, `channel`, `opcode`, `task`, `keywords` (preserving raw hex and decoding standard audit bits `0x0010000000000000` -> `Audit Failure` and `0x0020000000000000` -> `Audit Success`, since Windows Security events like `4625` use `Level = 0`), `security_user_id`, `thread_id`.
    - All `<EventData>` named `<Data Name="Key">Value</Data>` pairs (and positional `data_0`, `data_1`, ... for unnamed `<Data>` elements) plus flattened `<UserData>` child elements.
  - `Message` & `Raw`:
    - Synthesize a concise, deterministic single-line UTF-8 summary containing `EventID`, `Channel`, `Provider`, audit keyword status when present, and key `EventData` pairs (e.g., `EventID=4625 Channel=Security Provider=Microsoft-Windows-Security-Auditing Keywords=Audit Failure TargetUserName=admin IpAddress=10.0.0.5 LogonType=10`) so `query_logs` substring/regex searches, `ReadRawLine` / `ReadRecord`, `schema.EnrichWithLLMBudget`, and LLM citations are immediately readable even without Windows OS DLL message tables.
- **Citation Semantics**:
  - Assign 1-based sequential record index to `LogRecord.LineNum` so existing `[Security.evtx:42]` citation conventions work uniformly across all tools, while exposing the native Windows `event_record_id` as a queryable dynamic field.

### FR-3: Format-Aware Store Ingestion & Indexing (`internal/store`)
- During `store.Open(path)`, inspect the leading 8 bytes of each candidate file **before** `isBinaryFile` (which rejects `0x00` bytes in the first 512 bytes):
  - If the file starts with `ElfFile\x00`, ingest it through the `.evtx` adapter instead of the line-oriented `bufio.NewReaderSize` / `ReadSlice('\n')` text path.
  - Support both single `.evtx` files (`dendro inspect Security.evtx --no-llm`) and mixed directories containing `.evtx` alongside JSONL, syslog, and text logs (`dendro ask ./triage/ "..."`).
- Preserve existing store guarantees:
  - Bounded memory via compact per-record metadata (`CompactEntry` / chunk metadata preserving `ChunkOffset` alongside `RecordOffset` and `RecordSize`) + `os.File.ReadAt` random access.
  - Ensure `ReadRawLine` and `ReadRecord` return the synthesized single-line UTF-8 summary for `.evtx` entries so substring/regex matching, `schema.EnrichWithLLMBudget`, and `agent` `RawPreview` work uniformly.
  - Full compatibility with `Overview()`, `Query()`, `Aggregate()` (e.g., `group_by: "field:event_id"` or `"field:keywords"`), and `GetContext(ContextRequest)` (both line-range neighbor mode and cross-file UTC time-window correlation between `.evtx` and Linux/network logs).

### FR-4: Deterministic Synthetic `.evtx` Test Fixtures (`internal/evtx`, `internal/store`)
- Provide a self-contained Go test builder that constructs valid binary `.evtx` files (`ElfFile` header, `ElfChnk` chunk, `BinXml` templates, substitution arrays, GUIDs, SIDs, UTF-16LE strings, and a corrupt/truncated chunk edge case) for unit and integration tests—requiring zero real/sensitive Windows logs in the repository.

### FR-5: Documentation Updates (`README.md`, `conductor/product.md`, `conductor/tech-stack.md`)
- Update `README.md`, `conductor/product.md`, and `conductor/tech-stack.md` to document native offline `.evtx` support on Linux and Windows (while retaining the PowerShell export tip for users who specifically want OS-rendered DLL message prose from a live Windows host).

---

## 4. Non-Goals (Out of Scope for Track 004)
- **Live Windows Event Log API (`wevtapi.dll` / `EvtQuery`)**: May be considered in a future Windows-only enhancement track; Track 004 focuses on cross-platform offline `.evtx` files for forensic portability.
- **OS DLL Message-Table Rendering**: Extracting localized prose templates from Windows `.dll` binaries is out of scope; structured `EventID` + `EventData` fields provide full analytical fidelity for Dendro's query engine and LLM.

---

## 5. Acceptance Criteria
1. **Pure-Go `.evtx` Decoding**: Unit tests verify `internal/evtx` decodes `ElfFile` headers, `ElfChnk` chunks, `BinXml` templates/substitutions, `FILETIME` UTC timestamps, GUIDs, SIDs, integers, and UTF-16LE strings, and gracefully recovers from corrupt/truncated chunks without panicking or aborting valid records.
2. **Mixed-Directory Store Integration**: Integration tests verify `store.Open` ingests a directory containing both `.evtx` and text/JSONL logs, normalizes all timestamps to UTC, supports `query_logs` (`field_equals: {"event_id": "4625"}`), `aggregate_logs` (`group_by: "field:event_id"`), and `get_log_context` cross-file correlation.
3. **8K & 64K Agent / CLI Compatibility**: `dendro inspect <file.evtx> --no-llm`, `dendro ask`, and `dendro chat` work cleanly on `.evtx` datasets with `[file.evtx:<record>]` citations and zero regressions on existing text log formats.
4. **Zero External Dependencies & Clean Checks**: `go.mod` retains zero third-party dependencies, `test -z "$(gofmt -s -l .)"`, `go vet ./...`, `go test -race -count=1 ./...` (CI), and `CGO_ENABLED=0` Linux/Windows x64 cross-builds all pass.

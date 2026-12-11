# Track 004 Implementation Plan (`004-windows-evtx-support`)

## Overview
This plan breaks Track 004 (Offline Windows Event Log `.evtx` Support) into 3 sequential, testable checkpoints using pure Go stdlib (`CGO_ENABLED=0`, MIT-licensed, zero external dependencies).

---

## Checkpoint 1: Pure-Go `.evtx` Binary & `BinXml` Parser (`internal/evtx`)
- [x] Create `internal/evtx/reader.go` for `ElfFile\x00` header validation, 64 KiB `ElfChnk\x00` chunk iteration, event record framing (`0x2a 0x2a 0x00 0x00`, `EventRecordID`, `FILETIME` -> UTC `time.Time` with `0`/`0x7fffffffffffffff` sentinel guards), and corrupt/truncated chunk recovery.
- [x] Create `internal/evtx/binxml.go` implementing the `BinXml` token decoder: fragments, elements, attributes, text/entity nodes, chunk-scoped template definitions & instances, substitution arrays (including `NullType` `0x00` and nested `BinXml` `0x21` substitutions), and value types (UTF-16LE, ANSI, ints, hex ints, floats, booleans, binary blobs, GUID, SID, `FILETIME`, `SYSTEMTIME`, arrays).
- [x] Create `internal/evtx/record.go` providing structured `Event` extraction (`System`, `EventData`, `UserData`), `RecordRef` (`ChunkOffset`, `RecordOffset`, `RecordSize`) for random-access `ReadAt` decoding, `System.Keywords` audit-bit decoding (`0x0010000000000000` -> `Audit Failure`, `0x0020000000000000` -> `Audit Success`), and mapping to `parser.LogRecord` (canonical `Timestamp`, `Severity`, `Service`, `Host`, `PID`, synthesized UTF-8 `Message`/`Raw`, and dynamic `Fields`).
- [x] Create `internal/evtx/evtx_test.go` with a deterministic synthetic `.evtx` binary fixture builder testing Security (`4624`/`4625` with `Audit Success`/`Audit Failure` keywords, `4688`), System (`7045`), GUID/SID/UTF-16LE/nested `BinXml`/`NullType` value decoding, `FILETIME` sentinel guards, random-access `ReadAt` decoding, and corrupt/truncated chunk resilience.
- [x] **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./internal/evtx/... && go test -v -count=1 ./internal/evtx/...`

---

## Checkpoint 2: Store Format-Adapter & Mixed-Directory Integration (`internal/store`, `internal/schema`)
- [x] Update `internal/store` (`store.go`, `query.go`, `query_eval.go`) to detect `.evtx` files by 8-byte `ElfFile\x00` magic header **before** `isBinaryFile` during `store.Open` (both single `.evtx` files and recursive mixed directories alongside JSONL/syslog/text files).
- [x] Implement `.evtx` indexing and random-access record retrieval in `internal/store` preserving `ChunkOffset` alongside `RecordOffset`/`RecordSize` via `os.File.ReadAt`, assigning 1-based sequential record numbers to `LineNum` (`[Security.evtx:42]`), returning the synthesized single-line UTF-8 summary from `ReadRawLine` and `ReadRecord`, and preserving `event_record_id`, `keywords`, and all `EventData`/`UserData` fields.
- [x] Verify `internal/schema.ProfileStore` and `EnrichWithLLMBudget` profile `.evtx` dynamic fields (`event_id`, `channel`, `keywords`, `TargetUserName`, `IpAddress`, etc.) cleanly under both 8K and 64K budgets.
- [x] Add integration tests in `internal/store/store_test.go` and `internal/schema/schema_test.go` covering single `.evtx` ingestion, mixed `.evtx` + syslog/JSONL directories, `Query` (`field_equals` on `event_id` and `field_contains` on `keywords`), `Aggregate` (`group_by: "field:event_id"` and `"field:keywords"`), and `GetContext(ContextRequest)` (both line-range neighbor mode and cross-file UTC time-window correlation).
- [x] **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./... && go test -v -count=1 ./internal/store/... ./internal/schema/...`

---

## Checkpoint 3: Agent / CLI End-to-End Verification & Documentation (`internal/agent`, `internal/cli`, `README.md`, `conductor/*`)
- [x] Add end-to-end tests in `internal/agent/agent_test.go` and `internal/cli/cli_test.go` verifying `dendro inspect <file.evtx> --no-llm [--json]` and `dendro ask` / agent tool execution (`get_log_overview`, `get_inferred_schema`, `query_logs`, `aggregate_logs`, `get_log_context`) against synthetic `.evtx` datasets.
- [x] Update `README.md`, `conductor/product.md`, and `conductor/tech-stack.md` to document native offline `.evtx` ingestion on Linux and Windows (keeping the PowerShell export tip as an optional way to include OS-rendered DLL prose from a live Windows host).
- [x] Check off all Track 004 items in `plan.md` and mark `004-windows-evtx-support` completed (`[x]`) in `conductor/tracks.md`.
- [x] **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./... && go test -v -count=1 ./...` and `CGO_ENABLED=0` Linux/Windows x64 cross-builds.


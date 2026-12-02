# Track 002 Implementation Plan (`002-small-llm-8k-support`)

## Overview
This plan breaks Track 002 (Small LLM & 8K Context Window Support targeting 3B–8B models such as IBM Granite 4.2:8b and 3b) into 3 testable checkpoints scheduled immediately after Track 001 completes (or integrated cleanly with the schema & agent layers).

---

## Checkpoint 1: Manual Context Configuration, Provider Auto-Detection & Budget Policy (`internal/config`, `internal/llm`)
- [x] Extend `Config` and `FlagOverrides` in `internal/config/config.go` with `ContextWindow int` (`--context-window`, `DENDRO_CONTEXT_WINDOW` / `OPENAI_CONTEXT_WINDOW`, `.dendro.json` `"context_window"`).
- [x] Implement provider context-size auto-detection in `internal/llm/client.go` (`DetectContextWindow(ctx)` / `CheckHealth(ctx)`):
  - Parse `max_model_len`, `context_length`, `context_window`, `n_ctx`, and `meta.n_ctx_train` from `GET <base_url>/models` model objects.
  - Probe `<origin>/props` (`default_generation_settings.n_ctx`) and `<origin>/api/show` (`num_ctx` / `model_info["*.context_length"]`) when `/v1/models` omits context metadata.
  - Fall back to `DefaultContextWindowForModel(model string) int` (`8192` tokens for `granite`, `3b`, `7b`, `8b`, `mini`, `phi`; `65536` otherwise) when offline or when provider metadata is absent.
- [x] Implement `ContextBudget` struct and `BudgetForContextWindow(tokens int) ContextBudget` returning adaptive limits (`MaxInputBytes`, `SchemaBatchSize`, `SchemaSampleLines`, `QueryDefaultLimit`, `QueryMaxLimit`, `MaxLinePreviewChars`).
- [x] Add unit tests in `internal/config/config_test.go` and `internal/llm/client_test.go` covering CLI/env/config-file manual overrides, provider auto-detection across `/v1/models`, `/props`, and `/api/show`, `granite4.2:8b` / `granite4.2:3b` heuristic fallback, and `ContextBudget` tier calculations.
- **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./internal/config/... ./internal/llm/... && go test -v -count=1 ./internal/config/... ./internal/llm/...`

---

## Checkpoint 2: Batched 8K-Safe Schema Inference (`internal/schema`)
- [x] Update `EnrichWithLLM` in `internal/schema/infer.go` to accept/use `config.ContextBudget` (or batching options):
  - Split `DynamicFields` into batches of `budget.SchemaBatchSize` (8 fields per batch in 8K mode).
  - Cap sample log lines to `budget.SchemaSampleLines` and truncate sample lines to `budget.MaxLinePreviewChars`.
  - Use a concise JSON prompt format optimized for 3B/8B instruction-tuned models (like IBM Granite 4.2 8B/3B) and merge partial batch successes cleanly.
- [x] Add unit tests in `internal/schema/schema_test.go` verifying multi-batch LLM enrichment for 20+ fields under an 8K budget, prompt size bounds, and partial-batch fallback.
- **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./internal/schema/... && go test -v -count=1 ./internal/schema/...`

---

## Checkpoint 3: 8K Rolling History Compaction, Empty-Response Recovery & Resilient 3B/8B Tool-Call Parsing (`internal/agent`, `internal/llm`)
- [ ] Implement compact, flat JSON tool schemas (< 800 tokens total across all 5 tools) in `internal/agent/tools.go` and scale `query_logs` / `get_log_context` limits and line truncation using `config.ContextBudget`.
- [ ] Implement rolling message history compaction and oldest-turn eviction in `internal/agent/agent.go` so multi-turn conversations automatically summarize/truncate older `role: "tool"` payloads and drop oldest completed Q&A turns before exceeding `budget.MaxInputBytes` in an 8K context window.
- [ ] Implement empty-response & `finish_reason: "length"` recovery in `internal/agent/agent.go`: never append blank assistant replies to history; automatically run aggressive history compaction and retry once on empty/length-truncated output, rolling back cleanly with an actionable error if the retry also returns empty.
- [ ] Implement fallback tool-call extraction in `internal/agent` / `internal/llm` so tool calls emitted in `message.content` (`<tool_call>...</tool_call>`, `[TOOL_CALLS]`, or fenced/raw JSON objects matching a registered tool) by 3B/8B models are transparently converted and executed.
- [ ] Update `README.md` and `conductor/product.md` / `conductor/tech-stack.md` to document small-model (8K / Granite 4.2 8B & 3B) support and `--context-window`.
- [ ] Add unit tests in `internal/agent/agent_test.go` verifying 8K history compaction, oldest-turn eviction, empty-response auto-compact retry + rollback, and fallback tool-call parsing for 3B/8B model outputs.
- **Verification**: `test -z "$(gofmt -s -l .)" && go vet ./... && go test -v -count=1 ./...`

# Track 002 Specification: Small LLM & 8K Context Window Support (`002-small-llm-8k-support`)

## 1. Objective
Enable `dendro` to operate reliably and accurately with compact local language models (3B to 8B parameters, such as **IBM Granite 4.2 8B / 3B**) constrained to small context windows (**~8K tokens** / `8192` tokens).

While larger local models (e.g., 20B+ with 64K token windows) can ingest wide tool schemas, large field profiles, and 50-line query pages in a single turn, 3B–8B models operating inside an 8K context budget require:
1. **Adaptive context-window budgeting** (scaling prompt sizes, sample counts, line truncation, and rolling history pruning to fit comfortably within 8,192 tokens).
2. **Batched schema inference** (splitting dynamic field inference across small batches so responses never truncate).
3. **Compact, flat tool schemas & resilient tool-call parsing** (supporting both native OpenAI `tool_calls` and fallback JSON/text tool-call extraction for 3B/8B models).

---

## 2. Target Models & Operating Constraints
- **Primary Reference Targets**:
  - **IBM Granite 4.2 8B** (e.g., `granite4.2:8b` / GGUF variants via any OpenAI-compatible runtime)
  - **IBM Granite 4.2 3B** (e.g., `granite4.2:3b`)
- **Context Window Budget**:
  - Target floor: **`8192` tokens** (~28–32 KB of text across system prompt + tool definitions + conversation history + tool outputs + completion reserve).
  - Reserve at least **1,500–2,048 tokens** for model output generation, leaving a hard ceiling of **~6,000 input tokens** (~22–24 KB of UTF-8 text) per turn.

---

## 3. Functional Requirements

### FR-1: Manual Configuration & Provider Context-Size Auto-Detection (`internal/config`, `internal/llm`)
- **4-Tier Precedence for Context Window Size** (highest to lowest):
  1. **CLI Flag**: `--context-window <tokens>` (e.g., `--context-window 8192`).
  2. **Environment Variable**: `DENDRO_CONTEXT_WINDOW` (with fallback to `OPENAI_CONTEXT_WINDOW`).
  3. **Configuration File (`.dendro.json`, `~/.config/dendro/config.json`, or `--config <path>`)**:
     ```json
     {
       "base_url": "http://localhost:11434/v1",
       "model": "granite4.2:8b",
       "context_window": 8192
     }
     ```
  4. **Automatic Provider Detection (`DetectContextWindow(ctx)`) with Model-Preset Fallback**:
     - When `ContextWindow` is not manually overridden via CLI, env var, or config file (`0` / omitted), query the LLM provider at startup / health-check time:
       - **Primary (`GET <base_url>/models`)**: Inspect the configured model's JSON object in `data[]` for standard provider context fields:
         - `max_model_len` (vLLM)
         - `context_length` or `context_window` (OpenRouter, LiteLLM, LM Studio, LocalAI)
         - `n_ctx` or `meta.n_ctx_train` (`llama.cpp` / `llama-server`)
       - **Secondary Provider Metadata Probes** (fast, non-fatal fallback if `/v1/models` omits context size):
         - `GET <origin>/props` (`llama.cpp` server active slot `default_generation_settings.n_ctx`).
         - `POST <origin>/api/show` with `{"model": "<configured_model>"}` (local model runners exposing `parameters` `num_ctx` or `model_info["*.context_length"]`).
       - **Offline / Minimal-Schema Fallback**: If the provider does not expose context metadata (or `--no-llm` / offline), fall back to `DefaultContextWindowForModel(model)` (`8192` tokens for `granite`, `3b`, `7b`, `8b`, `mini`, `phi`; `65536` tokens otherwise).
- Expose a `ContextBudget` policy helper computed from the resolved `ContextWindow`:
  - `ContextWindow`: resolved token limit (e.g., `8192`, `16384`, `32768`, `65536`) and `Source` (`"flag"`, `"env"`, `"config_file"`, `"provider_detected"`, `"model_heuristic"`, `"default"`).
  - `MaxInputBytes`: approximate safe input byte budget (`ContextWindow * 3` bytes after reserving completion tokens).
  - `SchemaBatchSize`: max dynamic fields per LLM schema inference call (`8` in 8K mode vs. `30` in 64K mode, scaled proportionally).
  - `SchemaSampleLines`: max sample log lines included in schema inference prompts (`3` lines capped at `180` chars each in 8K mode vs. `8` lines capped at `400` chars in 64K mode).
  - `QueryDefaultLimit` & `QueryMaxLimit`: default/max log lines returned per `query_logs` or `get_log_context` tool call (`15` default / `25` max in 8K mode vs. `50` default / `100` max in 64K mode).
  - `MaxLinePreviewChars`: per-line character truncation limit in tool outputs (`200` chars in 8K mode vs. `500` chars in 64K mode).

### FR-2: Batched & Compact Schema Inference (`internal/schema`)
- **Field Batching**:
  - When `len(report.DynamicFields) > budget.SchemaBatchSize`, split `DynamicFields` into sequential batches of `budget.SchemaBatchSize` (e.g., 8 fields per batch in 8K mode) and merge the results.
- **Compact Prompt & Response Format for 3B/8B Models**:
  - In 8K mode, use a concise system prompt and compact field representation (omitting verbose decorative prose) so 3B and 8B models consistently return valid JSON without hitting output token truncation.
  - Retain deterministic baseline guesses for any batch or field that fails to parse, so partial batch success still enriches the report.

### FR-3: 8K-Safe Agent Context Management, Rolling Pruning & Empty-Response Recovery (`internal/agent`)
- **Compact Tool Schemas**:
  - Keep the 5 tool definitions (`get_log_overview`, `get_inferred_schema`, `query_logs`, `aggregate_logs`, `get_log_context`) flat and concise (< 800 tokens total across all 5 tool definitions) so 3B/8B models do not waste context or get confused by deeply nested JSON Schema parameters.
- **Rolling Tool-Output Compression & Oldest-Turn Eviction**:
  - Track estimated input token/byte usage across `messages` before every `ChatCompletion` call.
  - When total message size approaches `budget.MaxInputBytes` (e.g., on Turn 3+ of an investigation in 8K mode):
    1. Automatically compact older `role: "tool"` messages (replacing old raw log dumps from earlier turns with a 1–2 line summary header + `[truncated older tool output to fit context window; re-query if needed]`) while keeping the system prompt, user question, and most recent tool outputs intact.
    2. If compacted history still exceeds `budget.MaxInputBytes`, evict the oldest completed `(user -> assistant)` exchange pairs while retaining the system prompt and current turn.
- **Empty-Response & Length-Truncation Guardrail (Auto-Compact Retry + Rollback)**:
  - Never accept a blank `choice.Content` (with no `tool_calls`) as a valid final answer and never append a blank assistant message into `a.messages`.
  - If a provider returns empty `content` (with no `tool_calls`) or `finish_reason == "length"` with blank/unusable output, automatically trigger an aggressive history compaction (compacting all prior tool outputs and evicting older completed turns) and retry the request once.
  - If the retry still produces an empty response, roll back the turn's messages cleanly and return an actionable error (e.g., advising `/reset` or verifying `--context-window`) rather than printing a blank reply or poisoning the session history.

### FR-4: Resilient Tool-Call Extraction for 3B/8B Models (`internal/llm`, `internal/agent`)
- Smaller models (3B/8B, including Granite variants under certain quantization/template configurations) sometimes emit tool invocations inside `message.content` (e.g., as a JSON object `{"name": "query_logs", "arguments": {...}}`, `[TOOL_CALLS] [...]`, or `<tool_call>...</tool_call>` blocks) instead of populating OpenAI's top-level `message.tool_calls` array.
- Implement a fallback tool-call extractor in `internal/agent` (or `internal/llm`):
  - If `len(choice.Message.ToolCalls) == 0`, inspect `choice.Message.Content` for recognized tool-call blocks (`<tool_call>`, `[TOOL_CALLS]`, or standalone fenced/unfenced JSON matching a registered tool name and arguments).
  - Also normalize `Function.Arguments` when a model returns an already-decoded JSON object or double-encoded string.

---

## 4. Acceptance Criteria
1. **Manual Configuration & Provider Auto-Detection**:
   - `config.Load` supports manual configuration via `--context-window`, `DENDRO_CONTEXT_WINDOW` / `OPENAI_CONTEXT_WINDOW`, and `.dendro.json` `"context_window"`.
   - When not manually configured, `internal/llm` auto-detects the model's supported context window from provider metadata (`GET /v1/models` fields `max_model_len`, `context_length`, `context_window`, `n_ctx`, plus `/props` and `/api/show` probes), falling back to `8192` for `granite4.2:8b` / `granite4.2:3b` (and `65536` default) when provider metadata is unavailable.
2. **8K Schema Batching**: Unit tests verify that `EnrichWithLLM` batches 20+ dynamic fields into multiple small requests when configured for an `8192` context window, keeping every request prompt under the 8K budget.
3. **8K Rolling Context Pruning & Empty-Response Recovery**: Unit tests verify that a multi-turn agent investigation with large tool outputs automatically compacts older tool outputs and evicts oldest completed turns so no `ChatCompletion` request exceeds the 8K input budget, and that an empty response (or `finish_reason: "length"` with blank content) triggers an automatic compact-and-retry (or clean rollback + error without polluting history).
4. **3B/8B Fallback Tool-Call Parsing**: Unit tests verify that tool calls emitted inside `message.content` (`<tool_call>...</tool_call>`, `[TOOL_CALLS]`, or raw JSON tool objects) are parsed and executed identically to native `message.tool_calls`.
5. **Clean Formatting & Tests**: `test -z "$(gofmt -s -l .)"`, `go vet ./...`, and `go test -v -count=1 ./...` pass with 0 errors.

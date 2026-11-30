# Conductor Tracks Registry (`dendro`)

This file tracks all past, active, and planned development tracks for `dendro`.

## Status Legend
- `[ ]` Planned / Pending Approval
- `[~]` In Progress
- `[x]` Completed

---

## Tracks

| ID | Track Title | Status | Spec & Plan | Summary |
| :--- | :--- | :---: | :--- | :--- |
| `001-core-dendro` | **Core Dendro Engine: Multi-Format Ingestion, Auto-Timestamps, Schema Inference & Agentic Q&A CLI** | `[x]` | [spec.md](tracks/001-core-dendro/spec.md) · [plan.md](tracks/001-core-dendro/plan.md) | End-to-end foundation in Go: automatic timestamp detection, syslog & JSONL streaming parser, large-file byte-offset indexing & query engine, deterministic + LLM field inference, OpenAI-compatible tool-calling Q&A agent, and `inspect` / `ask` / `chat` CLI. |
| `002-small-llm-8k-support` | **Small LLM & 8K Context Window Support (3B–8B Models / IBM Granite 4.2)** | `[ ]` | [spec.md](tracks/002-small-llm-8k-support/spec.md) · [plan.md](tracks/002-small-llm-8k-support/plan.md) | Adaptive context-window budgeting (`--context-window`, auto-preset `8192` for Granite 4.2 8B/3B & small models), batched dynamic field inference, rolling tool-output history compaction, and fallback tool-call parsing for 3B–8B models. |

package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"dendro/internal/llm"
)

// Guardrail constants bounding tool outputs for 64K-token LLM contexts.
const (
	DefaultQueryLimit       = 50
	MaxQueryLimit           = 50
	DefaultContextLines     = 5
	MaxContextLines         = 25
	MaxContextWindowResults = 50
	DefaultAggregateTopN    = 20
	MaxAggregateTopN        = 100
	MaxLinePreviewRunes     = 500
)

// Tools returns the OpenAI-compatible tool definitions registered for the investigation agent.
func Tools() []llm.Tool {
	return []llm.Tool{
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "get_log_overview",
				Description: "Get a high-level overview of all ingested log files, line counts, formats, time bounds, and severity counts.",
				Parameters: map[string]any{
					"type":                 "object",
					"properties":           map[string]any{},
					"additionalProperties": false,
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "get_inferred_schema",
				Description: "Inspect canonical and dynamic log fields, inferred data types, sample values, and semantic meanings.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"category": map[string]any{
							"type":        "string",
							"enum":        []string{"all", "canonical", "dynamic"},
							"description": "Filter fields by category (default: all).",
						},
					},
					"additionalProperties": false,
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "query_logs",
				Description: "Search and filter log lines by time window, file pattern, severity, field predicates, substring, or regex. Returns up to 50 matches per call with [file:line] citations.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"file_pattern":    map[string]any{"type": "string", "description": "Glob or substring matched against relative file paths."},
						"start_time":      map[string]any{"type": "string", "description": "Inclusive start timestamp (RFC3339, ISO-8601, or Unix epoch)."},
						"end_time":        map[string]any{"type": "string", "description": "Inclusive end timestamp (RFC3339, ISO-8601, or Unix epoch)."},
						"severities":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Filter by severity levels (TRACE, DEBUG, INFO, WARN, ERROR, FATAL)."},
						"field_equals":    map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Exact key-value matches on canonical or dynamic fields."},
						"field_contains":  map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Case-insensitive substring matches on canonical or dynamic fields."},
						"query_substring": map[string]any{"type": "string", "description": "Case-insensitive substring match against the raw log line."},
						"regex":           map[string]any{"type": "string", "description": "Regular expression matched against the raw log line."},
						"limit":           map[string]any{"type": "integer", "description": "Maximum records to return (default 50, max 50)."},
						"offset":          map[string]any{"type": "integer", "description": "Pagination offset into matching records (default 0)."},
					},
					"additionalProperties": false,
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "aggregate_logs",
				Description: "Group and count matching log entries by severity, file, service, host, field:<key>, or time_bucket.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"group_by":        map[string]any{"type": "string", "description": "Grouping key: severity, file, service, host, field:<key>, or time_bucket."},
						"bucket_size":     map[string]any{"type": "string", "description": "Time bucket size for time_bucket (1m, 5m, 15m, 1h, 1d; default 1h)."},
						"top_n":           map[string]any{"type": "integer", "description": "Maximum buckets to return (default 20, max 100)."},
						"file_pattern":    map[string]any{"type": "string"},
						"start_time":      map[string]any{"type": "string"},
						"end_time":        map[string]any{"type": "string"},
						"severities":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"field_equals":    map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
						"field_contains":  map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
						"query_substring": map[string]any{"type": "string"},
						"regex":           map[string]any{"type": "string"},
					},
					"required":             []string{"group_by"},
					"additionalProperties": false,
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        "get_log_context",
				Description: "Retrieve surrounding lines around file:line or perform cross-file timeline correlation within +-window of a target timestamp.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"file":      map[string]any{"type": "string", "description": "Relative path, full path, or unique basename of the target file."},
						"line_num":  map[string]any{"type": "integer", "description": "1-based target line number."},
						"before":    map[string]any{"type": "integer", "description": "Lines before target line in line mode (default 5, max 25)."},
						"after":     map[string]any{"type": "integer", "description": "Lines after target line in line mode (default 5, max 25)."},
						"timestamp": map[string]any{"type": "string", "description": "Target timestamp for cross-file window correlation."},
						"window":    map[string]any{"type": "string", "description": "Half-width duration for cross-file timeline correlation (e.g., 5s, 1m, 1h, 1d)."},
					},
					"additionalProperties": false,
				},
			},
		},
	}
}

// ExecuteTool dispatches a named deterministic investigation tool with JSON arguments.
func (a *Agent) ExecuteTool(name string, argsJSON string) (string, error) {
	trimmed := strings.TrimSpace(argsJSON)
	if trimmed == "" {
		trimmed = "{}"
	}
	if !json.Valid([]byte(trimmed)) {
		return "", fmt.Errorf("invalid JSON arguments for %s", name)
	}

	switch name {
	case "get_log_overview":
		return a.execGetLogOverview(trimmed)
	case "get_inferred_schema":
		return a.execGetInferredSchema(trimmed)
	case "query_logs":
		return a.execQueryLogs(trimmed)
	case "aggregate_logs":
		return a.execAggregateLogs(trimmed)
	case "get_log_context":
		return a.execGetLogContext(trimmed)
	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}

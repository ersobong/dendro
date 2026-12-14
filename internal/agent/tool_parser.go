package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ersobong/dendro/internal/llm"
)

const markdownFence = "```"

var registeredTools = map[string]struct{}{
	"get_log_overview":    {},
	"get_inferred_schema": {},
	"query_logs":          {},
	"aggregate_logs":      {},
	"get_log_context":     {},
}

func isRegisteredTool(name string) bool {
	_, ok := registeredTools[name]
	return ok
}

// asciiIndexFold returns the byte index of the first ASCII case-insensitive match
// of lowerTarget in s, or -1 if not found. lowerTarget must be pure ASCII lowercase.
// Comparing byte-by-byte avoids Unicode ToLower byte-length changes (e.g. U+0130, U+212A).
func asciiIndexFold(s, lowerTarget string) int {
	n := len(lowerTarget)
	if n == 0 {
		return 0
	}
	if len(s) < n {
		return -1
	}
	for i := 0; i <= len(s)-n; i++ {
		matched := true
		for j := 0; j < n; j++ {
			c := s[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != lowerTarget[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func asciiHasPrefixFold(s, lowerPrefix string) bool {
	return len(s) >= len(lowerPrefix) && asciiIndexFold(s[:len(lowerPrefix)], lowerPrefix) == 0
}

func hasTruncatedToolCallPrefix(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return false
	}
	return asciiIndexFold(trimmed, "<tool_call>") >= 0 || asciiHasPrefixFold(trimmed, "[tool_calls]")
}

func stripMarkdownFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, markdownFence) {
		return s
	}
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		s = s[nl+1:]
	} else {
		s = strings.TrimPrefix(s, markdownFence)
	}
	if end := strings.LastIndex(s, markdownFence); end >= 0 {
		s = s[:end]
	}
	return strings.TrimSpace(s)
}

// normalizeToolArguments unwraps empty, null, or double-encoded JSON strings and compacts valid JSON.
func normalizeToolArguments(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return "{}"
	}
	for i := 0; i < 3; i++ {
		if strings.HasPrefix(trimmed, "\"") && strings.HasSuffix(trimmed, "\"") {
			var inner string
			if err := json.Unmarshal([]byte(trimmed), &inner); err == nil {
				trimmed = strings.TrimSpace(inner)
				if trimmed == "" || trimmed == "null" {
					return "{}"
				}
				continue
			}
		}
		break
	}
	if json.Valid([]byte(trimmed)) {
		var buf bytes.Buffer
		if err := json.Compact(&buf, []byte(trimmed)); err == nil {
			return buf.String()
		}
	}
	return trimmed
}

func normalizeAnyArguments(v any) string {
	if v == nil {
		return "{}"
	}
	if s, ok := v.(string); ok {
		return normalizeToolArguments(s)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return normalizeToolArguments(string(b))
}

// extractAndNormalizeToolCalls normalizes native tool-call arguments/IDs or extracts
// fallback tool calls from msg.Content when native tool_calls is empty.
func extractAndNormalizeToolCalls(msg *llm.Message) {
	if msg == nil {
		return
	}
	if len(msg.ToolCalls) > 0 {
		for i := range msg.ToolCalls {
			if strings.TrimSpace(msg.ToolCalls[i].ID) == "" {
				msg.ToolCalls[i].ID = fmt.Sprintf("native_call_%d", i+1)
			}
			if strings.TrimSpace(msg.ToolCalls[i].Type) == "" {
				msg.ToolCalls[i].Type = "function"
			}
			msg.ToolCalls[i].Function.Arguments = normalizeToolArguments(msg.ToolCalls[i].Function.Arguments)
		}
		return
	}
	if strings.TrimSpace(msg.Content) == "" {
		return
	}
	calls, err := parseFallbackToolCalls(msg.Content)
	if err != nil || len(calls) == 0 {
		return
	}
	msg.ToolCalls = calls
	msg.Content = ""
}

func parseFallbackToolCalls(content string) ([]llm.ToolCall, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil, nil
	}

	// 1. <tool_call>...</tool_call> blocks (single or multiple), using ASCII-safe byte indexing.
	rest := trimmed
	var calls []llm.ToolCall
	for {
		startIdx := asciiIndexFold(rest, "<tool_call>")
		if startIdx == -1 {
			break
		}
		afterOpen := startIdx + len("<tool_call>")
		relEnd := asciiIndexFold(rest[afterOpen:], "</tool_call>")
		if relEnd == -1 {
			break
		}
		endIdx := afterOpen + relEnd
		block := stripMarkdownFence(rest[afterOpen:endIdx])
		if subCalls, err := parseJSONToToolCalls(block); err == nil && len(subCalls) > 0 {
			calls = append(calls, subCalls...)
		}
		rest = rest[endIdx+len("</tool_call>"):]
	}
	if len(calls) > 0 {
		assignFallbackIDs(calls)
		return calls, nil
	}

	// 2. [TOOL_CALLS] prefix (JSON array or object).
	if asciiHasPrefixFold(trimmed, "[tool_calls]") {
		jsonPart := stripMarkdownFence(trimmed[len("[TOOL_CALLS]"):])
		if subCalls, err := parseJSONToToolCalls(jsonPart); err == nil && len(subCalls) > 0 {
			assignFallbackIDs(subCalls)
			return subCalls, nil
		}
	}

	// 3. Standalone fenced code block.
	if strings.HasPrefix(trimmed, markdownFence) && strings.HasSuffix(trimmed, markdownFence) {
		inner := stripMarkdownFence(trimmed)
		if subCalls, err := parseJSONToToolCalls(inner); err == nil && len(subCalls) > 0 {
			assignFallbackIDs(subCalls)
			return subCalls, nil
		}
	}

	// 4. Raw standalone JSON object or array.
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if subCalls, err := parseJSONToToolCalls(trimmed); err == nil && len(subCalls) > 0 {
			assignFallbackIDs(subCalls)
			return subCalls, nil
		}
	}

	return nil, nil
}

func assignFallbackIDs(calls []llm.ToolCall) {
	for i := range calls {
		calls[i].ID = fmt.Sprintf("fallback_call_%d", i+1)
	}
}

func parseJSONToToolCalls(jsonStr string) ([]llm.ToolCall, error) {
	var raw any
	if err := json.Unmarshal([]byte(jsonStr), &raw); err != nil {
		return nil, err
	}
	var items []any
	switch v := raw.(type) {
	case []any:
		items = v
	case map[string]any:
		items = []any{v}
	default:
		return nil, fmt.Errorf("unexpected JSON type %T", raw)
	}
	if len(items) == 0 {
		return nil, nil
	}

	calls := make([]llm.ToolCall, 0, len(items))
	for idx, itm := range items {
		m, ok := itm.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("tool call item %d is not an object", idx)
		}
		name, args, validShape := extractToolObject(m)
		if !validShape || name == "" || !isRegisteredTool(name) {
			return nil, fmt.Errorf("unregistered or invalid tool call %q at index %d", name, idx)
		}
		calls = append(calls, llm.ToolCall{
			Type: "function",
			Function: llm.FunctionCall{
				Name:      name,
				Arguments: normalizeAnyArguments(args),
			},
		})
	}
	return calls, nil
}

func extractToolObject(m map[string]any) (string, any, bool) {
	if t, _ := m["type"].(string); t == "function" {
		if fn, ok := m["function"].(map[string]any); ok {
			name, _ := fn["name"].(string)
			args, hasArgs := fn["arguments"]
			if !hasArgs {
				args, hasArgs = fn["parameters"]
			}
			if !hasArgs && len(fn) != 1 {
				return "", nil, false
			}
			return strings.TrimSpace(name), args, true
		}
	}
	name, hasName := m["name"].(string)
	if !hasName {
		return "", nil, false
	}
	args, hasArgs := m["arguments"]
	if !hasArgs {
		args, hasArgs = m["parameters"]
	}
	if !hasArgs && len(m) != 1 {
		return "", nil, false
	}
	return strings.TrimSpace(name), args, true
}

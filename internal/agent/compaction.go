package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ersobong/dendro/internal/llm"
)

const (
	olderToolTruncatedMarker   = "[truncated older tool output to fit context window; re-query if needed]"
	currentToolTruncatedMarker = "[truncated tool output to fit context window; re-query if needed]"
	toolSnippetMaxRunes        = 120
)

func estimateToolsBytes(tools []llm.Tool) int {
	if len(tools) == 0 {
		return 0
	}
	b, err := json.Marshal(tools)
	if err != nil {
		return 0
	}
	return len(b)
}

func estimateMessageBytes(m llm.Message) int {
	total := 32 + len(m.Role) + len(m.ToolCallID) + len(m.Name) + len(m.Content)
	for _, tc := range m.ToolCalls {
		total += 24 + len(tc.ID) + len(tc.Type) + len(tc.Function.Name) + len(tc.Function.Arguments)
	}
	return total
}

func estimateInputBytes(messages []llm.Message, toolsBytes int) int {
	total := toolsBytes
	for _, m := range messages {
		total += estimateMessageBytes(m)
	}
	return total
}

func isCompactedToolOutput(content string) bool {
	return strings.Contains(content, olderToolTruncatedMarker)
}

func compactToolOutput(toolName, content string) string {
	if isCompactedToolOutput(content) {
		return content
	}
	name := strings.TrimSpace(toolName)
	if name == "" {
		name = "unknown_tool"
	}
	singleLine := strings.Join(strings.Fields(content), " ")
	snippet := truncateRunes(singleLine, toolSnippetMaxRunes)
	compacted := fmt.Sprintf("Tool %s (%d bytes): %s\n%s", name, len(content), snippet, olderToolTruncatedMarker)
	if len(compacted) >= len(content) {
		return content
	}
	return compacted
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	return s[:cut]
}

func truncateToMaxBytes(s string, maxBytes int, marker string) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= len(marker) {
		return truncateUTF8Bytes(s, maxBytes)
	}
	suffix := "\n" + marker
	if maxBytes <= len(suffix) {
		return marker
	}
	budget := maxBytes - len(suffix)
	prefix := strings.TrimRight(truncateUTF8Bytes(s, budget), " \t\r\n")
	return prefix + suffix
}

func findCurrentUserIndex(messages []llm.Message) int {
	for i := len(messages) - 1; i >= 1; i-- {
		if messages[i].Role == "user" {
			return i
		}
	}
	return len(messages)
}

// latestToolBatchStart returns the starting index of trailing role=="tool" messages
// in the current turn, or len(messages) if the tail is not a tool-call batch.
func latestToolBatchStart(messages []llm.Message, currentUserIdx int) int {
	start := len(messages)
	for i := len(messages) - 1; i > currentUserIdx; i-- {
		if messages[i].Role == "tool" {
			start = i
			continue
		}
		break
	}
	return start
}

// evictOldestCompletedTurn drops the oldest completed Q&A turn prior to currentUserIdx.
// Returns true if a turn was evicted.
func (a *Agent) evictOldestCompletedTurn() bool {
	currentUserIdx := findCurrentUserIndex(a.messages)
	if currentUserIdx <= 1 {
		return false
	}
	// Completed turns exist in a.messages[1:currentUserIdx].
	// Find the start of the second turn (next role=="user" after index 1),
	// or currentUserIdx if there is only one completed turn before currentUserIdx.
	dropEnd := currentUserIdx
	for i := 2; i < currentUserIdx; i++ {
		if a.messages[i].Role == "user" {
			dropEnd = i
			break
		}
	}
	if dropEnd <= 1 {
		return false
	}
	// Preserve messages[0] (system prompt) and everything from dropEnd onward.
	rebuilt := make([]llm.Message, 0, 1+(len(a.messages)-dropEnd))
	rebuilt = append(rebuilt, a.messages[0])
	rebuilt = append(rebuilt, a.messages[dropEnd:]...)
	a.messages = rebuilt
	return true
}

func (a *Agent) compactHistoryForBudget(toolsBytes int) {
	maxBytes := a.budget.MaxInputBytes
	if maxBytes <= 0 || estimateInputBytes(a.messages, toolsBytes) <= maxBytes {
		return
	}

	currentUserIdx := findCurrentUserIndex(a.messages)
	batchStart := latestToolBatchStart(a.messages, currentUserIdx)

	// 1. Compact older role=="tool" messages (preserving system, current user, and latest tool batch).
	for i := 1; i < len(a.messages); i++ {
		if i >= batchStart {
			continue
		}
		if a.messages[i].Role == "tool" && !isCompactedToolOutput(a.messages[i].Content) {
			a.messages[i].Content = compactToolOutput(a.messages[i].Name, a.messages[i].Content)
			if estimateInputBytes(a.messages, toolsBytes) <= maxBytes {
				return
			}
		}
	}

	// 2. Atomically evict oldest completed Q&A turn(s) prior to the current turn.
	for estimateInputBytes(a.messages, toolsBytes) > maxBytes {
		if !a.evictOldestCompletedTurn() {
			break
		}
	}
	if estimateInputBytes(a.messages, toolsBytes) <= maxBytes {
		return
	}

	// 3. Current-turn fallback compaction: truncate latest tool batch if still over budget.
	currentUserIdx = findCurrentUserIndex(a.messages)
	batchStart = latestToolBatchStart(a.messages, currentUserIdx)
	for i := batchStart; i < len(a.messages); i++ {
		excess := estimateInputBytes(a.messages, toolsBytes) - maxBytes
		if excess <= 0 {
			return
		}
		if a.messages[i].Role != "tool" {
			continue
		}
		targetLen := len(a.messages[i].Content) - excess
		if targetLen < 0 {
			targetLen = 0
		}
		a.messages[i].Content = truncateToMaxBytes(a.messages[i].Content, targetLen, currentToolTruncatedMarker)
	}
}

// compactHistoryAggressive compacts all tool outputs (including the latest batch)
// and evicts at least one oldest completed Q&A turn if present, then enforces MaxInputBytes.
func (a *Agent) compactHistoryAggressive(toolsBytes int) {
	for i := 1; i < len(a.messages); i++ {
		if a.messages[i].Role == "tool" && !isCompactedToolOutput(a.messages[i].Content) {
			a.messages[i].Content = compactToolOutput(a.messages[i].Name, a.messages[i].Content)
		}
	}
	a.evictOldestCompletedTurn()
	a.compactHistoryForBudget(toolsBytes)
}

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dendro/internal/config"
	"dendro/internal/llm"
	"dendro/internal/schema"
	"dendro/internal/store"
)

const systemPrompt = `You are Dendro, a local-first log analysis and timeline correlation investigator.

Rules:
1. Always inspect the logs using the provided deterministic tools (get_log_overview, get_inferred_schema, query_logs, aggregate_logs, get_log_context) rather than guessing or inventing log contents.
2. Start by understanding the log layout, time range, and fields with get_log_overview, get_inferred_schema, and aggregate_logs, then use narrow query_logs filters (time bounds, severities, file patterns, field predicates) instead of broad unfiltered queries.
3. Every factual claim, error event, metric, or timeline step in your answer MUST cite the exact relative file path and 1-based line number in brackets, e.g. [auth.log:42] or [syslog/gateway.log:10-12].
4. Use get_log_context to inspect surrounding stack traces or correlate events across multiple log files around a timestamp.
5. Be concise, accurate, and explicitly state if the logs do not contain evidence to answer part of the question.`

// ToolExecution records a single tool call and its output during Ask.
type ToolExecution struct {
	ToolCallID string `json:"tool_call_id"`
	Name       string `json:"name"`
	Arguments  string `json:"arguments"`
	Output     string `json:"output"`
	IsError    bool   `json:"is_error,omitempty"`
}

// AnswerResult summarizes a completed or aborted investigation turn sequence.
type AnswerResult struct {
	Answer    string          `json:"answer"`
	TurnsUsed int             `json:"turns_used"`
	ToolCalls int             `json:"tool_calls"`
	ToolTrace []ToolExecution `json:"tool_trace,omitempty"`
}

// AgentOptions configures an Agent instance.
type AgentOptions struct {
	MaxTurns int
	Schema   *schema.SchemaReport
}

// Agent orchestrates multi-turn tool-calling log investigations.
// Agent maintains stateful conversation history and is intended for sequential use within a single session (not concurrent use across goroutines).
//
// Note: The Agent is not safe for concurrent use across goroutines; callers should ensure
// sequential access to a single Agent instance.
type Agent struct {
	store    *store.Store
	client   *llm.Client
	schema   schema.SchemaReport
	maxTurns int
	messages []llm.Message
}

// New creates a new investigation Agent backed by st and client.
func New(st *store.Store, client *llm.Client, opts ...AgentOptions) (*Agent, error) {
	if st == nil {
		return nil, errors.New("store must not be nil")
	}
	if client == nil {
		return nil, errors.New("llm client must not be nil")
	}
	maxTurns := config.DefaultMaxTurns
	var rep schema.SchemaReport
	hasSchema := false
	if len(opts) > 0 {
		if opts[0].MaxTurns > 0 {
			maxTurns = opts[0].MaxTurns
		}
		if opts[0].Schema != nil {
			rep = cloneSchemaReport(*opts[0].Schema)
			hasSchema = true
		}
	}
	if !hasSchema {
		rep = schema.ProfileStore(st)
	}
	return &Agent{
		store:    st,
		client:   client,
		schema:   rep,
		maxTurns: maxTurns,
		messages: []llm.Message{{Role: "system", Content: systemPrompt}},
	}, nil
}

// ResetHistory clears prior conversation turns while retaining the system prompt.
func (a *Agent) ResetHistory() {
	a.messages = []llm.Message{{Role: "system", Content: systemPrompt}}
}

// History returns a defensive copy of the agent's conversation messages.
func (a *Agent) History() []llm.Message {
	out := make([]llm.Message, len(a.messages))
	for i, m := range a.messages {
		cp := m
		if len(m.ToolCalls) > 0 {
			cp.ToolCalls = make([]llm.ToolCall, len(m.ToolCalls))
			copy(cp.ToolCalls, m.ToolCalls)
		}
		out[i] = cp
	}
	return out
}

// Schema returns a defensive copy of the agent's SchemaReport.
func (a *Agent) Schema() schema.SchemaReport {
	return cloneSchemaReport(a.schema)
}

func cloneSchemaReport(rep schema.SchemaReport) schema.SchemaReport {
	out := rep
	if rep.Formats != nil {
		out.Formats = make(map[string]int, len(rep.Formats))
		for k, v := range rep.Formats {
			out.Formats[k] = v
		}
	}
	if rep.TimestampLayouts != nil {
		out.TimestampLayouts = append([]string(nil), rep.TimestampLayouts...)
	}
	if rep.CanonicalFields != nil {
		out.CanonicalFields = make([]schema.FieldProfile, len(rep.CanonicalFields))
		for i, fp := range rep.CanonicalFields {
			cp := fp
			if fp.Sources != nil {
				cp.Sources = append([]string(nil), fp.Sources...)
			}
			if fp.SampleValues != nil {
				cp.SampleValues = append([]string(nil), fp.SampleValues...)
			}
			out.CanonicalFields[i] = cp
		}
	}
	if rep.DynamicFields != nil {
		out.DynamicFields = make([]schema.FieldProfile, len(rep.DynamicFields))
		for i, fp := range rep.DynamicFields {
			cp := fp
			if fp.Sources != nil {
				cp.Sources = append([]string(nil), fp.Sources...)
			}
			if fp.SampleValues != nil {
				cp.SampleValues = append([]string(nil), fp.SampleValues...)
			}
			out.DynamicFields[i] = cp
		}
	}
	return out
}

// Ask runs the multi-turn tool-calling investigation loop for a user question.
func (a *Agent) Ask(ctx context.Context, question string) (AnswerResult, error) {
	trimmed := strings.TrimSpace(question)
	if trimmed == "" {
		return AnswerResult{}, errors.New("question must not be empty")
	}

	initialLen := len(a.messages)
	rollback := func() {
		a.messages = append([]llm.Message(nil), a.messages[:initialLen]...)
	}

	a.messages = append(a.messages, llm.Message{Role: "user", Content: trimmed})

	tools := Tools()
	totalToolCalls := 0
	var trace []ToolExecution

	for turn := 1; turn <= a.maxTurns; turn++ {
		resp, err := a.client.ChatCompletion(ctx, llm.ChatRequest{
			Messages: a.messages,
			Tools:    tools,
		})
		if err != nil {
			rollback()
			return AnswerResult{
				TurnsUsed: turn - 1,
				ToolCalls: totalToolCalls,
				ToolTrace: trace,
			}, err
		}

		choice := resp.Choices[0].Message
		if strings.TrimSpace(choice.Role) == "" {
			choice.Role = "assistant"
		}
		a.messages = append(a.messages, choice)

		if len(choice.ToolCalls) == 0 {
			return AnswerResult{
				Answer:    strings.TrimSpace(choice.Content),
				TurnsUsed: turn,
				ToolCalls: totalToolCalls,
				ToolTrace: trace,
			}, nil
		}

		for _, tc := range choice.ToolCalls {
			totalToolCalls++
			out, toolErr := a.ExecuteTool(tc.Function.Name, tc.Function.Arguments)
			isErr := false
			if toolErr != nil {
				isErr = true
				errPayload, _ := json.Marshal(map[string]string{"error": toolErr.Error()})
				out = string(errPayload)
			}
			trace = append(trace, ToolExecution{
				ToolCallID: tc.ID,
				Name:       tc.Function.Name,
				Arguments:  tc.Function.Arguments,
				Output:     out,
				IsError:    isErr,
			})
			a.messages = append(a.messages, llm.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Name:       tc.Function.Name,
				Content:    out,
			})
		}
	}

	rollback()
	return AnswerResult{
		TurnsUsed: a.maxTurns,
		ToolCalls: totalToolCalls,
		ToolTrace: trace,
	}, fmt.Errorf("exceeded maximum tool-calling turns (%d) without a final answer", a.maxTurns)
}

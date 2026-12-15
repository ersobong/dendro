package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ersobong/dendro/internal/config"
	"github.com/ersobong/dendro/internal/llm"
	"github.com/ersobong/dendro/internal/schema"
	"github.com/ersobong/dendro/internal/store"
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

// AgentEventType identifies a lifecycle event emitted during Agent.Ask.
type AgentEventType string

const (
	EventLLMStart   AgentEventType = "llm_start"
	EventTokenDelta AgentEventType = "token_delta"
	EventToolStart  AgentEventType = "tool_start"
	EventToolEnd    AgentEventType = "tool_end"
	EventComplete   AgentEventType = "complete"
	EventError      AgentEventType = "error"
)

// AgentEvent describes a single lifecycle event during Agent.Ask.
type AgentEvent struct {
	Type      AgentEventType `json:"type"`
	Timestamp time.Time      `json:"timestamp"`
	Turn      int            `json:"turn,omitempty"`
	ToolName  string         `json:"tool_name,omitempty"`
	Arguments string         `json:"arguments,omitempty"`
	Duration  time.Duration  `json:"duration,omitempty"`
	IsError   bool           `json:"is_error,omitempty"`
	Message   string         `json:"message,omitempty"`
}

// AgentOptions configures an Agent instance.
type AgentOptions struct {
	MaxTurns      int
	Schema        *schema.SchemaReport
	ContextBudget *config.ContextBudget
	OnEvent       func(AgentEvent)
	Stream        bool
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
	budget   config.ContextBudget
	messages []llm.Message
	onEvent  func(AgentEvent)
	stream   bool
}

func normalizeContextBudget(b *config.ContextBudget) config.ContextBudget {
	if b == nil {
		return config.BudgetForContextWindow(config.DefaultContextWindow)
	}
	cw := b.ContextWindow
	if cw <= 0 {
		cw = config.DefaultContextWindow
	}
	def := config.BudgetForContextWindow(cw)
	out := *b
	if out.ContextWindow <= 0 {
		out.ContextWindow = def.ContextWindow
	}
	if out.ReserveOutputTokens <= 0 {
		out.ReserveOutputTokens = def.ReserveOutputTokens
	}
	if out.MaxInputBytes <= 0 {
		out.MaxInputBytes = def.MaxInputBytes
	}
	if out.SchemaBatchSize <= 0 {
		out.SchemaBatchSize = def.SchemaBatchSize
	}
	if out.SchemaSampleLines <= 0 {
		out.SchemaSampleLines = def.SchemaSampleLines
	}
	if out.SchemaSampleChars <= 0 {
		out.SchemaSampleChars = def.SchemaSampleChars
	}
	if out.QueryDefaultLimit <= 0 {
		out.QueryDefaultLimit = def.QueryDefaultLimit
	}
	if out.QueryMaxLimit <= 0 {
		out.QueryMaxLimit = def.QueryMaxLimit
	}
	if out.ContextMaxLines <= 0 {
		out.ContextMaxLines = def.ContextMaxLines
	}
	if out.ContextMaxWindowResults <= 0 {
		out.ContextMaxWindowResults = def.ContextMaxWindowResults
	}
	if out.MaxLinePreviewRunes <= 0 {
		out.MaxLinePreviewRunes = def.MaxLinePreviewRunes
	}
	return out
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
	budget := normalizeContextBudget(nil)
	var onEvent func(AgentEvent)
	stream := false
	if len(opts) > 0 {
		if opts[0].MaxTurns > 0 {
			maxTurns = opts[0].MaxTurns
		}
		if opts[0].Schema != nil {
			rep = cloneSchemaReport(*opts[0].Schema)
			hasSchema = true
		}
		if opts[0].ContextBudget != nil {
			budget = normalizeContextBudget(opts[0].ContextBudget)
		}
		onEvent = opts[0].OnEvent
		stream = opts[0].Stream
	}
	if !hasSchema {
		rep = schema.ProfileStore(st)
	}
	return &Agent{
		store:    st,
		client:   client,
		schema:   rep,
		maxTurns: maxTurns,
		budget:   budget,
		messages: []llm.Message{{Role: "system", Content: systemPrompt}},
		onEvent:  onEvent,
		stream:   stream,
	}, nil
}

func (a *Agent) emit(ev AgentEvent) {
	if a.onEvent == nil {
		return
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	a.onEvent(ev)
}

func compactArgsPreview(raw string, maxRunes int) string {
	compact := strings.Join(strings.Fields(raw), " ")
	if compact == "" || maxRunes <= 0 {
		return compact
	}
	return truncateRunes(compact, maxRunes)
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
	askStart := time.Now()
	trimmed := strings.TrimSpace(question)
	if trimmed == "" {
		err := errors.New("question must not be empty")
		a.emit(AgentEvent{
			Type:     EventError,
			Duration: time.Since(askStart),
			IsError:  true,
			Message:  err.Error(),
		})
		return AnswerResult{}, err
	}

	snapshot := a.History()
	rollback := func() {
		a.messages = snapshot
	}

	a.messages = append(a.messages, llm.Message{Role: "user", Content: trimmed})

	tools := Tools()
	toolsBytes := estimateToolsBytes(tools)
	totalToolCalls := 0
	var trace []ToolExecution

	for turn := 1; turn <= a.maxTurns; turn++ {
		var msg llm.Message
		retriedEmpty := false
		retriedOverflow := false
		for {
			a.compactHistoryForBudget(toolsBytes)
			a.emit(AgentEvent{
				Type: EventLLMStart,
				Turn: turn,
			})
			req := llm.ChatRequest{
				Messages: a.messages,
				Tools:    tools,
			}
			var resp llm.ChatResponse
			var err error
			if a.stream && a.onEvent != nil {
				resp, err = a.client.ChatCompletionStream(ctx, req, func(delta string) {
					if delta == "" {
						return
					}
					a.emit(AgentEvent{
						Type:    EventTokenDelta,
						Turn:    turn,
						Message: delta,
					})
				})
			} else {
				resp, err = a.client.ChatCompletion(ctx, req)
			}
			if err != nil {
				var ctxErr *llm.ContextLengthExceededError
				if errors.As(err, &ctxErr) && !retriedOverflow {
					retriedOverflow = true
					currentBytes := estimateInputBytes(a.messages, toolsBytes)
					a.adjustBudgetForContextOverflow(ctxErr, currentBytes)
					a.compactHistoryAggressive(toolsBytes)
					continue
				}
				rollback()
				a.emit(AgentEvent{
					Type:     EventError,
					Turn:     turn,
					Duration: time.Since(askStart),
					IsError:  true,
					Message:  err.Error(),
				})
				return AnswerResult{
					TurnsUsed: turn - 1,
					ToolCalls: totalToolCalls,
					ToolTrace: trace,
				}, err
			}
			if len(resp.Choices) == 0 {
				err := errors.New("llm returned no choices")
				rollback()
				a.emit(AgentEvent{
					Type:     EventError,
					Turn:     turn,
					Duration: time.Since(askStart),
					IsError:  true,
					Message:  err.Error(),
				})
				return AnswerResult{
					TurnsUsed: turn - 1,
					ToolCalls: totalToolCalls,
					ToolTrace: trace,
				}, err
			}

			choice := resp.Choices[0]
			msg = choice.Message
			if strings.TrimSpace(msg.Role) == "" {
				msg.Role = "assistant"
			}

			extractAndNormalizeToolCalls(&msg)

			emptyContent := strings.TrimSpace(msg.Content) == ""
			truncatedToolPayload := strings.EqualFold(choice.FinishReason, "length") && hasTruncatedToolCallPrefix(msg.Content)
			if len(msg.ToolCalls) == 0 && (emptyContent || truncatedToolPayload) {
				if !retriedEmpty {
					retriedEmpty = true
					a.compactHistoryAggressive(toolsBytes)
					continue
				}
				err := fmt.Errorf("llm returned an empty response (finish_reason=%q); run /reset or check --context-window", choice.FinishReason)
				rollback()
				a.emit(AgentEvent{
					Type:     EventError,
					Turn:     turn,
					Duration: time.Since(askStart),
					IsError:  true,
					Message:  err.Error(),
				})
				return AnswerResult{
					TurnsUsed: turn,
					ToolCalls: totalToolCalls,
					ToolTrace: trace,
				}, err
			}
			break
		}

		a.messages = append(a.messages, msg)

		if len(msg.ToolCalls) == 0 {
			a.emit(AgentEvent{
				Type:     EventComplete,
				Turn:     turn,
				Duration: time.Since(askStart),
				Message:  fmt.Sprintf("completed in %d turn(s) with %d tool call(s)", turn, totalToolCalls),
			})
			return AnswerResult{
				Answer:    strings.TrimSpace(msg.Content),
				TurnsUsed: turn,
				ToolCalls: totalToolCalls,
				ToolTrace: trace,
			}, nil
		}

		for _, tc := range msg.ToolCalls {
			if err := ctx.Err(); err != nil {
				rollback()
				a.emit(AgentEvent{
					Type:     EventError,
					Turn:     turn,
					Duration: time.Since(askStart),
					IsError:  true,
					Message:  err.Error(),
				})
				return AnswerResult{
					TurnsUsed: turn - 1,
					ToolCalls: totalToolCalls,
					ToolTrace: trace,
				}, err
			}
			totalToolCalls++
			a.emit(AgentEvent{
				Type:      EventToolStart,
				Turn:      turn,
				ToolName:  tc.Function.Name,
				Arguments: compactArgsPreview(tc.Function.Arguments, 160),
			})
			toolStart := time.Now()
			out, toolErr := a.ExecuteTool(tc.Function.Name, tc.Function.Arguments)
			isErr := false
			if toolErr != nil {
				isErr = true
				errPayload, _ := json.Marshal(map[string]string{"error": toolErr.Error()})
				out = string(errPayload)
			}
			a.emit(AgentEvent{
				Type:     EventToolEnd,
				Turn:     turn,
				ToolName: tc.Function.Name,
				Duration: time.Since(toolStart),
				IsError:  isErr,
			})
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

	err := fmt.Errorf("exceeded maximum tool-calling turns (%d) without a final answer", a.maxTurns)
	rollback()
	a.emit(AgentEvent{
		Type:     EventError,
		Turn:     a.maxTurns,
		Duration: time.Since(askStart),
		IsError:  true,
		Message:  err.Error(),
	})
	return AnswerResult{
		TurnsUsed: a.maxTurns,
		ToolCalls: totalToolCalls,
		ToolTrace: trace,
	}, err
}

func (a *Agent) adjustBudgetForContextOverflow(ctxErr *llm.ContextLengthExceededError, currentBytes int) {
	if ctxErr.ContextWindow >= config.MinContextWindow && (a.budget.ContextWindow == 0 || ctxErr.ContextWindow < a.budget.ContextWindow) {
		a.budget = config.BudgetForContextWindow(ctxErr.ContextWindow)
	}
	if currentBytes <= 0 {
		return
	}
	if ctxErr.PromptTokens > 0 && ctxErr.ContextWindow > 0 {
		targetTokens := ctxErr.ContextWindow - a.budget.ReserveOutputTokens
		if targetTokens <= 0 {
			targetTokens = (ctxErr.ContextWindow * 3) / 4
		}
		scaled := int((int64(currentBytes) * int64(targetTokens) * 9) / (int64(ctxErr.PromptTokens) * 10))
		if scaled < 1024 {
			scaled = 1024
		}
		if scaled < a.budget.MaxInputBytes {
			a.budget.MaxInputBytes = scaled
		}
	}
	if a.budget.MaxInputBytes >= currentBytes {
		tightened := (currentBytes * 3) / 4
		if tightened < 1024 {
			tightened = 1024
		}
		a.budget.MaxInputBytes = tightened
	}
}

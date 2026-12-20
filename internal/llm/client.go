package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ersobong/dendro/internal/config"
)

const (
	maxResponseBytes      = 10 << 20
	maxProbeResponseBytes = 2 << 20
)

// Message represents a chat message.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// Tool represents a tool definition.
type Tool struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

// ToolFunction represents a function tool.
type ToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolCall represents a tool call.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall represents a function call.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ChatRequest represents a chat completion request.
type ChatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Tools       []Tool    `json:"tools,omitempty"`
	Temperature *float64  `json:"temperature,omitempty"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
	Stream      bool      `json:"stream,omitempty"`
}

// Choice represents a single choice in a chat response.
type Choice struct {
	Index        int     `json:"index"`
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason"`
}

// Usage represents token usage.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ChatResponse represents a chat completion response.
type ChatResponse struct {
	ID      string   `json:"id"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   Usage    `json:"usage"`
}

// ContextLengthExceededError indicates the provider rejected a request because
// the prompt exceeded the server's active context window.
type ContextLengthExceededError struct {
	StatusCode    int
	Message       string
	PromptTokens  int
	ContextWindow int
}

// Error returns a human-readable error message including status, token counts, and provider message.
func (e *ContextLengthExceededError) Error() string {
	var parts []string
	if e.StatusCode > 0 {
		parts = append(parts, fmt.Sprintf("status %d", e.StatusCode))
	}
	if e.PromptTokens > 0 {
		parts = append(parts, fmt.Sprintf("prompt_tokens=%d", e.PromptTokens))
	}
	if e.ContextWindow > 0 {
		parts = append(parts, fmt.Sprintf("context_window=%d", e.ContextWindow))
	}
	header := "context length exceeded"
	if len(parts) > 0 {
		header += " (" + strings.Join(parts, ", ") + ")"
	}
	if msg := strings.TrimSpace(e.Message); msg != "" {
		return header + ": " + msg
	}
	return header
}

func parseContextLengthExceededError(statusCode int, body []byte) *ContextLengthExceededError {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusRequestEntityTooLarge {
		return nil
	}

	var env struct {
		Error struct {
			Code          any    `json:"code"`
			Type          string `json:"type"`
			Message       string `json:"message"`
			NPromptTokens int    `json:"n_prompt_tokens"`
			NCtx          int    `json:"n_ctx"`
		} `json:"error"`
		Type    string `json:"type"`
		Message string `json:"message"`
	}

	_ = json.Unmarshal(body, &env)

	errType := strings.TrimSpace(env.Error.Type)
	if errType == "" {
		errType = strings.TrimSpace(env.Type)
	}
	errCodeStr := ""
	if s, ok := env.Error.Code.(string); ok {
		errCodeStr = strings.TrimSpace(s)
	}
	errMsg := strings.TrimSpace(env.Error.Message)
	if errMsg == "" {
		errMsg = strings.TrimSpace(env.Message)
	}
	if errMsg == "" {
		errMsg = strings.TrimSpace(string(body))
	}

	haystack := strings.ToLower(strings.Join([]string{errType, errCodeStr, errMsg}, " "))
	signals := []string{
		"exceed_context_size_error",
		"context_length_exceeded",
		"exceeds the available context size",
		"maximum context length",
		"too many tokens",
	}
	matched := false
	for _, sig := range signals {
		if strings.Contains(haystack, sig) {
			matched = true
			break
		}
	}
	if !matched {
		return nil
	}

	return &ContextLengthExceededError{
		StatusCode:    statusCode,
		Message:       errMsg,
		PromptTokens:  env.Error.NPromptTokens,
		ContextWindow: env.Error.NCtx,
	}
}

// HTTPStatusError represents a non-2xx HTTP response from the LLM provider.
type HTTPStatusError struct {
	StatusCode int
	Body       string
}

// Error implements the error interface.
func (e *HTTPStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("status %d: %s", e.StatusCode, e.Body)
	}
	return fmt.Sprintf("status %d", e.StatusCode)
}

// ModelInfo describes a model returned by an OpenAI-compatible /models endpoint.
type ModelInfo struct {
	ID            string `json:"id"`
	ContextWindow int    `json:"context_window,omitempty"`
}

// HealthStatus represents LLM health check status.
type HealthStatus struct {
	Online                 bool     `json:"online"`
	BaseURL                string   `json:"base_url"`
	ConfiguredModel        string   `json:"configured_model"`
	Models                 []string `json:"models"`
	ConfiguredModelPresent bool     `json:"configured_model_present"`
	ContextWindow          int      `json:"context_window,omitempty"`
	ContextSource          string   `json:"context_source,omitempty"`
	Error                  string   `json:"error,omitempty"`
}

// Client is an LLM client.
type Client struct {
	cfg        config.Config
	httpClient *http.Client
}

// NewClient creates a new LLM client.
func NewClient(cfg config.Config) *Client {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	baseURL = strings.TrimRight(baseURL, "/")
	if baseURL == "" {
		baseURL = config.DefaultBaseURL
	}
	cfg.BaseURL = baseURL

	if strings.TrimSpace(cfg.Model) == "" {
		cfg.Model = config.DefaultModel
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = config.DefaultTimeout
	}

	return &Client{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: timeout},
	}
}

// modelEntry represents a model entry from provider.
type modelEntry struct {
	ID            string `json:"id"`
	MaxModelLen   int    `json:"max_model_len"`
	ContextLength int    `json:"context_length"`
	ContextWindow int    `json:"context_window"`
	NCtx          int    `json:"n_ctx"`
	Meta          struct {
		NCtxTrain int `json:"n_ctx_train"`
	} `json:"meta"`
}

func modelContextWindow(d modelEntry) int {
	for _, v := range []int{d.MaxModelLen, d.ContextLength, d.ContextWindow, d.NCtx, d.Meta.NCtxTrain} {
		if v >= config.MinContextWindow {
			return v
		}
	}
	return 0
}

func (c *Client) fetchModels(ctx context.Context) ([]modelEntry, error) {
	modelsURL := fmt.Sprintf("%s/models", c.cfg.BaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, err
	}
	if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxResponseBytes {
		return nil, errors.New("response body exceeds 10 MiB limit")
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "..."
		}
		return nil, &HTTPStatusError{
			StatusCode: resp.StatusCode,
			Body:       snippet,
		}
	}

	var m struct {
		Data []modelEntry `json:"data"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return m.Data, nil
}

// ListModels queries the OpenAI-compatible /models endpoint and returns discovered models.
func (c *Client) ListModels(ctx context.Context) ([]ModelInfo, error) {
	entries, err := c.fetchModels(ctx)
	if err != nil {
		return nil, fmt.Errorf("list models failed: %w", err)
	}
	models := make([]ModelInfo, 0, len(entries))
	seen := make(map[string]int, len(entries))
	for _, d := range entries {
		id := strings.TrimSpace(d.ID)
		if id == "" {
			continue
		}
		cw := modelContextWindow(d)
		if idx, ok := seen[id]; ok {
			if models[idx].ContextWindow == 0 && cw > 0 {
				models[idx].ContextWindow = cw
			}
			continue
		}
		seen[id] = len(models)
		models = append(models, ModelInfo{
			ID:            id,
			ContextWindow: cw,
		})
	}
	return models, nil
}

// CheckHealth performs a health check against the LLM provider.
func (c *Client) CheckHealth(ctx context.Context) (HealthStatus, error) {
	status := HealthStatus{BaseURL: c.cfg.BaseURL, ConfiguredModel: c.cfg.Model, Models: []string{}}
	entries, err := c.fetchModels(ctx)
	if err != nil {
		status.Online = false
		status.Error = err.Error()
		var statusErr *HTTPStatusError
		if errors.As(err, &statusErr) {
			return status, fmt.Errorf("health check failed: %w", err)
		}
		return status, err
	}

	for _, d := range entries {
		status.Models = append(status.Models, d.ID)
		if d.ID == c.cfg.Model {
			status.ConfiguredModelPresent = true
			if cw := modelContextWindow(d); cw >= config.MinContextWindow {
				status.ContextWindow = cw
				status.ContextSource = "provider_detected"
			}
		}
	}
	if status.ContextWindow == 0 && len(entries) == 1 {
		if cw := modelContextWindow(entries[0]); cw >= config.MinContextWindow {
			status.ContextWindow = cw
			status.ContextSource = "provider_detected"
		}
	}
	status.Online = true
	return status, nil
}

func (c *Client) originURL() string {
	u, err := url.Parse(c.cfg.BaseURL)
	if err == nil && u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return strings.TrimSuffix(strings.TrimRight(c.cfg.BaseURL, "/"), "/v1")
}

func (c *Client) probeLlamaCppProps(ctx context.Context, origin string) int {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/props", nil)
	if err != nil {
		return 0
	}
	if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeResponseBytes))
	if err != nil {
		return 0
	}
	var props struct {
		DefaultGenerationSettings struct {
			NCtx int `json:"n_ctx"`
		} `json:"default_generation_settings"`
		NCtx int `json:"n_ctx"`
	}
	if err := json.Unmarshal(body, &props); err != nil {
		return 0
	}
	if props.DefaultGenerationSettings.NCtx >= config.MinContextWindow {
		return props.DefaultGenerationSettings.NCtx
	}
	if props.NCtx >= config.MinContextWindow {
		return props.NCtx
	}
	return 0
}

func parseAnyInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > float64(math.MaxInt) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
	}
	return 0, false
}

func (c *Client) probeOllamaShow(ctx context.Context, origin string) int {
	payload, err := json.Marshal(struct {
		Model string `json:"model"`
	}{Model: c.cfg.Model})
	if err != nil {
		return 0
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/show", bytes.NewReader(payload))
	if err != nil {
		return 0
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeResponseBytes))
	if err != nil {
		return 0
	}
	var show struct {
		Parameters string         `json:"parameters"`
		ModelInfo  map[string]any `json:"model_info"`
	}
	if err := json.Unmarshal(body, &show); err != nil {
		return 0
	}

	for _, line := range strings.Split(show.Parameters, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "num_ctx" {
			if n, err := strconv.Atoi(fields[1]); err == nil && n >= config.MinContextWindow {
				return n
			}
		}
	}

	if len(show.ModelInfo) > 0 {
		keys := make([]string, 0, len(show.ModelInfo))
		for k := range show.ModelInfo {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k == "context_length" || strings.HasSuffix(k, ".context_length") {
				if n, ok := parseAnyInt(show.ModelInfo[k]); ok && n >= config.MinContextWindow {
					return n
				}
			}
		}
	}
	return 0
}

// DetectContextWindow determines the effective context window size in tokens.
// Manual configuration takes precedence over provider auto-detection and model heuristics.
func (c *Client) DetectContextWindow(ctx context.Context) (tokens int, source string) {
	if c.cfg.ContextWindow > 0 {
		src := c.cfg.ContextWindowSource
		if src == "" {
			src = "manual"
		}
		return c.cfg.ContextWindow, src
	}

	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	origin := c.originURL()
	if status, err := c.CheckHealth(probeCtx); err == nil && status.ContextWindow >= config.MinContextWindow {
		if propsCtx := c.probeLlamaCppProps(probeCtx, origin); propsCtx >= config.MinContextWindow && propsCtx < status.ContextWindow {
			return propsCtx, "provider_detected"
		}
		return status.ContextWindow, "provider_detected"
	}

	if n := c.probeLlamaCppProps(probeCtx, origin); n >= config.MinContextWindow {
		return n, "provider_detected"
	}
	if n := c.probeOllamaShow(probeCtx, origin); n >= config.MinContextWindow {
		return n, "provider_detected"
	}

	return config.DefaultContextWindowForModel(c.cfg.Model)
}

func (c *Client) doChatRequest(ctx context.Context, req ChatRequest, accept string) (*http.Response, error) {
	if len(req.Messages) == 0 {
		return nil, errors.New("no messages provided")
	}
	if strings.TrimSpace(req.Model) == "" {
		if c.cfg.Model != "" {
			req.Model = c.cfg.Model
		} else {
			req.Model = config.DefaultModel
		}
	}

	bodyBytes, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	chatURL := fmt.Sprintf("%s/chat/completions", c.cfg.BaseURL)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, chatURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if accept != "" {
		httpReq.Header.Set("Accept", accept)
	}
	if c.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}

	httpResp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		body, readErr := io.ReadAll(io.LimitReader(httpResp.Body, maxResponseBytes+1))
		httpResp.Body.Close()
		if readErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, readErr
		}
		if len(body) > maxResponseBytes {
			return nil, errors.New("response body exceeds 10 MiB limit")
		}
		if ctxErr := parseContextLengthExceededError(httpResp.StatusCode, body); ctxErr != nil {
			return nil, ctxErr
		}
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "..."
		}
		return nil, fmt.Errorf("chat completion failed status %d: %s", httpResp.StatusCode, snippet)
	}
	return httpResp, nil
}

func decodeJSONChatResponse(r io.Reader) (ChatResponse, error) {
	return decodeJSONChatResponseLimit(r, maxResponseBytes)
}

func decodeJSONChatResponseLimit(r io.Reader, limit int64) (ChatResponse, error) {
	var respChat ChatResponse
	if limit < 0 {
		limit = 0
	}
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return respChat, err
	}
	if int64(len(body)) > limit {
		return respChat, errors.New("response body exceeds 10 MiB limit")
	}
	if err := json.Unmarshal(body, &respChat); err != nil {
		return respChat, err
	}
	if len(respChat.Choices) == 0 {
		return respChat, errors.New("empty choices in chat response")
	}
	return respChat, nil
}

// ChatCompletion performs a chat completion request.
func (c *Client) ChatCompletion(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	httpResp, err := c.doChatRequest(ctx, req, "")
	if err != nil {
		return ChatResponse{}, err
	}
	defer httpResp.Body.Close()
	return decodeJSONChatResponse(httpResp.Body)
}

type sseToolCallDelta struct {
	Index    *int   `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type sseDelta struct {
	Role      string             `json:"role"`
	Content   string             `json:"content"`
	ToolCalls []sseToolCallDelta `json:"tool_calls"`
}

type sseChoice struct {
	Index        int      `json:"index"`
	Delta        sseDelta `json:"delta"`
	FinishReason *string  `json:"finish_reason"`
}

type sseChunk struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Choices []sseChoice     `json:"choices"`
	Usage   *Usage          `json:"usage"`
	Error   json.RawMessage `json:"error"`
}

func parseSSEChunkError(raw json.RawMessage, fullPayload []byte) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if ctxErr := parseContextLengthExceededError(http.StatusBadRequest, fullPayload); ctxErr != nil {
		return ctxErr
	}
	msgText := trimmed
	var obj struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil && strings.TrimSpace(obj.Message) != "" {
		msgText = strings.TrimSpace(obj.Message)
	} else {
		var msg string
		if err := json.Unmarshal(raw, &msg); err == nil && strings.TrimSpace(msg) != "" {
			msgText = strings.TrimSpace(msg)
		}
	}
	if synthetic, err := json.Marshal(struct {
		Message string `json:"message"`
	}{Message: msgText}); err == nil {
		if ctxErr := parseContextLengthExceededError(http.StatusBadRequest, synthetic); ctxErr != nil {
			return ctxErr
		}
	}
	return fmt.Errorf("stream error: %s", msgText)
}

// ChatCompletionStream performs a streaming chat completion request using OpenAI-compatible SSE,
// invoking onDelta as content deltas arrive and returning the assembled ChatResponse.
// If the server returns a non-SSE JSON ChatResponse, it decodes it gracefully as a fallback.
func (c *Client) ChatCompletionStream(ctx context.Context, req ChatRequest, onDelta func(contentDelta string)) (ChatResponse, error) {
	req.Stream = true
	httpResp, err := c.doChatRequest(ctx, req, "text/event-stream, application/json")
	if err != nil {
		return ChatResponse{}, err
	}
	defer httpResp.Body.Close()

	contentType := strings.ToLower(strings.TrimSpace(httpResp.Header.Get("Content-Type")))
	if strings.Contains(contentType, "application/json") {
		respChat, err := decodeJSONChatResponse(httpResp.Body)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ChatResponse{}, ctxErr
			}
			return ChatResponse{}, err
		}
		if onDelta != nil && respChat.Choices[0].Message.Content != "" {
			onDelta(respChat.Choices[0].Message.Content)
		}
		return respChat, nil
	}

	reader := bufio.NewReader(io.LimitReader(httpResp.Body, maxResponseBytes+1))
	totalBytes := 0
	if !strings.Contains(contentType, "text/event-stream") {
		for {
			b, readErr := reader.ReadByte()
			if readErr != nil {
				if errors.Is(readErr, io.EOF) {
					return ChatResponse{}, errors.New("empty choices in chat response")
				}
				if ctxErr := ctx.Err(); ctxErr != nil {
					return ChatResponse{}, ctxErr
				}
				return ChatResponse{}, readErr
			}
			totalBytes++
			if totalBytes > maxResponseBytes {
				return ChatResponse{}, errors.New("response body exceeds 10 MiB limit")
			}
			if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
				continue
			}
			_ = reader.UnreadByte()
			totalBytes--
			if b == '{' {
				remaining := int64(maxResponseBytes - totalBytes)
				respChat, err := decodeJSONChatResponseLimit(reader, remaining)
				if err != nil {
					if ctxErr := ctx.Err(); ctxErr != nil {
						return ChatResponse{}, ctxErr
					}
					return ChatResponse{}, err
				}
				if onDelta != nil && respChat.Choices[0].Message.Content != "" {
					onDelta(respChat.Choices[0].Message.Content)
				}
				return respChat, nil
			}
			break
		}
	}

	var (
		respChat       ChatResponse
		role           string
		contentBuf     strings.Builder
		finishReason   string
		seenChoice     bool
		toolCallsByIdx = make(map[int]*ToolCall)
		toolArgBufs    = make(map[int]*strings.Builder)
	)

	for {
		line, readErr := reader.ReadString('\n')
		totalBytes += len(line)
		if totalBytes > maxResponseBytes {
			return respChat, errors.New("response body exceeds 10 MiB limit")
		}

		trimmedLine := strings.TrimRight(line, "\r\n")
		if trimmedLine != "" && !strings.HasPrefix(trimmedLine, ":") && strings.HasPrefix(trimmedLine, "data:") {
			payload := strings.TrimPrefix(trimmedLine, "data:")
			payload = strings.TrimPrefix(payload, " ")
			if strings.TrimSpace(payload) == "[DONE]" {
				break
			}
			if strings.TrimSpace(payload) != "" {
				var chunk sseChunk
				if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
					return respChat, fmt.Errorf("invalid SSE chunk: %w", err)
				}
				if streamErr := parseSSEChunkError(chunk.Error, []byte(payload)); streamErr != nil {
					return respChat, streamErr
				}
				if chunk.ID != "" {
					respChat.ID = chunk.ID
				}
				if chunk.Model != "" {
					respChat.Model = chunk.Model
				}
				if chunk.Usage != nil {
					respChat.Usage = *chunk.Usage
				}
				for _, ch := range chunk.Choices {
					if ch.Index != 0 {
						continue
					}
					seenChoice = true
					if ch.Delta.Role != "" {
						role = ch.Delta.Role
					}
					if ch.Delta.Content != "" {
						contentBuf.WriteString(ch.Delta.Content)
						if onDelta != nil {
							onDelta(ch.Delta.Content)
						}
					}
					if ch.FinishReason != nil && *ch.FinishReason != "" {
						finishReason = *ch.FinishReason
					}
					for i, tcd := range ch.Delta.ToolCalls {
						idx := i
						if tcd.Index != nil {
							idx = *tcd.Index
						}
						if idx < 0 {
							return respChat, fmt.Errorf("invalid SSE tool_call index: %d", idx)
						}
						tc, ok := toolCallsByIdx[idx]
						if !ok {
							tc = &ToolCall{}
							toolCallsByIdx[idx] = tc
							toolArgBufs[idx] = &strings.Builder{}
						}
						if tcd.ID != "" {
							tc.ID = tcd.ID
						}
						if tcd.Type != "" {
							tc.Type = tcd.Type
						}
						if tcd.Function.Name != "" {
							tc.Function.Name += tcd.Function.Name
						}
						if tcd.Function.Arguments != "" {
							toolArgBufs[idx].WriteString(tcd.Function.Arguments)
						}
					}
				}
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return respChat, ctxErr
			}
			return respChat, readErr
		}
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return respChat, ctxErr
	}
	if !seenChoice {
		return respChat, errors.New("empty choices in chat response")
	}
	if role == "" {
		role = "assistant"
	}

	var toolCalls []ToolCall
	if len(toolCallsByIdx) > 0 {
		indices := make([]int, 0, len(toolCallsByIdx))
		for idx := range toolCallsByIdx {
			indices = append(indices, idx)
		}
		sort.Ints(indices)
		toolCalls = make([]ToolCall, 0, len(indices))
		for _, idx := range indices {
			tc := *toolCallsByIdx[idx]
			if tc.Type == "" {
				tc.Type = "function"
			}
			tc.Function.Arguments = toolArgBufs[idx].String()
			toolCalls = append(toolCalls, tc)
		}
	}

	respChat.Choices = []Choice{{
		Index: 0,
		Message: Message{
			Role:      role,
			Content:   contentBuf.String(),
			ToolCalls: toolCalls,
		},
		FinishReason: finishReason,
	}}
	return respChat, nil
}

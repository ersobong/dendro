package llm

import (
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

// CheckHealth performs a health check against the LLM provider.
func (c *Client) CheckHealth(ctx context.Context) (HealthStatus, error) {
	status := HealthStatus{BaseURL: c.cfg.BaseURL, ConfiguredModel: c.cfg.Model, Models: []string{}}
	modelsURL := fmt.Sprintf("%s/models", c.cfg.BaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		status.Online = false
		status.Error = err.Error()
		return status, err
	}
	if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		status.Online = false
		status.Error = err.Error()
		return status, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		status.Online = false
		status.Error = err.Error()
		return status, err
	}
	if len(body) > maxResponseBytes {
		status.Online = false
		status.Error = "response body exceeds 10 MiB limit"
		return status, errors.New(status.Error)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "..."
		}
		status.Online = false
		status.Error = fmt.Sprintf("status %d: %s", resp.StatusCode, snippet)
		return status, fmt.Errorf("health check failed: %s", status.Error)
	}

	var m struct {
		Data []modelEntry `json:"data"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		status.Online = false
		status.Error = err.Error()
		return status, err
	}
	for _, d := range m.Data {
		status.Models = append(status.Models, d.ID)
		if d.ID == c.cfg.Model {
			status.ConfiguredModelPresent = true
			if cw := modelContextWindow(d); cw >= config.MinContextWindow {
				status.ContextWindow = cw
				status.ContextSource = "provider_detected"
			}
		}
	}
	if status.ContextWindow == 0 && len(m.Data) == 1 {
		if cw := modelContextWindow(m.Data[0]); cw >= config.MinContextWindow {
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

// ChatCompletion performs a chat completion request.
func (c *Client) ChatCompletion(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	var respChat ChatResponse
	if len(req.Messages) == 0 {
		return respChat, errors.New("no messages provided")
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
		return respChat, err
	}
	chatURL := fmt.Sprintf("%s/chat/completions", c.cfg.BaseURL)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, chatURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return respChat, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}

	httpResp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return respChat, err
	}
	defer httpResp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(httpResp.Body, maxResponseBytes+1))
	if err != nil {
		return respChat, err
	}
	if len(body) > maxResponseBytes {
		return respChat, errors.New("response body exceeds 10 MiB limit")
	}

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		if ctxErr := parseContextLengthExceededError(httpResp.StatusCode, body); ctxErr != nil {
			return respChat, ctxErr
		}
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "..."
		}
		return respChat, fmt.Errorf("chat completion failed status %d: %s", httpResp.StatusCode, snippet)
	}

	if err := json.Unmarshal(body, &respChat); err != nil {
		return respChat, err
	}
	if len(respChat.Choices) == 0 {
		return respChat, errors.New("empty choices in chat response")
	}
	return respChat, nil
}

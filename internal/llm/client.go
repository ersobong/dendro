package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"dendro/internal/config"
)

const maxResponseBytes = 10 << 20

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

// HealthStatus represents LLM health check status.
type HealthStatus struct {
	Online                 bool     `json:"online"`
	BaseURL                string   `json:"base_url"`
	ConfiguredModel        string   `json:"configured_model"`
	Models                 []string `json:"models"`
	ConfiguredModelPresent bool     `json:"configured_model_present"`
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

// CheckHealth performs a health check against the LLM provider.
func (c *Client) CheckHealth(ctx context.Context) (HealthStatus, error) {
	status := HealthStatus{BaseURL: c.cfg.BaseURL, ConfiguredModel: c.cfg.Model, Models: []string{}}
	url := fmt.Sprintf("%s/models", c.cfg.BaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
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
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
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
		}
	}
	status.Online = true
	return status, nil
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
	url := fmt.Sprintf("%s/chat/completions", c.cfg.BaseURL)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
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

package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dendro/internal/config"
)

// helper to create a client with given baseURL and config
func newTestClient(baseURL string, cfg config.Config) *Client {
	cfg.BaseURL = baseURL
	return NewClient(cfg)
}

// TestCheckHealth covers various health check scenarios.
func TestCheckHealth(t *testing.T) {
	// 1. Online server with models list
	t.Run("online", func(t *testing.T) {
		// handler returns models list
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/models" {
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			if auth := r.Header.Get("Authorization"); auth != "Bearer test-key" {
				t.Fatalf("unexpected auth header %s", auth)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"m1"},{"id":"m2"}]}`)
		})
		srv := httptest.NewServer(handler)
		defer srv.Close()

		cfg := config.Config{APIKey: "test-key", Model: "m2"}
		client := newTestClient(srv.URL, cfg)
		status, err := client.CheckHealth(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !status.Online {
			t.Fatalf("expected online true, got false")
		}
		if !status.ConfiguredModelPresent {
			t.Fatalf("expected ConfiguredModelPresent true, got false")
		}
		// test missing model
		cfg.Model = "missing"
		client = newTestClient(srv.URL, cfg)
		status, err = client.CheckHealth(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status.ConfiguredModelPresent {
			t.Fatalf("expected ConfiguredModelPresent false, got true")
		}
	})

	// 2. Non-200 HTTP response
	t.Run("non-200", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, "service unavailable")
		})
		srv := httptest.NewServer(handler)
		defer srv.Close()

		cfg := config.Config{APIKey: "test-key"}
		client := newTestClient(srv.URL, cfg)
		status, err := client.CheckHealth(context.Background())
		if status.Online {
			t.Fatalf("expected online false, got true")
		}
		if status.Error == "" {
			t.Fatalf("expected non-empty error message")
		}
		if err == nil {
			t.Fatalf("expected error, got nil")
		}
	})

	// 3. Unreachable server
	t.Run("unreachable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		srv.Close() // close before request

		cfg := config.Config{APIKey: "test-key"}
		client := newTestClient(srv.URL, cfg)
		status, err := client.CheckHealth(context.Background())
		if status.Online {
			t.Fatalf("expected online false, got true")
		}
		if status.Error == "" {
			t.Fatalf("expected non-empty error message")
		}
		if err == nil {
			t.Fatalf("expected error, got nil")
		}
	})
}

// TestChatCompletion covers various chat completion scenarios.
func TestChatCompletion(t *testing.T) {
	// 1. Standard reply
	t.Run("standard", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			if auth := r.Header.Get("Authorization"); auth != "Bearer test-key" {
				t.Fatalf("unexpected auth header %s", auth)
			}
			if ct := r.Header.Get("Content-Type"); ct != "application/json" {
				t.Fatalf("unexpected content type %s", ct)
			}
			// read body to check model fallback
			var req ChatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("failed to decode request: %v", err)
			}
			if req.Model != config.DefaultModel {
				t.Fatalf("expected model %s, got %s", config.DefaultModel, req.Model)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"chat1","model":"`+config.DefaultModel+`","choices":[{"index":0,"message":{"role":"assistant","content":"Hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`)
		})
		srv := httptest.NewServer(handler)
		defer srv.Close()

		cfg := config.Config{APIKey: "test-key", Model: ""}
		client := newTestClient(srv.URL, cfg)
		req := ChatRequest{Messages: []Message{{Role: "user", Content: "Hi"}}}
		resp, err := client.ChatCompletion(context.Background(), req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.ID != "chat1" {
			t.Fatalf("unexpected id: %s", resp.ID)
		}
		if len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "Hello" {
			t.Fatalf("unexpected content: %+v", resp.Choices)
		}
		if resp.Usage.TotalTokens != 7 {
			t.Fatalf("unexpected total tokens: %d", resp.Usage.TotalTokens)
		}
	})

	// 2. Tool-calling request
	t.Run("tool_call", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req ChatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("failed to decode request: %v", err)
			}
			if len(req.Tools) == 0 {
				t.Fatalf("expected tools in request")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"chat2","model":"`+config.DefaultModel+`","choices":[{"index":0,"message":{"role":"assistant","content":"","tool_calls":[{"id":"t1","type":"function","function":{"name":"foo","arguments":"{\"bar\":\"baz\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}`)
		})
		srv := httptest.NewServer(handler)
		defer srv.Close()

		cfg := config.Config{APIKey: "test-key", Model: ""}
		client := newTestClient(srv.URL, cfg)
		tool := Tool{Type: "function", Function: ToolFunction{Name: "foo", Description: "desc", Parameters: map[string]any{}}}
		req := ChatRequest{Messages: []Message{{Role: "user", Content: "Do something"}}, Tools: []Tool{tool}}
		resp, err := client.ChatCompletion(context.Background(), req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(resp.Choices) == 0 {
			t.Fatalf("expected at least one choice")
		}
		msg := resp.Choices[0].Message
		if len(msg.ToolCalls) == 0 {
			t.Fatalf("expected tool calls in message")
		}
		tc := msg.ToolCalls[0]
		if tc.Function.Name != "foo" {
			t.Fatalf("expected function name foo, got %s", tc.Function.Name)
		}
		if !strings.Contains(tc.Function.Arguments, "bar") {
			t.Fatalf("expected arguments contain bar, got %s", tc.Function.Arguments)
		}
	})

	// 3. Empty Messages error
	t.Run("empty_messages", func(t *testing.T) {
		cfg := config.Config{APIKey: "test-key", Model: ""}
		client := newTestClient("http://example.com", cfg)
		_, err := client.ChatCompletion(context.Background(), ChatRequest{})
		if err == nil || !strings.Contains(err.Error(), "no messages provided") {
			t.Fatalf("expected no messages error, got %v", err)
		}
	})

	// 4. HTTP 500 error
	t.Run("http_500", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, "internal error")
		})
		srv := httptest.NewServer(handler)
		defer srv.Close()

		cfg := config.Config{APIKey: "test-key", Model: ""}
		client := newTestClient(srv.URL, cfg)
		_, err := client.ChatCompletion(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "Hi"}}})
		if err == nil {
			t.Fatalf("expected error, got nil")
		}
	})

	// 5. Context timeout / cancellation
	t.Run("context_timeout", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// delay longer than context deadline
			time.Sleep(200 * time.Millisecond)
			fmt.Fprint(w, `{"id":"chat3","model":"`+config.DefaultModel+`","choices":[{"index":0,"message":{"role":"assistant","content":"Delayed"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`)
		})
		srv := httptest.NewServer(handler)
		defer srv.Close()

		cfg := config.Config{APIKey: "test-key", Model: ""}
		client := newTestClient(srv.URL, cfg)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := client.ChatCompletion(ctx, ChatRequest{Messages: []Message{{Role: "user", Content: "Hi"}}})
		if err == nil {
			t.Fatalf("expected context deadline exceeded error, got nil")
		}
		if !strings.Contains(err.Error(), "context deadline exceeded") {
			t.Fatalf("expected deadline error, got %v", err)
		}
	})
}

func TestClientEdgeCases(t *testing.T) {
	t.Run("empty_choices", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"c1","model":"m","choices":[]}`)
		}))
		defer srv.Close()
		client := NewClient(config.Config{BaseURL: srv.URL, Model: "m"})
		_, err := client.ChatCompletion(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}})
		if err == nil || !strings.Contains(err.Error(), "empty choices") {
			t.Fatalf("expected empty choices error, got %v", err)
		}
	})

	t.Run("check_health_invalid_json_and_default_model", func(t *testing.T) {
		badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{not-json`)
		}))
		defer badSrv.Close()
		badClient := NewClient(config.Config{BaseURL: badSrv.URL})
		status, err := badClient.CheckHealth(context.Background())
		if err == nil || status.Online || status.ConfiguredModel != config.DefaultModel {
			t.Fatalf("expected error, offline status, and default model, got status=%+v err=%v", status, err)
		}

		okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"data":[{"id":%q}]}`, config.DefaultModel)
		}))
		defer okSrv.Close()
		okClient := NewClient(config.Config{BaseURL: okSrv.URL})
		status2, err2 := okClient.CheckHealth(context.Background())
		if err2 != nil || !status2.Online || !status2.ConfiguredModelPresent || status2.ConfiguredModel != config.DefaultModel {
			t.Fatalf("expected default model health success, got status=%+v err=%v", status2, err2)
		}
	})
}

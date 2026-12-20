package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ersobong/dendro/internal/config"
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
		var statusErr *HTTPStatusError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("expected HTTPStatusError 503, got %v", err)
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

	// 6. llama.cpp exceed_context_size_error (HTTP 400)
	t.Run("exceed_context_size_error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":400,"message":"request (10334 tokens) exceeds the available context size (8192 tokens), try increasing it","type":"exceed_context_size_error","n_prompt_tokens":10334,"n_ctx":8192}}`)
		}))
		defer srv.Close()

		client := newTestClient(srv.URL, config.Config{APIKey: "test-key", Model: "granite4.2:8b"})
		_, err := client.ChatCompletion(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "Hi"}}})
		var ctxErr *ContextLengthExceededError
		if !errors.As(err, &ctxErr) {
			t.Fatalf("expected *ContextLengthExceededError, got %T: %v", err, err)
		}
		if ctxErr.StatusCode != http.StatusBadRequest || ctxErr.PromptTokens != 10334 || ctxErr.ContextWindow != 8192 {
			t.Fatalf("unexpected ContextLengthExceededError fields: %+v", ctxErr)
		}
		if !strings.Contains(ctxErr.Error(), "10334") || !strings.Contains(ctxErr.Error(), "8192") {
			t.Fatalf("expected error string to contain token counts, got %q", ctxErr.Error())
		}
	})

	// 7. OpenAI-style context_length_exceeded (HTTP 400)
	t.Run("openai_context_length_exceeded", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"This model's maximum context length is 8192 tokens. However, your messages resulted in 10334 tokens.","type":"invalid_request_error","param":"messages","code":"context_length_exceeded"}}`)
		}))
		defer srv.Close()

		client := newTestClient(srv.URL, config.Config{APIKey: "test-key", Model: "gpt-4o"})
		_, err := client.ChatCompletion(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "Hi"}}})
		var ctxErr *ContextLengthExceededError
		if !errors.As(err, &ctxErr) {
			t.Fatalf("expected *ContextLengthExceededError, got %T: %v", err, err)
		}
		if ctxErr.StatusCode != http.StatusBadRequest || !strings.Contains(ctxErr.Error(), "maximum context length") {
			t.Fatalf("unexpected ContextLengthExceededError: %+v", ctxErr)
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
func TestDetectContextWindow(t *testing.T) {
	t.Run("manual_override_precedence", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Fatalf("unexpected server request %s %s when manual context window is set", r.Method, r.URL.Path)
		}))
		defer srv.Close()

		c := NewClient(config.Config{
			BaseURL:             srv.URL + "/v1",
			Model:               "granite4.2:8b",
			ContextWindow:       16384,
			ContextWindowSource: "flag",
		})
		tokens, src := c.DetectContextWindow(context.Background())
		if tokens != 16384 || src != "flag" {
			t.Fatalf("expected (16384, flag), got (%d, %q)", tokens, src)
		}

		c2 := NewClient(config.Config{
			BaseURL:       srv.URL + "/v1",
			Model:         "granite4.2:8b",
			ContextWindow: 12288,
		})
		tokens2, src2 := c2.DetectContextWindow(context.Background())
		if tokens2 != 12288 || src2 != "manual" {
			t.Fatalf("expected (12288, manual), got (%d, %q)", tokens2, src2)
		}
	})

	t.Run("models_endpoint_metadata", func(t *testing.T) {
		cases := []struct {
			name    string
			model   string
			payload string
			want    int
		}{
			{
				name:    "max_model_len",
				model:   "vllm-model",
				payload: `{"data":[{"id":"vllm-model","max_model_len":32768}]}`,
				want:    32768,
			},
			{
				name:    "context_length",
				model:   "ctx-model",
				payload: `{"data":[{"id":"other","context_length":4096},{"id":"ctx-model","context_length":16384}]}`,
				want:    16384,
			},
			{
				name:    "n_ctx",
				model:   "granite4.2:8b",
				payload: `{"data":[{"id":"granite4.2:8b","n_ctx":8192}]}`,
				want:    8192,
			},
			{
				name:    "meta_n_ctx_train",
				model:   "llama-model",
				payload: `{"data":[{"id":"llama-model","meta":{"n_ctx_train":131072}}]}`,
				want:    131072,
			},
			{
				name:    "single_model_fuzzy_id",
				model:   "granite4.2:8b",
				payload: `{"data":[{"id":"granite4.2:8b-q4_K_M","n_ctx":8192}]}`,
				want:    8192,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/v1/models":
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, tc.payload)
					case "/props":
						http.NotFound(w, r)
					default:
						t.Fatalf("unexpected path %s", r.URL.Path)
					}
				}))
				defer srv.Close()

				c := NewClient(config.Config{BaseURL: srv.URL + "/v1", Model: tc.model})
				status, err := c.CheckHealth(context.Background())
				if err != nil {
					t.Fatalf("CheckHealth returned error: %v", err)
				}
				if status.ContextWindow != tc.want || status.ContextSource != "provider_detected" {
					t.Fatalf("CheckHealth expected (%d, provider_detected), got (%d, %q)", tc.want, status.ContextWindow, status.ContextSource)
				}

				tokens, src := c.DetectContextWindow(context.Background())
				if tokens != tc.want || src != "provider_detected" {
					t.Fatalf("DetectContextWindow expected (%d, provider_detected), got (%d, %q)", tc.want, tokens, src)
				}
			})
		}
	})

	t.Run("props_overrides_larger_n_ctx_train", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/models":
				fmt.Fprint(w, `{"data":[{"id":"llama-model","meta":{"n_ctx_train":131072}}]}`)
			case "/props":
				fmt.Fprint(w, `{"default_generation_settings":{"n_ctx":8192}}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClient(config.Config{BaseURL: srv.URL + "/v1", Model: "llama-model"})
		tokens, src := c.DetectContextWindow(context.Background())
		if tokens != 8192 || src != "provider_detected" {
			t.Fatalf("expected active runtime n_ctx (8192, provider_detected), got (%d, %q)", tokens, src)
		}
	})

	t.Run("fallback_to_props", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			props string
			want  int
		}{
			{
				name:  "default_generation_settings_n_ctx",
				props: `{"default_generation_settings":{"n_ctx":8192}}`,
				want:  8192,
			},
			{
				name:  "top_level_n_ctx",
				props: `{"n_ctx":16384}`,
				want:  16384,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch r.URL.Path {
					case "/v1/models":
						fmt.Fprint(w, `{"data":[{"id":"granite4.2:8b"}]}`)
					case "/props":
						fmt.Fprint(w, tc.props)
					default:
						http.NotFound(w, r)
					}
				}))
				defer srv.Close()

				c := NewClient(config.Config{BaseURL: srv.URL + "/v1", Model: "granite4.2:8b"})
				tokens, src := c.DetectContextWindow(context.Background())
				if tokens != tc.want || src != "provider_detected" {
					t.Fatalf("expected (%d, provider_detected), got (%d, %q)", tc.want, tokens, src)
				}
			})
		}
	})

	t.Run("fallback_to_ollama_show", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
			want int
		}{
			{
				name: "parameters_num_ctx_precedence",
				body: `{"parameters":"temperature 0.2\nnum_ctx 8192\n","model_info":{"granite.context_length":131072}}`,
				want: 8192,
			},
			{
				name: "model_info_context_length",
				body: `{"parameters":"temperature 0.2","model_info":{"granite.context_length":32768}}`,
				want: 32768,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/v1/models":
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, `{"data":[{"id":"granite4.2:8b"}]}`)
					case "/props":
						http.NotFound(w, r)
					case "/api/show":
						if r.Method != http.MethodPost {
							t.Fatalf("expected POST /api/show, got %s", r.Method)
						}
						var req struct {
							Model string `json:"model"`
						}
						if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
							t.Fatalf("decode /api/show request: %v", err)
						}
						if req.Model != "granite4.2:8b" {
							t.Fatalf("expected model granite4.2:8b, got %q", req.Model)
						}
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, tc.body)
					default:
						http.NotFound(w, r)
					}
				}))
				defer srv.Close()

				c := NewClient(config.Config{BaseURL: srv.URL + "/v1", Model: "granite4.2:8b"})
				tokens, src := c.DetectContextWindow(context.Background())
				if tokens != tc.want || src != "provider_detected" {
					t.Fatalf("expected (%d, provider_detected), got (%d, %q)", tc.want, tokens, src)
				}
			})
		}
	})

	t.Run("offline_or_no_metadata_fallback", func(t *testing.T) {
		closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		closedSrv.Close()

		cSmall := NewClient(config.Config{BaseURL: closedSrv.URL + "/v1", Model: "granite4.2:8b"})
		tokens, src := cSmall.DetectContextWindow(context.Background())
		if tokens != 8192 || src != "model_heuristic" {
			t.Fatalf("expected (8192, model_heuristic), got (%d, %q)", tokens, src)
		}

		cLarge := NewClient(config.Config{BaseURL: closedSrv.URL + "/v1", Model: config.DefaultModel})
		tokens, src = cLarge.DetectContextWindow(context.Background())
		if tokens != 65536 || src != "default" {
			t.Fatalf("expected (65536, default), got (%d, %q)", tokens, src)
		}

		noMetaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/models" {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"data":[{"id":"granite4.2:8b"}]}`)
				return
			}
			http.NotFound(w, r)
		}))
		defer noMetaSrv.Close()

		cOnlineNoMeta := NewClient(config.Config{BaseURL: noMetaSrv.URL + "/v1", Model: "granite4.2:8b"})
		tokens, src = cOnlineNoMeta.DetectContextWindow(context.Background())
		if tokens != 8192 || src != "model_heuristic" {
			t.Fatalf("expected (8192, model_heuristic) on no-metadata server, got (%d, %q)", tokens, src)
		}
	})
}

func TestDetectContextWindowEdgeCases(t *testing.T) {
	t.Run("auth_header_on_probes_and_skip_below_min", func(t *testing.T) {
		var sawPropsAuth, sawShowAuth bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/models":
				// Below MinContextWindow (512) must be ignored.
				fmt.Fprint(w, `{"data":[{"id":"granite4.2:8b","n_ctx":512}]}`)
			case "/props":
				sawPropsAuth = r.Header.Get("Authorization") == "Bearer probe-secret"
				// Below MinContextWindow (512) must be skipped to /api/show.
				fmt.Fprint(w, `{"default_generation_settings":{"n_ctx":512}}`)
			case "/api/show":
				sawShowAuth = r.Header.Get("Authorization") == "Bearer probe-secret"
				fmt.Fprint(w, `{"parameters":"num_ctx 512\n","model_info":{"granite.context_length":8192}}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		c := NewClient(config.Config{
			BaseURL: srv.URL + "/v1",
			Model:   "granite4.2:8b",
			APIKey:  "probe-secret",
		})
		tokens, src := c.DetectContextWindow(context.Background())
		if tokens != 8192 || src != "provider_detected" {
			t.Fatalf("expected (8192, provider_detected), got (%d, %q)", tokens, src)
		}
		if !sawPropsAuth || !sawShowAuth {
			t.Fatalf("expected Authorization header on probes: props=%v show=%v", sawPropsAuth, sawShowAuth)
		}
	})

	t.Run("multi_model_non_matching_ignored", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/models" {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"data":[{"id":"m1","max_model_len":32768},{"id":"m2","n_ctx":16384}]}`)
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		c := NewClient(config.Config{BaseURL: srv.URL + "/v1", Model: "missing-model"})
		status, err := c.CheckHealth(context.Background())
		if err != nil {
			t.Fatalf("CheckHealth returned error: %v", err)
		}
		if status.ConfiguredModelPresent || status.ContextWindow != 0 || status.ContextSource != "" {
			t.Fatalf("expected unrelated multi-model entries to be ignored, got status=%+v", status)
		}
		tokens, src := c.DetectContextWindow(context.Background())
		if tokens != config.DefaultContextWindow || src != "default" {
			t.Fatalf("expected (%d, default), got (%d, %q)", config.DefaultContextWindow, tokens, src)
		}
	})

	t.Run("parse_any_int_float_bounds", func(t *testing.T) {
		for _, v := range []any{math.NaN(), math.Inf(1), math.Inf(-1), -1.0, float64(math.MaxInt) * 2} {
			if got, ok := parseAnyInt(v); ok || got != 0 {
				t.Fatalf("parseAnyInt(%v) = (%d, %v), want (0, false)", v, got, ok)
			}
		}
		if got, ok := parseAnyInt(float64(8192)); !ok || got != 8192 {
			t.Fatalf("parseAnyInt(8192.0) = (%d, %v), want (8192, true)", got, ok)
		}
	})
}

func TestChatCompletionStream(t *testing.T) {
	t.Run("streamed_content_deltas_and_usage", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			if auth := r.Header.Get("Authorization"); auth != "Bearer stream-key" {
				t.Fatalf("unexpected auth header %q", auth)
			}
			if accept := r.Header.Get("Accept"); !strings.Contains(accept, "text/event-stream") {
				t.Fatalf("expected Accept header to include text/event-stream, got %q", accept)
			}
			var req ChatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			if !req.Stream {
				t.Fatalf("expected req.Stream=true")
			}

			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			flusher, _ := w.(http.Flusher)
			chunks := []string{
				": keep-alive comment\n\n",
				"event: message\n",
				"data: {\"id\":\"chat-s1\",\"model\":\"stream-model\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Auth\"}}]}\n\n",
				"data: {\"id\":\"chat-s1\",\"model\":\"stream-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\" \"}}]}\n\n",
				"data: {\"id\":\"chat-s1\",\"model\":\"stream-model\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"failed [auth.log:2].\"},\"finish_reason\":\"stop\"}]}\n\n",
				"data: {\"id\":\"chat-s1\",\"model\":\"stream-model\",\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":4,\"total_tokens\":16}}\n\n",
				"data: [DONE]\n\n",
			}
			for _, c := range chunks {
				fmt.Fprint(w, c)
				if flusher != nil {
					flusher.Flush()
				}
			}
		}))
		defer srv.Close()

		client := newTestClient(srv.URL, config.Config{APIKey: "stream-key", Model: "stream-model"})
		var deltas []string
		resp, err := client.ChatCompletionStream(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "Check auth"}},
		}, func(delta string) {
			deltas = append(deltas, delta)
		})
		if err != nil {
			t.Fatalf("ChatCompletionStream failed: %v", err)
		}
		if len(deltas) != 3 || deltas[0] != "Auth" || deltas[1] != " " || deltas[2] != "failed [auth.log:2]." {
			t.Fatalf("unexpected deltas: %#v", deltas)
		}
		if resp.ID != "chat-s1" || resp.Model != "stream-model" {
			t.Fatalf("unexpected id/model: %q / %q", resp.ID, resp.Model)
		}
		if len(resp.Choices) != 1 {
			t.Fatalf("expected 1 choice, got %d", len(resp.Choices))
		}
		ch := resp.Choices[0]
		if ch.Message.Role != "assistant" || ch.Message.Content != "Auth failed [auth.log:2]." || ch.FinishReason != "stop" {
			t.Fatalf("unexpected choice: %+v", ch)
		}
		if resp.Usage.PromptTokens != 12 || resp.Usage.CompletionTokens != 4 || resp.Usage.TotalTokens != 16 {
			t.Fatalf("unexpected usage: %+v", resp.Usage)
		}
	})

	t.Run("streamed_incremental_tool_calls", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			chunks := []string{
				"data: {\"id\":\"chat-tc\",\"model\":\"m1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"query_logs\",\"arguments\":\"{\\\"severities\\\":\"}}]}}]}\n\n",
				"data: {\"id\":\"chat-tc\",\"model\":\"m1\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":1,\"id\":\"call_2\",\"type\":\"function\",\"function\":{\"name\":\"get_log_\",\"arguments\":\"{\"}}]}}]}\n\n",
				"data: {\"id\":\"chat-tc\",\"model\":\"m1\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"[\\\"ERROR\\\"]}\"}}]}}]}\n\n",
				"data: {\"id\":\"chat-tc\",\"model\":\"m1\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":1,\"function\":{\"name\":\"overview\",\"arguments\":\"}\"}}]}}]}\n\n",
				"data: {\"id\":\"chat-tc\",\"model\":\"m1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n",
				"data: [DONE]\n\n",
			}
			for _, c := range chunks {
				fmt.Fprint(w, c)
			}
		}))
		defer srv.Close()

		client := newTestClient(srv.URL, config.Config{Model: "m1"})
		var deltas []string
		resp, err := client.ChatCompletionStream(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "Inspect errors"}},
		}, func(delta string) {
			deltas = append(deltas, delta)
		})
		if err != nil {
			t.Fatalf("ChatCompletionStream failed: %v", err)
		}
		if len(deltas) != 0 {
			t.Fatalf("expected no content deltas for pure tool call, got %#v", deltas)
		}
		if len(resp.Choices) != 1 || resp.Choices[0].FinishReason != "tool_calls" {
			t.Fatalf("unexpected choice: %+v", resp.Choices)
		}
		tcs := resp.Choices[0].Message.ToolCalls
		if len(tcs) != 2 {
			t.Fatalf("expected 2 tool calls, got %+v", tcs)
		}
		if tcs[0].ID != "call_1" || tcs[0].Type != "function" || tcs[0].Function.Name != "query_logs" || tcs[0].Function.Arguments != `{"severities":["ERROR"]}` {
			t.Fatalf("unexpected tool call 0: %+v", tcs[0])
		}
		if tcs[1].ID != "call_2" || tcs[1].Type != "function" || tcs[1].Function.Name != "get_log_overview" || tcs[1].Function.Arguments != `{}` {
			t.Fatalf("unexpected tool call 1: %+v", tcs[1])
		}
	})

	t.Run("non_sse_json_fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"chat-json","model":"m1","choices":[{"index":0,"message":{"role":"assistant","content":"Non-stream fallback [app.log:1]."},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":5,"total_tokens":8}}`)
		}))
		defer srv.Close()

		client := newTestClient(srv.URL, config.Config{Model: "m1"})
		var deltas []string
		resp, err := client.ChatCompletionStream(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "Hi"}},
		}, func(delta string) {
			deltas = append(deltas, delta)
		})
		if err != nil {
			t.Fatalf("ChatCompletionStream fallback failed: %v", err)
		}
		if len(deltas) != 1 || deltas[0] != "Non-stream fallback [app.log:1]." {
			t.Fatalf("expected 1 delta with fallback content, got %#v", deltas)
		}
		if len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "Non-stream fallback [app.log:1]." || resp.Usage.TotalTokens != 8 {
			t.Fatalf("unexpected fallback response: %+v", resp)
		}
	})

	t.Run("context_cancellation_mid_stream", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		firstSent := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			fmt.Fprint(w, "data: {\"id\":\"chat-cancel\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"part1 \"}}]}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			close(firstSent)
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
		}))
		defer srv.Close()

		client := newTestClient(srv.URL, config.Config{Model: "m1"})
		var deltas []string
		_, err := client.ChatCompletionStream(ctx, ChatRequest{
			Messages: []Message{{Role: "user", Content: "Stream and cancel"}},
		}, func(delta string) {
			deltas = append(deltas, delta)
			<-firstSent
			cancel()
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %T: %v", err, err)
		}
		if len(deltas) != 1 || deltas[0] != "part1 " {
			t.Fatalf("expected first delta before cancel, got %#v", deltas)
		}
	})

	t.Run("http_400_context_length_exceeded", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":400,"message":"request (12000 tokens) exceeds the available context size (8192 tokens)","type":"exceed_context_size_error","n_prompt_tokens":12000,"n_ctx":8192}}`)
		}))
		defer srv.Close()

		client := newTestClient(srv.URL, config.Config{Model: "granite4.2:8b"})
		_, err := client.ChatCompletionStream(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "Hi"}},
		}, nil)
		var ctxErr *ContextLengthExceededError
		if !errors.As(err, &ctxErr) {
			t.Fatalf("expected *ContextLengthExceededError, got %T: %v", err, err)
		}
		if ctxErr.PromptTokens != 12000 || ctxErr.ContextWindow != 8192 {
			t.Fatalf("unexpected ContextLengthExceededError fields: %+v", ctxErr)
		}
	})

	t.Run("eof_without_done_or_trailing_newline", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"eof-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello \"}}]}\n\n")
			fmt.Fprint(w, "data: {\"id\":\"eof-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"EOF\"},\"finish_reason\":\"stop\"}]}")
		}))
		defer srv.Close()

		client := newTestClient(srv.URL, config.Config{Model: "m1"})
		var deltas []string
		resp, err := client.ChatCompletionStream(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "Hi"}},
		}, func(delta string) {
			deltas = append(deltas, delta)
		})
		if err != nil {
			t.Fatalf("ChatCompletionStream EOF failed: %v", err)
		}
		if len(deltas) != 2 || resp.Choices[0].Message.Content != "Hello EOF" || resp.Choices[0].FinishReason != "stop" {
			t.Fatalf("unexpected EOF response: deltas=%#v resp=%+v", deltas, resp)
		}
	})

	t.Run("sse_error_chunk_and_midstream_context_length_exceeded", func(t *testing.T) {
		// Generic SSE error chunk
		srvGeneric := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"error\":{\"message\":\"upstream overloaded\"}}\n\n")
		}))
		defer srvGeneric.Close()

		clientGeneric := newTestClient(srvGeneric.URL, config.Config{Model: "m1"})
		_, err := clientGeneric.ChatCompletionStream(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "Hi"}},
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "upstream overloaded") {
			t.Fatalf("expected generic stream error, got %v", err)
		}

		// Mid-stream ContextLengthExceededError on HTTP 200 SSE
		srvCtx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"error\":{\"code\":400,\"message\":\"request (9500 tokens) exceeds the available context size (8192 tokens)\",\"type\":\"exceed_context_size_error\",\"n_prompt_tokens\":9500,\"n_ctx\":8192}}\n\n")
		}))
		defer srvCtx.Close()

		clientCtx := newTestClient(srvCtx.URL, config.Config{Model: "m1"})
		_, err = clientCtx.ChatCompletionStream(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "Hi"}},
		}, nil)
		var ctxErr *ContextLengthExceededError
		if !errors.As(err, &ctxErr) {
			t.Fatalf("expected *ContextLengthExceededError from mid-stream SSE error, got %T: %v", err, err)
		}
		if ctxErr.PromptTokens != 9500 || ctxErr.ContextWindow != 8192 {
			t.Fatalf("unexpected mid-stream ContextLengthExceededError: %+v", ctxErr)
		}
	})

	t.Run("max_response_bytes_cap_with_sniffer_whitespace", func(t *testing.T) {
		// Leading whitespace + JSON exceeding 10 MiB combined must fail via sniffer accounting.
		srvJSONOver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(strings.Repeat(" ", 1024)))
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"` + strings.Repeat("a", maxResponseBytes) + `"}}]}`))
		}))
		defer srvJSONOver.Close()

		c1 := newTestClient(srvJSONOver.URL, config.Config{Model: "m1"})
		_, err := c1.ChatCompletionStream(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "Hi"}},
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "exceeds 10 MiB limit") {
			t.Fatalf("expected 10 MiB limit error for sniffer JSON path, got %v", err)
		}

		// Pure whitespace exceeding 10 MiB in sniffer must also fail cleanly.
		srvWSOver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			chunk := []byte(strings.Repeat(" ", 64*1024))
			for written := 0; written <= maxResponseBytes; written += len(chunk) {
				_, _ = w.Write(chunk)
			}
		}))
		defer srvWSOver.Close()

		c2 := newTestClient(srvWSOver.URL, config.Config{Model: "m1"})
		_, err = c2.ChatCompletionStream(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "Hi"}},
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "exceeds 10 MiB limit") {
			t.Fatalf("expected 10 MiB limit error for sniffer whitespace path, got %v", err)
		}
	})

	t.Run("missing_and_negative_tool_call_index_and_empty_type", func(t *testing.T) {
		// Missing index falls back to slice position; empty type defaults to "function".
		srvMissing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"tc-miss\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"id\":\"c0\",\"function\":{\"name\":\"get_log_overview\",\"arguments\":\"{}\"}},{\"id\":\"c1\",\"function\":{\"name\":\"query_logs\",\"arguments\":\"{\\\"limit\\\":5}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer srvMissing.Close()

		cMissing := newTestClient(srvMissing.URL, config.Config{Model: "m1"})
		resp, err := cMissing.ChatCompletionStream(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "Run tools"}},
		}, nil)
		if err != nil {
			t.Fatalf("ChatCompletionStream missing index failed: %v", err)
		}
		tcs := resp.Choices[0].Message.ToolCalls
		if len(tcs) != 2 {
			t.Fatalf("expected 2 tool calls, got %+v", tcs)
		}
		if tcs[0].ID != "c0" || tcs[0].Type != "function" || tcs[0].Function.Name != "get_log_overview" {
			t.Fatalf("unexpected tool call 0: %+v", tcs[0])
		}
		if tcs[1].ID != "c1" || tcs[1].Type != "function" || tcs[1].Function.Name != "query_logs" {
			t.Fatalf("unexpected tool call 1: %+v", tcs[1])
		}

		// Negative index returns explicit error.
		srvNeg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"id\":\"tc-neg\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":-1,\"id\":\"c_bad\",\"function\":{\"name\":\"query_logs\",\"arguments\":\"{}\"}}]}}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer srvNeg.Close()

		cNeg := newTestClient(srvNeg.URL, config.Config{Model: "m1"})
		_, err = cNeg.ChatCompletionStream(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "Bad index"}},
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "invalid SSE tool_call index: -1") {
			t.Fatalf("expected invalid SSE tool_call index error, got %v", err)
		}
	})
}

func TestListModels(t *testing.T) {
	t.Run("multiple_models_with_and_without_context", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/models" {
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			if got := r.Header.Get("Authorization"); got != "Bearer list-key" {
				t.Fatalf("unexpected auth header %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"llama3.2:latest","context_length":8192},{"id":"plain-model"},{"id":"granite","meta":{"n_ctx_train":16384}}]}`)
		}))
		defer srv.Close()

		c := newTestClient(srv.URL, config.Config{APIKey: "list-key"})
		models, err := c.ListModels(context.Background())
		if err != nil {
			t.Fatalf("ListModels failed: %v", err)
		}
		if len(models) != 3 {
			t.Fatalf("expected 3 models, got %+v", models)
		}
		if models[0].ID != "llama3.2:latest" || models[0].ContextWindow != 8192 {
			t.Fatalf("unexpected model 0: %+v", models[0])
		}
		if models[1].ID != "plain-model" || models[1].ContextWindow != 0 {
			t.Fatalf("unexpected model 1: %+v", models[1])
		}
		if models[2].ID != "granite" || models[2].ContextWindow != 16384 {
			t.Fatalf("unexpected model 2: %+v", models[2])
		}
	})

	t.Run("empty_list", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[]}`)
		}))
		defer srv.Close()

		c := newTestClient(srv.URL, config.Config{})
		models, err := c.ListModels(context.Background())
		if err != nil {
			t.Fatalf("ListModels empty failed: %v", err)
		}
		if models == nil || len(models) != 0 {
			t.Fatalf("expected non-nil empty slice, got %#v", models)
		}
	})

	t.Run("http_401_unauthorized", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"invalid api key"}`)
		}))
		defer srv.Close()

		c := newTestClient(srv.URL, config.Config{APIKey: "bad-key"})
		_, err := c.ListModels(context.Background())
		if err == nil {
			t.Fatal("expected 401 error, got nil")
		}
		var statusErr *HTTPStatusError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected HTTPStatusError 401, got %v", err)
		}
		if !strings.Contains(err.Error(), "401") {
			t.Fatalf("expected 401 in error string, got %v", err)
		}
	})

	t.Run("malformed_json", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{not valid json`)
		}))
		defer srv.Close()

		c := newTestClient(srv.URL, config.Config{})
		if _, err := c.ListModels(context.Background()); err == nil {
			t.Fatal("expected JSON unmarshal error, got nil")
		}
	})

	t.Run("max_response_bytes_cap", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"`)
			chunk := []byte(strings.Repeat("a", 64*1024))
			for written := 0; written <= maxResponseBytes; written += len(chunk) {
				_, _ = w.Write(chunk)
			}
			fmt.Fprint(w, `"}]}`)
		}))
		defer srv.Close()

		c := newTestClient(srv.URL, config.Config{})
		_, err := c.ListModels(context.Background())
		if err == nil || !strings.Contains(err.Error(), "exceeds 10 MiB limit") {
			t.Fatalf("expected 10 MiB limit error, got %v", err)
		}
	})

	t.Run("trim_skip_empty_and_deduplicate_preserving_first_nonzero_context", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":""},{"id":"   "},{"id":" m1 "},{"id":"m2","context_length":8192},{"id":"m1","max_model_len":16384},{"id":"m1","context_window":32768},{"id":"m2","context_window":4096}]}`)
		}))
		defer srv.Close()

		c := newTestClient(srv.URL, config.Config{})
		models, err := c.ListModels(context.Background())
		if err != nil {
			t.Fatalf("ListModels deduplicate failed: %v", err)
		}
		if len(models) != 2 {
			t.Fatalf("expected 2 deduplicated models, got %+v", models)
		}
		if models[0].ID != "m1" || models[0].ContextWindow != 16384 {
			t.Fatalf("expected m1 with first non-zero context 16384, got %+v", models[0])
		}
		if models[1].ID != "m2" || models[1].ContextWindow != 8192 {
			t.Fatalf("expected m2 with first non-zero context 8192, got %+v", models[1])
		}
	})

	t.Run("http_403_forbidden", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":"forbidden"}`)
		}))
		defer srv.Close()

		c := newTestClient(srv.URL, config.Config{APIKey: "bad-key"})
		_, err := c.ListModels(context.Background())
		if err == nil {
			t.Fatal("expected 403 error, got nil")
		}
		var statusErr *HTTPStatusError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusForbidden {
			t.Fatalf("expected HTTPStatusError 403, got %v", err)
		}
	})
}

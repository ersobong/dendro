package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"dendro/internal/config"
	"dendro/internal/llm"
	"dendro/internal/store"
)

func setupTestStore(t *testing.T, withBulk bool) *store.Store {
	t.Helper()
	dir := t.TempDir()

	authPath := filepath.Join(dir, "auth.log")
	authContent := strings.Join([]string{
		"May  1 10:00:00 edge1 sshd[101]: user=alice login ok",
		"May  1 10:00:02 edge1 sshd[101]: auth failed user=alice reason=bad_token",
		"May  1 10:00:10 edge1 sshd[101]: session closed",
	}, "\n") + "\n"
	if err := os.WriteFile(authPath, []byte(authContent), 0o644); err != nil {
		t.Fatal(err)
	}
	modTime := time.Date(2025, 5, 1, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(authPath, modTime, modTime); err != nil {
		t.Fatal(err)
	}

	longMsg := strings.Repeat("é", 620)
	apiLines := []string{
		`{"timestamp":"2025-05-01T10:00:01Z","level":"info","service":"api","host":"api-1","message":"health ok","env":"prod"}`,
		fmt.Sprintf(`{"timestamp":"2025-05-01T10:00:03Z","level":"error","service":"api","host":"api-1","message":%q,"env":"prod","x_trace_id":"t-99"}`, longMsg),
		`{"timestamp":"2025-05-02T10:00:00Z","level":"warn","service":"worker","host":"wk-1","message":"slow job","env":"staging"}`,
	}
	if err := os.WriteFile(filepath.Join(dir, "api.jsonl"), []byte(strings.Join(apiLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if withBulk {
		var b strings.Builder
		for i := 1; i <= 60; i++ {
			fmt.Fprintf(&b, "2025-05-01T11:00:%02dZ INFO bulk line %d\n", i%60, i)
		}
		if err := os.WriteFile(filepath.Join(dir, "bulk.log"), []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestNewAgentValidation(t *testing.T) {
	st := setupTestStore(t, false)
	client := llm.NewClient(config.Config{BaseURL: "http://127.0.0.1:1"})
	if _, err := New(nil, client); err == nil {
		t.Errorf("expected error for nil store")
	}
	if _, err := New(st, nil); err == nil {
		t.Errorf("expected error for nil client")
	}
}

func TestExecuteTools(t *testing.T) {
	st := setupTestStore(t, true)
	client := llm.NewClient(config.Config{BaseURL: "http://127.0.0.1:1"})
	ag, err := New(st, client)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if gotTools := Tools(); len(gotTools) != 5 {
		t.Fatalf("expected 5 tools, got %d", len(gotTools))
	}

	// 1. get_log_overview (empty string defaults to {})
	ovOut, err := ag.ExecuteTool("get_log_overview", "")
	if err != nil {
		t.Fatalf("get_log_overview: %v", err)
	}
	var ov struct {
		TotalFiles int `json:"total_files"`
		TotalLines int `json:"total_lines"`
	}
	if err := json.Unmarshal([]byte(ovOut), &ov); err != nil || ov.TotalFiles != 3 || ov.TotalLines != 66 {
		t.Fatalf("unexpected overview: %s err=%v", ovOut, err)
	}

	// 2. get_inferred_schema
	for _, cat := range []string{"all", "canonical", "dynamic"} {
		scOut, err := ag.ExecuteTool("get_inferred_schema", fmt.Sprintf(`{"category":%q}`, cat))
		if err != nil {
			t.Fatalf("get_inferred_schema(%s): %v", cat, err)
		}
		if cat == "canonical" && !strings.Contains(scOut, `"dynamic_fields":[]`) {
			t.Errorf("expected empty dynamic_fields for canonical category: %s", scOut)
		}
		if cat == "dynamic" && !strings.Contains(scOut, `"canonical_fields":[]`) {
			t.Errorf("expected empty canonical_fields for dynamic category: %s", scOut)
		}
	}
	if _, err := ag.ExecuteTool("get_inferred_schema", `{"category":"bad"}`); err == nil {
		t.Errorf("expected error for invalid schema category")
	}

	// 3. query_logs: time range, severities, field predicates, regex, limit clamping, and >500-rune truncation
	qOut, err := ag.ExecuteTool("query_logs", `{"file_pattern":"api.jsonl","start_time":"2025-05-01T10:00:00Z","end_time":"2025-05-01T10:00:05Z","severities":["ERROR"],"field_equals":{"service":"api"},"field_contains":{"x_trace_id":"t-99"},"query_substring":"api","regex":"t-99"}`)
	if err != nil {
		t.Fatalf("query_logs filtered: %v", err)
	}
	var qRes struct {
		TotalMatches  int               `json:"total_matches"`
		ReturnedCount int               `json:"returned_count"`
		HasMore       bool              `json:"has_more"`
		Records       []formattedRecord `json:"records"`
	}
	if err := json.Unmarshal([]byte(qOut), &qRes); err != nil || qRes.TotalMatches != 1 || qRes.ReturnedCount != 1 {
		t.Fatalf("unexpected filtered query result: %s err=%v", qOut, err)
	}
	rec := qRes.Records[0]
	if rec.Citation != "[api.jsonl:2]" {
		t.Errorf("expected citation [api.jsonl:2], got %s", rec.Citation)
	}
	if !utf8.ValidString(rec.Message) || utf8.RuneCountInString(rec.Message) > MaxLinePreviewRunes {
		t.Errorf("message truncation failed: runes=%d valid=%v", utf8.RuneCountInString(rec.Message), utf8.ValidString(rec.Message))
	}
	if !utf8.ValidString(rec.RawPreview) || utf8.RuneCountInString(rec.RawPreview) > MaxLinePreviewRunes {
		t.Errorf("raw_preview truncation failed: runes=%d valid=%v", utf8.RuneCountInString(rec.RawPreview), utf8.ValidString(rec.RawPreview))
	}

	// Limit clamping (>50 clamped to 50)
	bulkOut, err := ag.ExecuteTool("query_logs", `{"file_pattern":"bulk.log","limit":100}`)
	if err != nil {
		t.Fatalf("query_logs bulk: %v", err)
	}
	if err := json.Unmarshal([]byte(bulkOut), &qRes); err != nil || qRes.TotalMatches != 60 || qRes.ReturnedCount != 50 || !qRes.HasMore {
		t.Fatalf("expected limit clamped to 50 with has_more=true, got %+v err=%v", qRes, err)
	}

	// 4. aggregate_logs
	for _, args := range []string{
		`{"group_by":"severity"}`,
		`{"group_by":"field:env"}`,
		`{"group_by":"time_bucket","bucket_size":"1m"}`,
		`{"group_by":"time_bucket","bucket_size":"1d"}`,
	} {
		aggOut, err := ag.ExecuteTool("aggregate_logs", args)
		if err != nil || !strings.Contains(aggOut, `"buckets"`) {
			t.Errorf("aggregate_logs %s failed: out=%s err=%v", args, aggOut, err)
		}
	}

	// 5. get_log_context (line mode + cross-file window correlation)
	ctxLineOut, err := ag.ExecuteTool("get_log_context", `{"file":"auth.log","line_num":2,"before":1,"after":1}`)
	if err != nil {
		t.Fatalf("get_log_context line mode: %v", err)
	}
	var ctxRes struct {
		Target  *formattedRecord  `json:"target"`
		Count   int               `json:"count"`
		Records []formattedRecord `json:"records"`
	}
	if err := json.Unmarshal([]byte(ctxLineOut), &ctxRes); err != nil || ctxRes.Target == nil || ctxRes.Target.Citation != "[auth.log:2]" || ctxRes.Count != 3 {
		t.Fatalf("unexpected line context: %s err=%v", ctxLineOut, err)
	}

	ctxWinOut, err := ag.ExecuteTool("get_log_context", `{"timestamp":"2025-05-01T10:00:02Z","window":"2s"}`)
	if err != nil {
		t.Fatalf("get_log_context window mode: %v", err)
	}
	if err := json.Unmarshal([]byte(ctxWinOut), &ctxRes); err != nil || ctxRes.Count != 4 {
		t.Fatalf("expected 4 cross-file records in +-2s window, got %d (%s) err=%v", ctxRes.Count, ctxWinOut, err)
	}

	// 6. Error handling
	for _, bad := range []struct{ name, args string }{
		{"does_not_exist", `{}`},
		{"query_logs", `{not-json`},
		{"query_logs", `{"start_time":"not-a-timestamp"}`},
		{"query_logs", `{"regex":"[unclosed"}`},
		{"get_log_context", `{"timestamp":"2025-05-01T10:00:02Z","window":"bad"}`},
	} {
		if _, err := ag.ExecuteTool(bad.name, bad.args); err == nil {
			t.Errorf("expected error for %s(%s)", bad.name, bad.args)
		}
	}
}

func TestAgentAskMultiTurnAndCitations(t *testing.T) {
	st := setupTestStore(t, false)
	var turn int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req llm.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		n := atomic.AddInt32(&turn, 1)
		w.Header().Set("Content-Type", "application/json")
		var resp llm.ChatResponse
		switch n {
		case 1:
			resp = llm.ChatResponse{
				ID: "1",
				Choices: []llm.Choice{{
					FinishReason: "tool_calls",
					Message: llm.Message{
						Role: "assistant",
						ToolCalls: []llm.ToolCall{
							{ID: "tc1", Type: "function", Function: llm.FunctionCall{Name: "get_log_overview", Arguments: "{}"}},
							{ID: "tc2", Type: "function", Function: llm.FunctionCall{Name: "get_inferred_schema", Arguments: `{"category":"all"}`}},
						},
					},
				}},
			}
		case 2:
			resp = llm.ChatResponse{
				ID: "2",
				Choices: []llm.Choice{{
					FinishReason: "tool_calls",
					Message: llm.Message{
						Role: "assistant",
						ToolCalls: []llm.ToolCall{
							{ID: "tc3", Type: "function", Function: llm.FunctionCall{Name: "query_logs", Arguments: `{"severities":["ERROR"]}`}},
							{ID: "tc4", Type: "function", Function: llm.FunctionCall{Name: "get_log_context", Arguments: `{"timestamp":"2025-05-01T10:00:02Z","window":"2s"}`}},
						},
					},
				}},
			}
		default:
			resp = llm.ChatResponse{
				ID: "3",
				Choices: []llm.Choice{{
					FinishReason: "stop",
					Message: llm.Message{
						Role:    "assistant",
						Content: "Alice failed auth at [auth.log:2], followed 1s later by an API error at [api.jsonl:2].",
					},
				}},
			}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
	ag, err := New(st, client)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	res, err := ag.Ask(context.Background(), "Why did requests fail?")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if res.TurnsUsed != 3 || res.ToolCalls != 4 || len(res.ToolTrace) != 4 {
		t.Fatalf("unexpected turns/calls: %+v", res)
	}
	if !strings.Contains(res.Answer, "[auth.log:2]") || !strings.Contains(res.Answer, "[api.jsonl:2]") {
		t.Errorf("expected citations in answer, got: %s", res.Answer)
	}
}

func TestAgentConversationMemoryAndRollback(t *testing.T) {
	st := setupTestStore(t, false)

	// repl_memory_and_reset
	t.Run("repl_memory_and_reset", func(t *testing.T) {
		var calls int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req llm.ChatRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			n := atomic.AddInt32(&calls, 1)
			w.Header().Set("Content-Type", "application/json")
			if n == 2 && len(req.Messages) < 4 {
				t.Errorf("expected follow-up request to include prior history, got %d messages", len(req.Messages))
			}
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{
				ID:      fmt.Sprintf("%d", n),
				Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: fmt.Sprintf("reply-%d [api.jsonl:1]", n)}, FinishReason: "stop"}},
			})
		}))
		defer srv.Close()

		ag, _ := New(st, llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"}))
		if _, err := ag.Ask(context.Background(), "First question"); err != nil {
			t.Fatal(err)
		}
		if _, err := ag.Ask(context.Background(), "Follow-up question"); err != nil {
			t.Fatal(err)
		}
		if len(ag.History()) != 5 {
			t.Fatalf("expected 5 messages in history, got %d", len(ag.History()))
		}
		ag.ResetHistory()
		if len(ag.History()) != 1 || ag.History()[0].Role != "system" {
			t.Fatalf("unexpected history after ResetHistory: %+v", ag.History())
		}
	})

	// rollback_on_mid_turn_http_error
	t.Run("rollback_on_mid_turn_http_error", func(t *testing.T) {
		var calls int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := atomic.AddInt32(&calls, 1)
			if n == 1 {
				_ = json.NewEncoder(w).Encode(llm.ChatResponse{
					Choices: []llm.Choice{{
						Message: llm.Message{
							Role:      "assistant",
							ToolCalls: []llm.ToolCall{{ID: "t1", Type: "function", Function: llm.FunctionCall{Name: "get_log_overview", Arguments: "{}"}}},
						},
					}},
				})
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, "boom")
		}))
		defer srv.Close()

		ag, _ := New(st, llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"}))
		beforeLen := len(ag.History())
		if _, err := ag.Ask(context.Background(), "Will fail on turn 2"); err == nil {
			t.Fatalf("expected error on turn 2")
		}
		if len(ag.History()) != beforeLen {
			t.Fatalf("history not rolled back: got %d want %d", len(ag.History()), beforeLen)
		}
	})

	// max_turns_exhaustion_and_tool_self_correction
	t.Run("max_turns_exhaustion_and_tool_self_correction", func(t *testing.T) {
		var loopCalls int32
		loopSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := atomic.AddInt32(&loopCalls, 1)
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{
				Choices: []llm.Choice{{
					Message: llm.Message{
						Role:      "assistant",
						ToolCalls: []llm.ToolCall{{ID: fmt.Sprintf("t%d", n), Type: "function", Function: llm.FunctionCall{Name: "get_log_overview", Arguments: "{}"}}},
					},
				}},
			})
		}))
		defer loopSrv.Close()

		agLoop, _ := New(st, llm.NewClient(config.Config{BaseURL: loopSrv.URL, Model: "test"}), AgentOptions{MaxTurns: 2})
		res, err := agLoop.Ask(context.Background(), "Loop forever")
		if err == nil || !strings.Contains(err.Error(), "exceeded maximum tool-calling turns (2)") {
			t.Fatalf("expected max turns error, got res=%+v err=%v", res, err)
		}
		if len(agLoop.History()) != 1 {
			t.Fatalf("expected history rollback on max turns exhaustion, got %d", len(agLoop.History()))
		}

		var corrCalls int32
		corrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req llm.ChatRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			n := atomic.AddInt32(&corrCalls, 1)
			switch n {
			case 1:
				_ = json.NewEncoder(w).Encode(llm.ChatResponse{
					Choices: []llm.Choice{{
						Message: llm.Message{
							Role:      "assistant",
							ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.FunctionCall{Name: "query_logs", Arguments: `{"regex":"[bad"}`}}}},
					}},
				})
			case 2:
				last := req.Messages[len(req.Messages)-1]
				if last.Role != "tool" || !strings.Contains(last.Content, "\"error\"") {
					t.Errorf("expected tool error feedback message, got %+v", last)
				}
				_ = json.NewEncoder(w).Encode(llm.ChatResponse{
					Choices: []llm.Choice{{
						Message: llm.Message{
							Role:      "assistant",
							ToolCalls: []llm.ToolCall{{ID: "c2", Type: "function", Function: llm.FunctionCall{Name: "query_logs", Arguments: `{"query_substring":"bad_token"}`}}}},
					}},
				})
			default:
				_ = json.NewEncoder(w).Encode(llm.ChatResponse{
					Choices: []llm.Choice{{
						Message: llm.Message{Role: "assistant", Content: "Recovered and found [auth.log:2]."},
					}},
				})
			}
		}))
		defer corrSrv.Close()

		agCorr, _ := New(st, llm.NewClient(config.Config{BaseURL: corrSrv.URL, Model: "test"}))
		corrRes, err := agCorr.Ask(context.Background(), "Find bad token")
		if err != nil || corrRes.TurnsUsed != 3 || !corrRes.ToolTrace[0].IsError || corrRes.ToolTrace[1].IsError {
			t.Fatalf("unexpected self-correction result: res=%+v err=%v", corrRes, err)
		}
	})
}

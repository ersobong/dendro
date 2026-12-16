package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ersobong/dendro/internal/config"
	"github.com/ersobong/dendro/internal/evtxtest"
	"github.com/ersobong/dendro/internal/llm"
	"github.com/ersobong/dendro/internal/parser"
	"github.com/ersobong/dendro/internal/schema"
	"github.com/ersobong/dendro/internal/store"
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
		Limit         int               `json:"limit"`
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

	// Default limit (50) and max clamping (>100 clamped to 100) in 64K mode
	bulkDefOut, err := ag.ExecuteTool("query_logs", `{"file_pattern":"bulk.log"}`)
	if err != nil {
		t.Fatalf("query_logs bulk default: %v", err)
	}
	if err := json.Unmarshal([]byte(bulkDefOut), &qRes); err != nil || qRes.TotalMatches != 60 || qRes.ReturnedCount != 50 || qRes.Limit != 50 || !qRes.HasMore {
		t.Fatalf("expected default limit 50 with has_more=true, got %+v err=%v", qRes, err)
	}
	bulkClampOut, err := ag.ExecuteTool("query_logs", `{"file_pattern":"bulk.log","limit":150}`)
	if err != nil {
		t.Fatalf("query_logs bulk clamp: %v", err)
	}
	if err := json.Unmarshal([]byte(bulkClampOut), &qRes); err != nil || qRes.TotalMatches != 60 || qRes.ReturnedCount != 60 || qRes.Limit != 100 || qRes.HasMore {
		t.Fatalf("expected limit clamped to 100, got %+v err=%v", qRes, err)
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

func TestYearlessRFC3164Timestamps(t *testing.T) {
	st := setupTestStore(t, false)
	ag, err := New(st, llm.NewClient(config.Config{BaseURL: "http://127.0.0.1:1"}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	qOut, err := ag.ExecuteTool("query_logs", `{"start_time":"May  1 10:00:01","end_time":"May  1 10:00:03"}`)
	if err != nil {
		t.Fatalf("query_logs yearless RFC 3164: %v", err)
	}
	var qRes struct {
		TotalMatches int `json:"total_matches"`
	}
	if err := json.Unmarshal([]byte(qOut), &qRes); err != nil || qRes.TotalMatches != 3 {
		t.Fatalf("expected 3 matches for 2025 May 1 10:00:01..03, got out=%s err=%v", qOut, err)
	}

	ctxOut, err := ag.ExecuteTool("get_log_context", `{"timestamp":"May  1 10:00:02","window":"2s"}`)
	if err != nil {
		t.Fatalf("get_log_context yearless RFC 3164: %v", err)
	}
	var ctxRes struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(ctxOut), &ctxRes); err != nil || ctxRes.Count != 4 {
		t.Fatalf("expected 4 context records for May 1 10:00:02 +-2s, got out=%s err=%v", ctxOut, err)
	}
}

func TestDeepCopyIsolationAndEmptyRole(t *testing.T) {
	st := setupTestStore(t, false)

	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{
				Choices: []llm.Choice{{
					Message: llm.Message{
						Role:      "",
						ToolCalls: []llm.ToolCall{{ID: "tc1", Type: "function", Function: llm.FunctionCall{Name: "get_log_overview", Arguments: "{}"}}},
					},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(llm.ChatResponse{
			Choices: []llm.Choice{{
				Message: llm.Message{Role: "   ", Content: "Done [api.jsonl:1]."},
			}},
		})
	}))
	defer srv.Close()

	ag, err := New(st, llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rep := ag.Schema()
	mutated := false
	for i := range rep.CanonicalFields {
		if len(rep.CanonicalFields[i].SampleValues) > 0 && len(rep.CanonicalFields[i].Sources) > 0 {
			origSample := rep.CanonicalFields[i].SampleValues[0]
			origSource := rep.CanonicalFields[i].Sources[0]
			rep.CanonicalFields[i].SampleValues[0] = "MUTATED"
			rep.CanonicalFields[i].Sources[0] = "MUTATED"

			rep2 := ag.Schema()
			if rep2.CanonicalFields[i].SampleValues[0] != origSample || rep2.CanonicalFields[i].Sources[0] != origSource {
				t.Fatalf("Schema() did not deep-copy CanonicalFields SampleValues/Sources")
			}
			mutated = true
			break
		}
	}
	if !mutated {
		t.Fatalf("expected at least one CanonicalField with SampleValues and Sources")
	}

	dynMutated := false
	for i := range rep.DynamicFields {
		if len(rep.DynamicFields[i].SampleValues) > 0 && len(rep.DynamicFields[i].Sources) > 0 {
			origSample := rep.DynamicFields[i].SampleValues[0]
			origSource := rep.DynamicFields[i].Sources[0]
			rep.DynamicFields[i].SampleValues[0] = "MUTATED"
			rep.DynamicFields[i].Sources[0] = "MUTATED"

			rep2 := ag.Schema()
			if rep2.DynamicFields[i].SampleValues[0] != origSample || rep2.DynamicFields[i].Sources[0] != origSource {
				t.Fatalf("Schema() did not deep-copy DynamicFields SampleValues/Sources")
			}
			dynMutated = true
			break
		}
	}
	if !dynMutated {
		t.Fatalf("expected at least one DynamicField with SampleValues and Sources")
	}

	if _, err := ag.Ask(context.Background(), "Check overview"); err != nil {
		t.Fatalf("Ask: %v", err)
	}
	hist := ag.History()
	if len(hist) < 5 {
		t.Fatalf("expected >=5 history messages, got %d", len(hist))
	}
	if hist[2].Role != "assistant" || hist[4].Role != "assistant" {
		t.Fatalf("expected empty choice.Role to default to assistant, got %q and %q", hist[2].Role, hist[4].Role)
	}
	origSys := hist[0].Content
	origToolName := hist[2].ToolCalls[0].Function.Name
	hist[0].Content = "MUTATED"
	hist[2].ToolCalls[0].Function.Name = "MUTATED"

	hist2 := ag.History()
	if hist2[0].Content != origSys || hist2[2].ToolCalls[0].Function.Name != origToolName {
		t.Fatalf("History() did not return a defensive copy")
	}
}

func TestToolValidationAndUnknownFields(t *testing.T) {
	st := setupTestStore(t, false)
	ag, err := New(st, llm.NewClient(config.Config{BaseURL: "http://127.0.0.1:1"}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := ag.Ask(context.Background(), "   "); err == nil {
		t.Errorf("expected error for whitespace-only question")
	}

	badCalls := []struct {
		name string
		args string
	}{
		{"get_log_overview", `{"extra":true}`},
		{"get_inferred_schema", `{"unknown":1}`},
		{"query_logs", `{"unknown_param":1}`},
		{"query_logs", `{"file":"auth.log"}`},
		{"query_logs", `{}{}`},
		{"aggregate_logs", `{"group_by":"severity","extra":1}`},
		{"get_log_context", `{"file":"auth.log","line_num":1,"extra":1}`},
		{"query_logs", `{"limit":-1}`},
		{"query_logs", `{"offset":-1}`},
		{"aggregate_logs", `{"group_by":"severity","top_n":-1}`},
		{"get_log_context", `{"file":"auth.log","line_num":1,"before":-1}`},
		{"get_log_context", `{"file":"auth.log","line_num":1,"after":-1}`},
		{"get_log_context", `{"file":"auth.log","line_num":-1}`},
		{"get_log_context", fmt.Sprintf(`{"file":"auth.log","line_num":%d}`, uint64(math.MaxUint32)+1)},
		{"query_logs", `{"severities":["bogus_sev"]}`},
	}
	for _, tc := range badCalls {
		if _, err := ag.ExecuteTool(tc.name, tc.args); err == nil {
			t.Errorf("expected error for %s(%s)", tc.name, tc.args)
		}
	}
}

func TestTruncateFieldsRecursive(t *testing.T) {
	longStr := strings.Repeat("x", MaxLinePreviewRunes+25)
	in := map[string]any{
		"nested": map[string]any{
			"deep": longStr,
		},
		"list": []any{
			longStr,
			map[string]any{"inner": longStr},
		},
		"strs": []string{longStr},
		"num":  42,
	}
	out := truncateFields(in, MaxLinePreviewRunes)

	nested := out["nested"].(map[string]any)
	if got := nested["deep"].(string); utf8.RuneCountInString(got) != MaxLinePreviewRunes || !strings.HasSuffix(got, "...") {
		t.Errorf("nested string not truncated properly: len=%d", utf8.RuneCountInString(got))
	}
	list := out["list"].([]any)
	if got := list[0].(string); utf8.RuneCountInString(got) != MaxLinePreviewRunes || !strings.HasSuffix(got, "...") {
		t.Errorf("slice string not truncated properly: len=%d", utf8.RuneCountInString(got))
	}
	innerMap := list[1].(map[string]any)
	if got := innerMap["inner"].(string); utf8.RuneCountInString(got) != MaxLinePreviewRunes || !strings.HasSuffix(got, "...") {
		t.Errorf("slice nested map string not truncated properly: len=%d", utf8.RuneCountInString(got))
	}
	strs := out["strs"].([]string)
	if got := strs[0]; utf8.RuneCountInString(got) != MaxLinePreviewRunes || !strings.HasSuffix(got, "...") {
		t.Errorf("[]string element not truncated properly: len=%d", utf8.RuneCountInString(got))
	}
	if in["nested"].(map[string]any)["deep"].(string) != longStr {
		t.Errorf("input map was mutated")
	}
}

func TestToolsCompactJSONSize(t *testing.T) {
	tools := Tools()
	if len(tools) != 5 {
		t.Fatalf("expected 5 tools, got %d", len(tools))
	}
	b, err := json.Marshal(tools)
	if err != nil {
		t.Fatalf("json.Marshal(Tools()): %v", err)
	}
	if len(b) >= 2800 {
		t.Fatalf("Tools() JSON too large: %d bytes (want < 2800)", len(b))
	}
	t.Logf("Tools() JSON size: %d bytes", len(b))

	wantNames := map[string]bool{
		"get_log_overview":    false,
		"get_inferred_schema": false,
		"query_logs":          false,
		"aggregate_logs":      false,
		"get_log_context":     false,
	}
	for _, tl := range tools {
		if _, ok := wantNames[tl.Function.Name]; ok {
			wantNames[tl.Function.Name] = true
		}
	}
	for name, seen := range wantNames {
		if !seen {
			t.Errorf("missing expected tool %q", name)
		}
	}
}

func TestAgent8KBudgetScaling(t *testing.T) {
	st := setupTestStore(t, true)
	client := llm.NewClient(config.Config{BaseURL: "http://127.0.0.1:1"})
	ag, err := New(st, client, AgentOptions{
		ContextBudget: &config.ContextBudget{ContextWindow: config.SmallContextWindow},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var qRes struct {
		TotalMatches  int               `json:"total_matches"`
		ReturnedCount int               `json:"returned_count"`
		Limit         int               `json:"limit"`
		HasMore       bool              `json:"has_more"`
		Records       []formattedRecord `json:"records"`
	}

	outDef, err := ag.ExecuteTool("query_logs", `{"file_pattern":"bulk.log"}`)
	if err != nil {
		t.Fatalf("query_logs default: %v", err)
	}
	if err := json.Unmarshal([]byte(outDef), &qRes); err != nil || qRes.Limit != 15 || qRes.ReturnedCount != 15 || !qRes.HasMore {
		t.Fatalf("expected 8K default limit 15 with has_more=true, got %+v err=%v", qRes, err)
	}

	outMax, err := ag.ExecuteTool("query_logs", `{"file_pattern":"bulk.log","limit":100}`)
	if err != nil {
		t.Fatalf("query_logs max: %v", err)
	}
	if err := json.Unmarshal([]byte(outMax), &qRes); err != nil || qRes.Limit != 25 || qRes.ReturnedCount != 25 || !qRes.HasMore {
		t.Fatalf("expected 8K max limit 25 with has_more=true, got %+v err=%v", qRes, err)
	}

	outLong, err := ag.ExecuteTool("query_logs", `{"file_pattern":"api.jsonl","severities":["ERROR"]}`)
	if err != nil {
		t.Fatalf("query_logs api.jsonl: %v", err)
	}
	if err := json.Unmarshal([]byte(outLong), &qRes); err != nil || len(qRes.Records) != 1 {
		t.Fatalf("unexpected api.jsonl result: %s err=%v", outLong, err)
	}
	if got := utf8.RuneCountInString(qRes.Records[0].Message); got != 200 {
		t.Errorf("expected 8K message truncation to 200 runes, got %d", got)
	}
	if got := utf8.RuneCountInString(qRes.Records[0].RawPreview); got != 200 {
		t.Errorf("expected 8K raw_preview truncation to 200 runes, got %d", got)
	}

	ctxLineOut, err := ag.ExecuteTool("get_log_context", `{"file":"bulk.log","line_num":30,"before":25,"after":25}`)
	if err != nil {
		t.Fatalf("get_log_context line mode: %v", err)
	}
	var ctxRes struct {
		Count     int               `json:"count"`
		Truncated bool              `json:"truncated"`
		Records   []formattedRecord `json:"records"`
	}
	if err := json.Unmarshal([]byte(ctxLineOut), &ctxRes); err != nil || ctxRes.Count != 21 {
		t.Fatalf("expected 21 context lines (10+1+10) in 8K mode, got %+v err=%v", ctxRes, err)
	}

	ctxWinOut, err := ag.ExecuteTool("get_log_context", `{"timestamp":"2025-05-01T11:00:30Z","window":"1m"}`)
	if err != nil {
		t.Fatalf("get_log_context window mode: %v", err)
	}
	if err := json.Unmarshal([]byte(ctxWinOut), &ctxRes); err != nil || ctxRes.Count != 25 || !ctxRes.Truncated {
		t.Fatalf("expected 25 truncated window results in 8K mode, got %+v err=%v", ctxRes, err)
	}
}

func setupVerbose8KStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	var sb strings.Builder
	payload := strings.Repeat("verbose_detail_token_", 12)
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&sb, "2025-05-01T12:00:%02dZ ERROR worker svc=api req=req-%02d msg=%s\n", i%60, i, payload)
	}
	if err := os.WriteFile(filepath.Join(dir, "verbose.log"), []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("write verbose.log: %v", err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestRollingHistoryCompaction8K(t *testing.T) {
	st := setupVerbose8KStore(t)
	budget := config.BudgetForContextWindow(config.SmallContextWindow)

	var requests []llm.ChatRequest
	var turn atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req llm.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		requests = append(requests, req)
		n := int(turn.Add(1))
		var resp llm.ChatResponse
		switch n {
		case 1:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
				ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.FunctionCall{Name: "query_logs", Arguments: `{"limit":25,"offset":0}`}}},
			}}}}
		case 2:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
				ToolCalls: []llm.ToolCall{{ID: "c2", Type: "function", Function: llm.FunctionCall{Name: "query_logs", Arguments: `{"limit":25,"offset":15}`}}},
			}}}}
		case 3:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
				ToolCalls: []llm.ToolCall{{ID: "c3", Type: "function", Function: llm.FunctionCall{Name: "get_log_context", Arguments: `{"file":"verbose.log","line_num":20,"before":10,"after":10}`}}},
			}}}}
		default:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
				Content: "Observed errors in [verbose.log:1].",
			}}}}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:8b", APIKey: "k", Timeout: 5 * time.Second})
	ag, err := New(st, client, AgentOptions{MaxTurns: 6, ContextBudget: &budget})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := ag.Ask(context.Background(), "Summarize verbose.log errors")
	if err != nil {
		t.Fatalf("Ask failed: %v", err)
	}
	if !strings.Contains(res.Answer, "[verbose.log:1]") {
		t.Fatalf("unexpected answer: %s", res.Answer)
	}
	if len(requests) != 4 {
		t.Fatalf("expected 4 ChatCompletion calls, got %d", len(requests))
	}

	toolsBytes := estimateToolsBytes(Tools())
	for i, req := range requests {
		t.Logf("req %d: total=%d msgs=%d", i+1, estimateInputBytes(req.Messages, toolsBytes), len(req.Messages))
		for j, m := range req.Messages {
			t.Logf("  msg[%d] role=%s name=%s len=%d toolCalls=%d", j, m.Role, m.Name, len(m.Content), len(m.ToolCalls))
		}
	}
	for i, req := range requests {
		if got := estimateInputBytes(req.Messages, toolsBytes); got > budget.MaxInputBytes {
			t.Errorf("request %d exceeded 8K MaxInputBytes: got %d > %d", i+1, got, budget.MaxInputBytes)
		}
	}

	lastMsgs := requests[len(requests)-1].Messages
	compactedCount := 0
	intactLatestTool := false
	for i, m := range lastMsgs {
		if m.Role != "tool" {
			continue
		}
		if strings.Contains(m.Content, olderToolTruncatedMarker) {
			compactedCount++
		} else if i == len(lastMsgs)-1 {
			intactLatestTool = true
		}
	}
	if compactedCount == 0 {
		t.Errorf("expected at least one older tool output to be compacted in 8K mode")
	}
	if !intactLatestTool {
		t.Errorf("expected latest tool output in final request to remain intact")
	}
}

func TestOldestTurnAtomicEviction(t *testing.T) {
	st := setupTestStore(t, false)
	var requests []llm.ChatRequest
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req llm.ChatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		requests = append(requests, req)
		n := int(step.Add(1))
		var resp llm.ChatResponse
		switch n {
		case 1:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
				ToolCalls: []llm.ToolCall{{ID: "t1", Type: "function", Function: llm.FunctionCall{Name: "get_log_overview", Arguments: `{}`}}},
			}}}}
		case 2:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
				Content: "Turn 1 answer: " + strings.Repeat("detail ", 120) + "[auth.log:1].",
			}}}}
		case 3:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
				Content: "Turn 2 answer: brief reply [auth.log:2].",
			}}}}
		default:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
				Content: "Turn 3 final [auth.log:3].",
			}}}}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	budget := config.BudgetForContextWindow(config.SmallContextWindow)
	budget.MaxInputBytes = 4200

	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:8b", APIKey: "k", Timeout: 5 * time.Second})
	ag, err := New(st, client, AgentOptions{MaxTurns: 4, ContextBudget: &budget})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := ag.Ask(context.Background(), "Turn 1 question?"); err != nil {
		t.Fatalf("Turn 1 Ask: %v", err)
	}
	if _, err := ag.Ask(context.Background(), "Turn 2 question?"); err != nil {
		t.Fatalf("Turn 2 Ask: %v", err)
	}
	if _, err := ag.Ask(context.Background(), "Turn 3 current question?"); err != nil {
		t.Fatalf("Turn 3 Ask: %v", err)
	}

	finalReq := requests[len(requests)-1]
	toolsBytes := estimateToolsBytes(Tools())
	if got := estimateInputBytes(finalReq.Messages, toolsBytes); got > budget.MaxInputBytes {
		t.Fatalf("expected final request <= %d bytes after eviction, got %d", budget.MaxInputBytes, got)
	}
	if len(finalReq.Messages) < 2 || finalReq.Messages[0].Role != "system" {
		t.Fatalf("system prompt missing: %+v", finalReq.Messages)
	}
	if finalReq.Messages[1].Role != "user" {
		t.Fatalf("expected oldest remaining non-system message to be role=user (no orphaned assistant/tool), got %q", finalReq.Messages[1].Role)
	}
	last := finalReq.Messages[len(finalReq.Messages)-1]
	if last.Role != "user" || last.Content != "Turn 3 current question?" {
		t.Fatalf("expected current user turn preserved at tail, got %+v", last)
	}
	for idx, m := range finalReq.Messages {
		if m.Role == "tool" {
			t.Fatalf("expected Turn 1 tool message to be atomically evicted with Turn 1, found tool at %d", idx)
		}
		if m.Role == "user" && m.Content == "Turn 1 question?" {
			t.Fatalf("expected Turn 1 user message to be evicted")
		}
	}
}

func TestEmptyResponseAndLengthRecovery(t *testing.T) {
	t.Run("retry_succeeds", func(t *testing.T) {
		st := setupTestStore(t, false)
		var step atomic.Int32
		var reqs []llm.ChatRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req llm.ChatRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			reqs = append(reqs, req)
			n := int(step.Add(1))
			var resp llm.ChatResponse
			switch n {
			case 1:
				resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
					ToolCalls: []llm.ToolCall{{ID: "t1", Type: "function", Function: llm.FunctionCall{Name: "get_log_overview", Arguments: `{}`}}},
				}}}}
			case 2:
				resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: "Initial answer [auth.log:1]."}}}}
			case 3:
				resp = llm.ChatResponse{Choices: []llm.Choice{{
					FinishReason: "length",
					Message:      llm.Message{Role: "assistant", Content: "   "},
				}}}
			default:
				resp = llm.ChatResponse{Choices: []llm.Choice{{
					FinishReason: "stop",
					Message:      llm.Message{Role: "assistant", Content: "Recovered answer [auth.log:2]."},
				}}}
			}
			_ = json.NewEncoder(w).Encode(resp)
		}))
		defer srv.Close()

		budget := config.BudgetForContextWindow(config.SmallContextWindow)
		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:8b", APIKey: "k", Timeout: 5 * time.Second})
		ag, err := New(st, client, AgentOptions{MaxTurns: 2, ContextBudget: &budget})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := ag.Ask(context.Background(), "First question"); err != nil {
			t.Fatalf("first Ask: %v", err)
		}
		ag.maxTurns = 1
		res, err := ag.Ask(context.Background(), "Second question")
		if err != nil {
			t.Fatalf("expected recovery retry to succeed, got err: %v", err)
		}
		if res.Answer != "Recovered answer [auth.log:2]." || res.TurnsUsed != 1 {
			t.Fatalf("unexpected recovery result: %+v", res)
		}
		for _, m := range ag.History() {
			if m.Role == "assistant" && len(m.ToolCalls) == 0 && strings.TrimSpace(m.Content) == "" {
				t.Errorf("blank assistant message leaked into agent history")
			}
		}
		lastReq := reqs[len(reqs)-1]
		for _, m := range lastReq.Messages {
			if m.Role == "user" && m.Content == "First question" {
				t.Errorf("expected aggressive compaction to evict prior turn before retry")
			}
		}
	})

	t.Run("retry_fails_clean_rollback", func(t *testing.T) {
		st := setupTestStore(t, false)
		var step atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := int(step.Add(1))
			var resp llm.ChatResponse
			if n == 1 {
				resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: "Seeded turn [auth.log:1]."}}}}
			} else {
				resp = llm.ChatResponse{Choices: []llm.Choice{{
					FinishReason: "length",
					Message:      llm.Message{Role: "assistant", Content: ""},
				}}}
			}
			_ = json.NewEncoder(w).Encode(resp)
		}))
		defer srv.Close()

		budget := config.BudgetForContextWindow(config.SmallContextWindow)
		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:3b", APIKey: "k", Timeout: 5 * time.Second})
		ag, err := New(st, client, AgentOptions{MaxTurns: 3, ContextBudget: &budget})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := ag.Ask(context.Background(), "Seed question"); err != nil {
			t.Fatalf("seed Ask: %v", err)
		}
		before := ag.History()

		_, err = ag.Ask(context.Background(), "Failing question")
		if err == nil {
			t.Fatalf("expected error when retry also returns empty response")
		}
		if !strings.Contains(err.Error(), "finish_reason") || !strings.Contains(err.Error(), "/reset") {
			t.Errorf("expected actionable error mentioning finish_reason and /reset, got: %v", err)
		}
		after := ag.History()
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("expected snapshot rollback to restore exact pre-Ask history:\nbefore=%+v\nafter=%+v", before, after)
		}
	})
}

func TestFallbackToolCallExtraction(t *testing.T) {
	st := setupTestStore(t, false)

	cases := []struct {
		name         string
		firstResp    llm.Message
		wantToolCall bool
		wantTools    []string
		wantArgs     []string
		wantAnswer   string
	}{
		{
			name:         "single_xml_tool_call",
			firstResp:    llm.Message{Content: `<tool_call>{"name":"get_log_overview","arguments":{}}</tool_call>`},
			wantToolCall: true,
			wantTools:    []string{"get_log_overview"},
			wantArgs:     []string{`{}`},
		},
		{
			name:         "multiple_xml_tool_calls_with_double_encoded_and_null_args",
			firstResp:    llm.Message{Content: "<tool_call>{\"name\":\"get_log_overview\",\"arguments\":null}</tool_call>\n<tool_call>{\"name\":\"query_logs\",\"arguments\":\"{\\\"limit\\\":5}\"}</tool_call>"},
			wantToolCall: true,
			wantTools:    []string{"get_log_overview", "query_logs"},
			wantArgs:     []string{`{}`, `{"limit":5}`},
		},
		{
			name:         "tool_calls_prefix_array_with_object_args",
			firstResp:    llm.Message{Content: `[TOOL_CALLS] [{"name":"query_logs","arguments":{"severities":["ERROR"],"limit":5}}]`},
			wantToolCall: true,
			wantTools:    []string{"query_logs"},
			wantArgs:     []string{`{"limit":5,"severities":["ERROR"]}`},
		},
		{
			name:         "fenced_json_with_parameters",
			firstResp:    llm.Message{Content: markdownFence + "json\n{\"name\":\"aggregate_logs\",\"parameters\":{\"group_by\":\"severity\"}}\n" + markdownFence},
			wantToolCall: true,
			wantTools:    []string{"aggregate_logs"},
			wantArgs:     []string{`{"group_by":"severity"}`},
		},
		{
			name:         "raw_json_object",
			firstResp:    llm.Message{Content: `{"name":"get_inferred_schema","arguments":{"category":"canonical"}}`},
			wantToolCall: true,
			wantTools:    []string{"get_inferred_schema"},
			wantArgs:     []string{`{"category":"canonical"}`},
		},
		{
			name:         "native_double_encoded_args",
			firstResp:    llm.Message{ToolCalls: []llm.ToolCall{{ID: "nat_1", Function: llm.FunctionCall{Name: "query_logs", Arguments: `"{\"limit\":3}"`}}}},
			wantToolCall: true,
			wantTools:    []string{"query_logs"},
			wantArgs:     []string{`{"limit":3}`},
		},
		{
			name:         "ignore_unknown_tool_name",
			firstResp:    llm.Message{Content: `{"name":"exec_shell","arguments":{"cmd":"ls"}}`},
			wantToolCall: false,
			wantAnswer:   `{"name":"exec_shell","arguments":{"cmd":"ls"}}`,
		},
		{
			name:         "ignore_prose_with_json",
			firstResp:    llm.Message{Content: `Here is the summary {"name":"get_log_overview","status":"ok"} from [auth.log:1].`},
			wantToolCall: false,
			wantAnswer:   `Here is the summary {"name":"get_log_overview","status":"ok"} from [auth.log:1].`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var step atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := int(step.Add(1))
				var resp llm.ChatResponse
				if n == 1 {
					resp = llm.ChatResponse{Choices: []llm.Choice{{Message: tc.firstResp}}}
				} else {
					resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: "Done [auth.log:1]."}}}}
				}
				_ = json.NewEncoder(w).Encode(resp)
			}))
			defer srv.Close()

			client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:3b", APIKey: "k", Timeout: 5 * time.Second})
			ag, err := New(st, client, AgentOptions{MaxTurns: 3})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			res, err := ag.Ask(context.Background(), "Run test case")
			if err != nil {
				t.Fatalf("Ask: %v", err)
			}
			if !tc.wantToolCall {
				if res.ToolCalls != 0 || res.Answer != tc.wantAnswer {
					t.Fatalf("expected plain answer %q with 0 tool calls, got %+v", tc.wantAnswer, res)
				}
				return
			}
			if res.ToolCalls != len(tc.wantTools) {
				t.Fatalf("expected %d tool calls, got %d (%+v)", len(tc.wantTools), res.ToolCalls, res.ToolTrace)
			}
			for i, wantName := range tc.wantTools {
				if res.ToolTrace[i].Name != wantName {
					t.Errorf("tool %d name = %q, want %q", i, res.ToolTrace[i].Name, wantName)
				}
				if res.ToolTrace[i].Arguments != tc.wantArgs[i] {
					t.Errorf("tool %d args = %s, want %s", i, res.ToolTrace[i].Arguments, tc.wantArgs[i])
				}
				if res.ToolTrace[i].IsError {
					t.Errorf("tool %d unexpectedly failed: %s", i, res.ToolTrace[i].Output)
				}
			}
		})
	}
}

func TestCompactionAndTruncationEdgeCases(t *testing.T) {
	// Short tool outputs must never be expanded by compactToolOutput.
	for _, short := range []string{"{}", "ok", `{"count":0}`} {
		if got := compactToolOutput("query_logs", short); got != short {
			t.Errorf("compactToolOutput(%q) expanded to %q", short, got)
		}
	}

	// Non-positive maxBytes must return "".
	for _, n := range []int{0, -1, -100} {
		if got := truncateToMaxBytes("hello world", n, currentToolTruncatedMarker); got != "" {
			t.Errorf("truncateToMaxBytes(..., %d) = %q, want empty", n, got)
		}
	}

	// 0 < maxBytes <= len(marker) must truncate s cleanly on UTF-8 boundaries without chopping marker.
	gotSmall := truncateToMaxBytes("hello world", 5, currentToolTruncatedMarker)
	if gotSmall != "hello" || strings.Contains(gotSmall, "[truncated") {
		t.Errorf("truncateToMaxBytes(..., 5) = %q, want %q", gotSmall, "hello")
	}

	// Multi-byte UTF-8 rune larger than maxBytes returns "".
	if got := truncateToMaxBytes("ééé", 1, currentToolTruncatedMarker); got != "" {
		t.Errorf("truncateToMaxBytes(ééé, 1) = %q, want empty", got)
	}

	// Multi-byte UTF-8 boundary truncation preserves valid UTF-8 and stays <= maxBytes.
	gotUTF8 := truncateToMaxBytes("aéédef", 4, currentToolTruncatedMarker)
	if gotUTF8 != "aé" || !utf8.ValidString(gotUTF8) || len(gotUTF8) > 4 {
		t.Errorf("truncateToMaxBytes(aébcdef, 4) = %q (len=%d valid=%v), want %q", gotUTF8, len(gotUTF8), utf8.ValidString(gotUTF8), "aé")
	}
}

func TestLengthTruncatedToolCallRecovery(t *testing.T) {
	st := setupTestStore(t, false)
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(step.Add(1))
		var resp llm.ChatResponse
		switch n {
		case 1:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: "First reply [auth.log:1]."}}}}
		case 2:
			resp = llm.ChatResponse{Choices: []llm.Choice{{
				FinishReason: "length",
				Message:      llm.Message{Role: "assistant", Content: `<tool_call>{"name":"query_logs"`},
			}}}
		default:
			resp = llm.ChatResponse{Choices: []llm.Choice{{
				FinishReason: "stop",
				Message:      llm.Message{Role: "assistant", Content: "Recovered after truncated tool call [auth.log:2]."},
			}}}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	budget := config.BudgetForContextWindow(config.SmallContextWindow)
	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:3b", APIKey: "k", Timeout: 5 * time.Second})
	ag, err := New(st, client, AgentOptions{MaxTurns: 2, ContextBudget: &budget})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := ag.Ask(context.Background(), "Seed"); err != nil {
		t.Fatalf("seed Ask: %v", err)
	}
	ag.maxTurns = 1
	res, err := ag.Ask(context.Background(), "Follow-up")
	if err != nil {
		t.Fatalf("expected truncated tool call retry to succeed, got: %v", err)
	}
	if res.Answer != "Recovered after truncated tool call [auth.log:2]." || res.TurnsUsed != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestUnicodePrefixAndToolObjectValidation(t *testing.T) {
	st := setupTestStore(t, false)

	t.Run("unicode_prefix_before_xml_tool_call", func(t *testing.T) {
		var step atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := int(step.Add(1))
			var resp llm.ChatResponse
			if n == 1 {
				resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
					Content: "İK <tool_call>{\"name\":\"query_logs\",\"arguments\":{\"limit\":5}}</tool_call>",
				}}}}
			} else {
				resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: "Done [auth.log:1]."}}}}
			}
			_ = json.NewEncoder(w).Encode(resp)
		}))
		defer srv.Close()

		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:3b", APIKey: "k", Timeout: 5 * time.Second})
		ag, err := New(st, client, AgentOptions{MaxTurns: 3})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		res, err := ag.Ask(context.Background(), "Run unicode test")
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.ToolCalls != 1 || res.ToolTrace[0].Name != "query_logs" || res.ToolTrace[0].Arguments != `{"limit":5}` {
			t.Fatalf("unexpected tool trace: %+v", res.ToolTrace)
		}
	})

	t.Run("ignore_json_with_registered_name_and_unrelated_keys", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
				Content: `{"name":"query_logs","status":"ok"}`,
			}}}})
		}))
		defer srv.Close()

		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:3b", APIKey: "k", Timeout: 5 * time.Second})
		ag, err := New(st, client, AgentOptions{MaxTurns: 3})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		res, err := ag.Ask(context.Background(), "Run unrelated json test")
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.ToolCalls != 0 || res.Answer != `{"name":"query_logs","status":"ok"}` {
			t.Fatalf("expected plain text answer with 0 tool calls, got %+v", res)
		}
	})

	t.Run("native_empty_id_gets_synthetic_id", func(t *testing.T) {
		var step atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := int(step.Add(1))
			var resp llm.ChatResponse
			if n == 1 {
				resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
					ToolCalls: []llm.ToolCall{{ID: "", Function: llm.FunctionCall{Name: "get_log_overview", Arguments: ""}}},
				}}}}
			} else {
				resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: "Done [auth.log:1]."}}}}
			}
			_ = json.NewEncoder(w).Encode(resp)
		}))
		defer srv.Close()

		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "granite4.2:3b", APIKey: "k", Timeout: 5 * time.Second})
		ag, err := New(st, client, AgentOptions{MaxTurns: 3})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		res, err := ag.Ask(context.Background(), "Run empty id test")
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.ToolCalls != 1 || res.ToolTrace[0].ToolCallID != "native_call_1" {
			t.Fatalf("expected ToolCallID=native_call_1, got %+v", res.ToolTrace)
		}
	})
}

func TestContextLengthExceededAutoCompactionRecovery(t *testing.T) {
	t.Run("recovers_and_updates_budget", func(t *testing.T) {
		st := setupVerbose8KStore(t)
		var step atomic.Int32
		var reqs []llm.ChatRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req llm.ChatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			reqs = append(reqs, req)
			n := int(step.Add(1))
			switch n {
			case 1:
				_ = json.NewEncoder(w).Encode(llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
					ToolCalls: []llm.ToolCall{{ID: "q1", Type: "function", Function: llm.FunctionCall{Name: "query_logs", Arguments: `{"limit":25}`}}},
				}}}})
			case 2:
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":{"code":400,"message":"request (10334 tokens) exceeds the available context size (8192 tokens), try increasing it","type":"exceed_context_size_error","n_prompt_tokens":10334,"n_ctx":8192}}`)
			default:
				_ = json.NewEncoder(w).Encode(llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
					Content: "Recovered after compaction [verbose.log:1].",
				}}}})
			}
		}))
		defer srv.Close()

		// Start with default 64K budget (e.g. if /v1/models reported n_ctx_train: 131072).
		budget := config.BudgetForContextWindow(config.DefaultContextWindow)
		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "llama-model", APIKey: "k", Timeout: 5 * time.Second})
		ag, err := New(st, client, AgentOptions{MaxTurns: 2, ContextBudget: &budget})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		res, err := ag.Ask(context.Background(), "Summarize verbose.log errors")
		if err != nil {
			t.Fatalf("expected auto-compaction retry to succeed, got err: %v", err)
		}
		if res.Answer != "Recovered after compaction [verbose.log:1]." || res.TurnsUsed != 2 {
			t.Fatalf("unexpected Ask result: %+v", res)
		}
		if ag.budget.ContextWindow != 8192 {
			t.Fatalf("expected agent budget ContextWindow updated to 8192, got %d", ag.budget.ContextWindow)
		}
		if len(reqs) != 3 {
			t.Fatalf("expected 3 ChatCompletion requests (turn1, overflow400, retry), got %d", len(reqs))
		}
		toolsBytes := estimateToolsBytes(Tools())
		beforeBytes := estimateInputBytes(reqs[1].Messages, toolsBytes)
		afterBytes := estimateInputBytes(reqs[2].Messages, toolsBytes)
		if afterBytes >= beforeBytes {
			t.Fatalf("expected retry request bytes (%d) < failed request bytes (%d)", afterBytes, beforeBytes)
		}
	})

	t.Run("fails_twice_clean_rollback", func(t *testing.T) {
		st := setupTestStore(t, false)
		var step atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := int(step.Add(1))
			if n == 1 {
				_ = json.NewEncoder(w).Encode(llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
					Content: "Seeded reply [auth.log:1].",
				}}}})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":400,"message":"request (10334 tokens) exceeds the available context size (8192 tokens), try increasing it","type":"exceed_context_size_error","n_prompt_tokens":10334,"n_ctx":8192}}`)
		}))
		defer srv.Close()

		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "llama-model", APIKey: "k", Timeout: 5 * time.Second})
		ag, err := New(st, client, AgentOptions{MaxTurns: 3})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := ag.Ask(context.Background(), "Seed question"); err != nil {
			t.Fatalf("seed Ask: %v", err)
		}
		before := ag.History()

		_, err = ag.Ask(context.Background(), "Overflow question")
		var ctxErr *llm.ContextLengthExceededError
		if !errors.As(err, &ctxErr) {
			t.Fatalf("expected *llm.ContextLengthExceededError, got %T: %v", err, err)
		}
		if ctxErr.PromptTokens != 10334 || ctxErr.ContextWindow != 8192 {
			t.Fatalf("unexpected ContextLengthExceededError: %+v", ctxErr)
		}
		after := ag.History()
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("expected history rollback to exact pre-turn snapshot:\nbefore=%+v\nafter=%+v", before, after)
		}
	})
}

func TestAgentEVTX_AllToolsAndCitations(t *testing.T) {
	dir := t.TempDir()
	evtxtest.WriteSampleEVTX(t, dir, "Security.evtx")

	authTS := evtxtest.DefaultT2.Add(2 * time.Second).UTC().Format(time.RFC3339)
	authLine := fmt.Sprintf("<38>1 %s linux01 sshd 2222 - - Failed password for bob from 10.0.0.55\n", authTS)
	if err := os.WriteFile(filepath.Join(dir, "auth.log"), []byte(authLine), 0o644); err != nil {
		t.Fatalf("write auth.log: %v", err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	client := llm.NewClient(config.Config{BaseURL: "http://127.0.0.1:1"})
	ag, err := New(st, client)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// 1. get_log_overview
	ovOut, err := ag.ExecuteTool("get_log_overview", "{}")
	if err != nil {
		t.Fatalf("get_log_overview: %v", err)
	}
	var ov struct {
		TotalFiles   int            `json:"total_files"`
		TotalLines   int            `json:"total_lines"`
		FormatCounts map[string]int `json:"format_counts"`
		Files        []struct {
			RelPath   string `json:"rel_path"`
			Format    string `json:"format"`
			LineCount int    `json:"line_count"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(ovOut), &ov); err != nil {
		t.Fatalf("unmarshal overview: %v\n%s", err, ovOut)
	}
	if ov.TotalFiles != 2 || ov.TotalLines != 4 || ov.FormatCounts[parser.FormatEVTX] != 1 {
		t.Fatalf("unexpected overview counts: %+v", ov)
	}
	var sawEVTX, sawAuth bool
	for _, f := range ov.Files {
		if f.RelPath == "Security.evtx" && f.Format == parser.FormatEVTX && f.LineCount == 3 {
			sawEVTX = true
		}
		if f.RelPath == "auth.log" && f.LineCount == 1 {
			sawAuth = true
		}
	}
	if !sawEVTX || !sawAuth {
		t.Fatalf("overview missing expected files: %+v", ov.Files)
	}

	// 2. get_inferred_schema
	scOut, err := ag.ExecuteTool("get_inferred_schema", `{"category":"dynamic"}`)
	if err != nil {
		t.Fatalf("get_inferred_schema: %v", err)
	}
	var rep schema.SchemaReport
	if err := json.Unmarshal([]byte(scOut), &rep); err != nil {
		t.Fatalf("unmarshal schema: %v\n%s", err, scOut)
	}
	dynSeen := make(map[string]bool, len(rep.DynamicFields))
	for _, f := range rep.DynamicFields {
		dynSeen[f.Name] = true
	}
	for _, want := range []string{"event_id", "keywords", "TargetUserName", "IpAddress"} {
		if !dynSeen[want] {
			t.Fatalf("schema dynamic_fields missing %q: %+v", want, rep.DynamicFields)
		}
	}

	// 3. query_logs
	qOut, err := ag.ExecuteTool("query_logs", `{"field_equals":{"event_id":"4625"},"field_contains":{"keywords":"Audit Failure"}}`)
	if err != nil {
		t.Fatalf("query_logs: %v", err)
	}
	var qRes struct {
		TotalMatches  int               `json:"total_matches"`
		ReturnedCount int               `json:"returned_count"`
		Records       []formattedRecord `json:"records"`
	}
	if err := json.Unmarshal([]byte(qOut), &qRes); err != nil {
		t.Fatalf("unmarshal query_logs: %v\n%s", err, qOut)
	}
	if qRes.TotalMatches != 1 || qRes.ReturnedCount != 1 {
		t.Fatalf("expected 1 match for event_id=4625 & Audit Failure, got %+v", qRes)
	}
	rec := qRes.Records[0]
	if rec.Citation != "[Security.evtx:2]" {
		t.Fatalf("expected citation [Security.evtx:2], got %q", rec.Citation)
	}
	if !strings.Contains(qOut, "bob") || !strings.Contains(qOut, "10.0.0.55") {
		t.Fatalf("expected bob and 10.0.0.55 in query_logs output: %s", qOut)
	}

	// 4. aggregate_logs
	aggIDOut, err := ag.ExecuteTool("aggregate_logs", `{"group_by":"field:event_id","file_pattern":"*.evtx"}`)
	if err != nil {
		t.Fatalf("aggregate_logs event_id: %v", err)
	}
	var aggRes struct {
		GroupBy      string                  `json:"group_by"`
		TotalMatched int                     `json:"total_matched"`
		Buckets      []store.AggregateBucket `json:"buckets"`
	}
	if err := json.Unmarshal([]byte(aggIDOut), &aggRes); err != nil {
		t.Fatalf("unmarshal aggregate event_id: %v\n%s", err, aggIDOut)
	}
	if aggRes.TotalMatched != 3 || len(aggRes.Buckets) != 3 {
		t.Fatalf("expected 3 event_id buckets totaling 3, got %+v", aggRes)
	}

	aggKWOut, err := ag.ExecuteTool("aggregate_logs", `{"group_by":"field:keywords","file_pattern":"*.evtx"}`)
	if err != nil {
		t.Fatalf("aggregate_logs keywords: %v", err)
	}
	if err := json.Unmarshal([]byte(aggKWOut), &aggRes); err != nil {
		t.Fatalf("unmarshal aggregate keywords: %v\n%s", err, aggKWOut)
	}
	kwBuckets := make(map[string]int, len(aggRes.Buckets))
	for _, b := range aggRes.Buckets {
		kwBuckets[b.Key] = b.Count
	}
	if len(aggRes.Buckets) == 0 || !strings.Contains(aggKWOut, "Audit Failure") || !strings.Contains(aggKWOut, "Audit Success") {
		t.Fatalf("expected Audit Failure and Audit Success in keywords buckets, got %v (%s)", kwBuckets, aggKWOut)
	}

	// 5. get_log_context (line-range mode & cross-file UTC window correlation)
	ctxLineOut, err := ag.ExecuteTool("get_log_context", `{"file":"Security.evtx","line_num":2,"before":1,"after":1}`)
	if err != nil {
		t.Fatalf("get_log_context line mode: %v", err)
	}
	var ctxRes struct {
		Target  *formattedRecord  `json:"target"`
		Count   int               `json:"count"`
		Records []formattedRecord `json:"records"`
	}
	if err := json.Unmarshal([]byte(ctxLineOut), &ctxRes); err != nil {
		t.Fatalf("unmarshal line context: %v\n%s", err, ctxLineOut)
	}
	if ctxRes.Target == nil || ctxRes.Target.Citation != "[Security.evtx:2]" || ctxRes.Count != 3 {
		t.Fatalf("unexpected line context: %+v", ctxRes)
	}

	ctxWinArgs := fmt.Sprintf(`{"timestamp":%q,"window":"5s"}`, evtxtest.DefaultT2.Format(time.RFC3339))
	ctxWinOut, err := ag.ExecuteTool("get_log_context", ctxWinArgs)
	if err != nil {
		t.Fatalf("get_log_context window mode: %v", err)
	}
	if err := json.Unmarshal([]byte(ctxWinOut), &ctxRes); err != nil {
		t.Fatalf("unmarshal window context: %v\n%s", err, ctxWinOut)
	}
	if ctxRes.Count != 2 {
		t.Fatalf("expected 2 correlated records in +-5s window, got %d (%s)", ctxRes.Count, ctxWinOut)
	}
	if ctxRes.Records[0].Citation != "[Security.evtx:2]" || ctxRes.Records[1].Citation != "[auth.log:1]" {
		t.Fatalf("unexpected correlated citations: %+v", ctxRes.Records)
	}

	// 6. End-to-end Agent.Ask against mock OpenAI server
	var turn atomic.Int32
	var sawToolResult atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req llm.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		n := turn.Add(1)
		if n == 1 {
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{
				ID: "evtx-1",
				Choices: []llm.Choice{{
					FinishReason: "tool_calls",
					Message: llm.Message{
						Role: "assistant",
						ToolCalls: []llm.ToolCall{{
							ID:   "tc_evtx_1",
							Type: "function",
							Function: llm.FunctionCall{
								Name:      "query_logs",
								Arguments: `{"field_equals":{"event_id":"4625"}}`,
							},
						}},
					},
				}},
			})
			return
		}
		for _, m := range req.Messages {
			if m.Role == "tool" && strings.Contains(m.Content, "[Security.evtx:2]") && strings.Contains(m.Content, "bob") && strings.Contains(m.Content, "10.0.0.55") {
				sawToolResult.Store(true)
			}
		}
		_ = json.NewEncoder(w).Encode(llm.ChatResponse{
			ID: "evtx-2",
			Choices: []llm.Choice{{
				FinishReason: "stop",
				Message: llm.Message{
					Role:    "assistant",
					Content: "User bob failed logon from 10.0.0.55 (Event ID 4625) at [Security.evtx:2].",
				},
			}},
		})
	}))
	defer srv.Close()

	askClient := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
	askAg, err := New(st, askClient)
	if err != nil {
		t.Fatalf("New askAg: %v", err)
	}
	res, err := askAg.Ask(context.Background(), "Which user failed logon?")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if !sawToolResult.Load() {
		t.Fatalf("mock LLM did not receive expected [Security.evtx:2] tool result")
	}
	if res.TurnsUsed != 2 || res.ToolCalls != 1 || !strings.Contains(res.Answer, "[Security.evtx:2]") {
		t.Fatalf("unexpected Ask result: %+v", res)
	}
}

func TestAgentAskLifecycleEvents(t *testing.T) {
	st := setupTestStore(t, false)
	var turn atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if turn.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{
				ID: "ev-1",
				Choices: []llm.Choice{{
					FinishReason: "tool_calls",
					Message: llm.Message{
						Role: "assistant",
						ToolCalls: []llm.ToolCall{{
							ID:       "tc_ev_1",
							Type:     "function",
							Function: llm.FunctionCall{Name: "get_log_overview", Arguments: "{}"},
						}},
					},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(llm.ChatResponse{
			ID: "ev-2",
			Choices: []llm.Choice{{
				FinishReason: "stop",
				Message:      llm.Message{Role: "assistant", Content: "Auth failure observed at [auth.log:2]."},
			}},
		})
	}))
	defer srv.Close()

	var events []AgentEvent
	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
	ag, err := New(st, client, AgentOptions{OnEvent: func(ev AgentEvent) { events = append(events, ev) }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := ag.Ask(context.Background(), "Summarize auth failures")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if res.TurnsUsed != 2 || res.ToolCalls != 1 {
		t.Fatalf("unexpected AnswerResult: %+v", res)
	}
	wantTypes := []AgentEventType{EventLLMStart, EventToolStart, EventToolEnd, EventLLMStart, EventComplete}
	if len(events) != len(wantTypes) {
		t.Fatalf("got %d events (%+v), want %d", len(events), events, len(wantTypes))
	}
	for i, want := range wantTypes {
		if events[i].Type != want || events[i].Timestamp.IsZero() {
			t.Fatalf("event[%d] = %+v, want type %q with non-zero timestamp", i, events[i], want)
		}
	}
	if events[0].Turn != 1 || events[1].Turn != 1 || events[2].Turn != 1 || events[3].Turn != 2 || events[4].Turn != 2 {
		t.Fatalf("unexpected event turns: %+v", events)
	}
	if events[1].ToolName != "get_log_overview" || events[1].Arguments != "{}" {
		t.Fatalf("unexpected EventToolStart: %+v", events[1])
	}
	if events[2].ToolName != "get_log_overview" || events[2].IsError {
		t.Fatalf("unexpected EventToolEnd: %+v", events[2])
	}
	if events[4].IsError || events[4].Message == "" {
		t.Fatalf("unexpected EventComplete: %+v", events[4])
	}
}

func TestAgentAskOnEventNilBackwardsCompatible(t *testing.T) {
	st := setupTestStore(t, false)
	var turn atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if turn.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{
				ID: "nil-1",
				Choices: []llm.Choice{{
					FinishReason: "tool_calls",
					Message: llm.Message{
						Role: "assistant",
						ToolCalls: []llm.ToolCall{{
							ID:       "tc_nil_1",
							Type:     "function",
							Function: llm.FunctionCall{Name: "get_log_overview", Arguments: "{}"},
						}},
					},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(llm.ChatResponse{
			ID: "nil-2",
			Choices: []llm.Choice{{
				FinishReason: "stop",
				Message:      llm.Message{Role: "assistant", Content: "Done [auth.log:1]."},
			}},
		})
	}))
	defer srv.Close()

	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
	ag, err := New(st, client, AgentOptions{OnEvent: nil})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := ag.Ask(context.Background(), "Check logs")
	if err != nil {
		t.Fatalf("Ask with nil OnEvent: %v", err)
	}
	if res.TurnsUsed != 2 || res.ToolCalls != 1 || res.Answer != "Done [auth.log:1]." {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestAgentAskContextCancelEmitsErrorAndRollsBack(t *testing.T) {
	st := setupTestStore(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if reqCount.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{
				ID: "ok-1",
				Choices: []llm.Choice{{
					FinishReason: "stop",
					Message:      llm.Message{Role: "assistant", Content: "First answer [auth.log:1]."},
				}},
			})
			return
		}
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()

	var events []AgentEvent
	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
	ag, err := New(st, client, AgentOptions{OnEvent: func(ev AgentEvent) { events = append(events, ev) }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := ag.Ask(context.Background(), "First question"); err != nil {
		t.Fatalf("initial Ask: %v", err)
	}
	histBeforeCancel := ag.History()
	events = nil

	if _, err = ag.Ask(ctx, "Cancelled question"); err == nil {
		t.Fatal("expected error on cancelled context, got nil")
	}
	histAfterCancel := ag.History()
	if len(histAfterCancel) != len(histBeforeCancel) {
		t.Fatalf("history changed after rollback: got %d, want %d", len(histAfterCancel), len(histBeforeCancel))
	}
	for _, m := range histAfterCancel {
		if strings.Contains(m.Content, "Cancelled question") {
			t.Fatalf("uncommitted user message remained in history: %+v", m)
		}
	}
	if len(events) != 2 || events[0].Type != EventLLMStart || events[1].Type != EventError {
		t.Fatalf("expected [EventLLMStart, EventError], got %+v", events)
	}
	if !events[1].IsError || events[1].Message == "" || events[1].Timestamp.IsZero() {
		t.Fatalf("unexpected EventError: %+v", events[1])
	}
}

func TestAgentAskToolErrorEvent(t *testing.T) {
	st := setupTestStore(t, false)
	var turn atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if turn.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{
				ID: "terr-1",
				Choices: []llm.Choice{{
					FinishReason: "tool_calls",
					Message: llm.Message{
						Role: "assistant",
						ToolCalls: []llm.ToolCall{{
							ID:       "tc_bad",
							Type:     "function",
							Function: llm.FunctionCall{Name: "query_logs", Arguments: `{"regex":"[unclosed"}`},
						}},
					},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(llm.ChatResponse{
			ID: "terr-2",
			Choices: []llm.Choice{{
				FinishReason: "stop",
				Message:      llm.Message{Role: "assistant", Content: "Handled invalid regex [auth.log:1]."},
			}},
		})
	}))
	defer srv.Close()

	var events []AgentEvent
	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
	ag, err := New(st, client, AgentOptions{OnEvent: func(ev AgentEvent) { events = append(events, ev) }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	res, err := ag.Ask(context.Background(), "Trigger tool error")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if res.TurnsUsed != 2 || len(res.ToolTrace) != 1 || !res.ToolTrace[0].IsError {
		t.Fatalf("expected 1 failed tool trace, got %+v", res)
	}
	if len(events) != 5 || events[2].Type != EventToolEnd || !events[2].IsError || events[2].ToolName != "query_logs" {
		t.Fatalf("expected EventToolEnd with IsError=true at index 2, got %+v", events)
	}
	if events[4].Type != EventComplete || events[4].IsError {
		t.Fatalf("expected EventComplete at index 4, got %+v", events[4])
	}
}

func TestAgentAskEmptyQuestionAndMaxTurnsEvents(t *testing.T) {
	st := setupTestStore(t, false)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(llm.ChatResponse{
			ID: "loop-1",
			Choices: []llm.Choice{{
				FinishReason: "tool_calls",
				Message: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:       "tc_loop",
						Type:     "function",
						Function: llm.FunctionCall{Name: "get_log_overview", Arguments: "{}"},
					}},
				},
			}},
		})
	}))
	defer srv.Close()

	var events []AgentEvent
	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
	ag, err := New(st, client, AgentOptions{
		MaxTurns: 1,
		OnEvent:  func(ev AgentEvent) { events = append(events, ev) },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := ag.Ask(context.Background(), "   "); err == nil {
		t.Fatal("expected error for empty question")
	}
	if len(events) != 1 || events[0].Type != EventError || !events[0].IsError || events[0].Message == "" {
		t.Fatalf("expected [EventError] for empty question, got %+v", events)
	}

	events = nil
	if _, err := ag.Ask(context.Background(), "Loop forever"); err == nil {
		t.Fatal("expected error for max turns exhaustion")
	}
	want := []AgentEventType{EventLLMStart, EventToolStart, EventToolEnd, EventError}
	if len(events) != len(want) {
		t.Fatalf("got %d events (%+v), want %d", len(events), events, len(want))
	}
	for i, w := range want {
		if events[i].Type != w {
			t.Fatalf("event[%d].Type = %q, want %q", i, events[i].Type, w)
		}
	}
	if !events[3].IsError || !strings.Contains(events[3].Message, "maximum tool-calling turns") {
		t.Fatalf("unexpected max-turns EventError: %+v", events[3])
	}
	if len(ag.History()) != 1 {
		t.Fatalf("expected history rolled back to system prompt, got len=%d", len(ag.History()))
	}
}

func TestAgentAskMidBatchContextCancel(t *testing.T) {
	st := setupTestStore(t, false)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(llm.ChatResponse{
			ID: "batch-1",
			Choices: []llm.Choice{{
				FinishReason: "tool_calls",
				Message: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{
						{ID: "tc_1", Type: "function", Function: llm.FunctionCall{Name: "get_log_overview", Arguments: "{}"}},
						{ID: "tc_2", Type: "function", Function: llm.FunctionCall{Name: "get_inferred_schema", Arguments: `{"category":"all"}`}},
					},
				},
			}},
		})
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var events []AgentEvent
	client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
	ag, err := New(st, client, AgentOptions{
		OnEvent: func(ev AgentEvent) {
			events = append(events, ev)
			if ev.Type == EventToolEnd && ev.ToolName == "get_log_overview" {
				cancel()
			}
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	_, err = ag.Ask(ctx, "Cancel mid-batch")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	want := []AgentEventType{EventLLMStart, EventToolStart, EventToolEnd, EventError}
	if len(events) != len(want) {
		t.Fatalf("expected second tool call skipped; got %d events (%+v)", len(events), events)
	}
	for i, w := range want {
		if events[i].Type != w {
			t.Fatalf("event[%d].Type = %q, want %q", i, events[i].Type, w)
		}
	}
	if !events[3].IsError || events[3].Message == "" {
		t.Fatalf("unexpected EventError: %+v", events[3])
	}
	if len(ag.History()) != 1 {
		t.Fatalf("expected history rolled back to system prompt, got len=%d", len(ag.History()))
	}
}

func TestAgentAskStreaming(t *testing.T) {
	t.Run("stream_true_tool_call_and_token_deltas", func(t *testing.T) {
		st := setupTestStore(t, false)
		var turn atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req llm.ChatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode req: %v", err)
			}
			if !req.Stream {
				t.Fatalf("expected req.Stream=true when AgentOptions.Stream=true")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			n := turn.Add(1)
			if n == 1 {
				fmt.Fprint(w, "data: {\"id\":\"s-1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"tool_calls\":[{\"index\":0,\"id\":\"tc_stream_1\",\"type\":\"function\",\"function\":{\"name\":\"get_log_overview\",\"arguments\":\"{\" }}]}}]}\n\n")
				fmt.Fprint(w, "data: {\"id\":\"s-1\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
				return
			}
			fmt.Fprint(w, "data: {\"id\":\"s-2\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Auth \"}}]}\n\n")
			fmt.Fprint(w, "data: {\"id\":\"s-2\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"failed at \"}}]}\n\n")
			fmt.Fprint(w, "data: {\"id\":\"s-2\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"[auth.log:2].\"},\"finish_reason\":\"stop\"}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer srv.Close()

		var events []AgentEvent
		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
		ag, err := New(st, client, AgentOptions{
			Stream: true,
			OnEvent: func(ev AgentEvent) {
				events = append(events, ev)
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		res, err := ag.Ask(context.Background(), "Summarize failures")
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.TurnsUsed != 2 || res.ToolCalls != 1 || res.Answer != "Auth failed at [auth.log:2]." {
			t.Fatalf("unexpected streaming AnswerResult: %+v", res)
		}

		wantTypes := []AgentEventType{
			EventLLMStart,
			EventToolStart,
			EventToolEnd,
			EventLLMStart,
			EventTokenDelta,
			EventTokenDelta,
			EventTokenDelta,
			EventComplete,
		}
		if len(events) != len(wantTypes) {
			t.Fatalf("got %d events (%+v), want %d", len(events), events, len(wantTypes))
		}
		for i, want := range wantTypes {
			if events[i].Type != want {
				t.Fatalf("event[%d].Type = %q, want %q", i, events[i].Type, want)
			}
		}
		var streamed strings.Builder
		for _, ev := range events {
			if ev.Type == EventTokenDelta {
				if ev.Turn != 2 {
					t.Fatalf("expected EventTokenDelta Turn=2, got %d", ev.Turn)
				}
				streamed.WriteString(ev.Message)
			}
		}
		if streamed.String() != "Auth failed at [auth.log:2]." {
			t.Fatalf("reassembled EventTokenDelta = %q, want %q", streamed.String(), "Auth failed at [auth.log:2].")
		}
	})

	t.Run("stream_false_uses_non_streaming", func(t *testing.T) {
		st := setupTestStore(t, false)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req llm.ChatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode req: %v", err)
			}
			if req.Stream {
				t.Fatalf("expected req.Stream=false when AgentOptions.Stream=false")
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{
				ID: "ns-1",
				Choices: []llm.Choice{{
					FinishReason: "stop",
					Message:      llm.Message{Role: "assistant", Content: "Non-streamed [auth.log:1]."},
				}},
			})
		}))
		defer srv.Close()

		var events []AgentEvent
		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
		ag, err := New(st, client, AgentOptions{
			Stream: false,
			OnEvent: func(ev AgentEvent) {
				events = append(events, ev)
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		res, err := ag.Ask(context.Background(), "Check auth")
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.Answer != "Non-streamed [auth.log:1]." {
			t.Fatalf("unexpected Answer: %q", res.Answer)
		}
		for _, ev := range events {
			if ev.Type == EventTokenDelta {
				t.Fatalf("unexpected EventTokenDelta when Stream=false: %+v", ev)
			}
		}

		// Also verify Stream=true with OnEvent=nil falls back to non-streaming ChatCompletion.
		agNoCallback, err := New(st, client, AgentOptions{Stream: true, OnEvent: nil})
		if err != nil {
			t.Fatalf("New(OnEvent=nil): %v", err)
		}
		res2, err := agNoCallback.Ask(context.Background(), "Check auth again")
		if err != nil {
			t.Fatalf("Ask(OnEvent=nil): %v", err)
		}
		if res2.Answer != "Non-streamed [auth.log:1]." {
			t.Fatalf("unexpected Answer with OnEvent=nil: %q", res2.Answer)
		}
	})

	t.Run("stream_context_length_exceeded_retry_and_fallback_tool_call", func(t *testing.T) {
		st := setupTestStore(t, false)
		var call atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			n := call.Add(1)
			switch n {
			case 1:
				// Mid-stream ContextLengthExceededError on HTTP 200 SSE triggers compaction retry.
				fmt.Fprint(w, "data: {\"error\":{\"code\":400,\"message\":\"request (10500 tokens) exceeds the available context size (8192 tokens)\",\"type\":\"exceed_context_size_error\",\"n_prompt_tokens\":10500,\"n_ctx\":8192}}\n\n")
			case 2:
				// Streamed fallback XML tool_call content.
				fmt.Fprint(w, "data: {\"id\":\"fb-1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"<tool_call>{\" }}]}\n\n")
				fmt.Fprint(w, "data: {\"id\":\"fb-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"\\\"name\\\":\\\"get_log_overview\\\",\\\"arguments\\\":{}}</tool_call>\"},\"finish_reason\":\"stop\"}]}\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
			default:
				fmt.Fprint(w, "data: {\"id\":\"fb-2\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Recovered [auth.log:1].\"},\"finish_reason\":\"stop\"}]}\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
			}
		}))
		defer srv.Close()

		var events []AgentEvent
		client := llm.NewClient(config.Config{BaseURL: srv.URL, Model: "test"})
		ag, err := New(st, client, AgentOptions{
			Stream: true,
			OnEvent: func(ev AgentEvent) {
				events = append(events, ev)
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		res, err := ag.Ask(context.Background(), "Recover and summarize")
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if res.TurnsUsed != 2 || res.ToolCalls != 1 || res.Answer != "Recovered [auth.log:1]." {
			t.Fatalf("unexpected AnswerResult: %+v", res)
		}
		if call.Load() != 3 {
			t.Fatalf("expected 3 server calls (overflow retry + fallback tool call + final answer), got %d", call.Load())
		}
		var sawToolStart, sawComplete bool
		for _, ev := range events {
			if ev.Type == EventToolStart && ev.ToolName == "get_log_overview" {
				sawToolStart = true
			}
			if ev.Type == EventComplete {
				sawComplete = true
			}
		}
		if !sawToolStart || !sawComplete {
			t.Fatalf("expected EventToolStart and EventComplete, got %+v", events)
		}
	})
}

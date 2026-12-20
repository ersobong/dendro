package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ersobong/dendro/internal/agent"
	"github.com/ersobong/dendro/internal/config"
	"github.com/ersobong/dendro/internal/evtxtest"
	"github.com/ersobong/dendro/internal/llm"
	"github.com/ersobong/dendro/internal/parser"
	"github.com/ersobong/dendro/internal/schema"
	"github.com/ersobong/dendro/internal/store"
)

// helper to run CLI and capture outputs
func runCLI(t *testing.T, args []string, stdin io.Reader) (string, string, error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	err := Run(context.Background(), args, stdin, &outBuf, &errBuf)
	return outBuf.String(), errBuf.String(), err
}

func runCLIWithLoopback(t *testing.T, args []string, stdin io.Reader, loopbackFn func(string) bool) (string, string, error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	err := runWithLoopbackCheck(context.Background(), args, stdin, &outBuf, &errBuf, loopbackFn)
	return outBuf.String(), errBuf.String(), err
}

// Test inspect command with no-llm flag and human output
func TestInspectNoLLMHuman(t *testing.T) {
	tests := [][]string{{"inspect", "../../testdata/mixed", "--no-llm"}, {"inspect", "--no-llm", "../../testdata/mixed"}}
	for _, args := range tests {
		out, errOut, err := runCLI(t, args, nil)
		if err != nil {
			t.Fatalf("cli.Run returned error: %v", err)
		}
		if errOut != "" {
			t.Fatalf("stderr should be empty, got: %s", errOut)
		}
		if !strings.Contains(out, "Overview:") || !strings.Contains(out, "Files:") || !strings.Contains(out, "Canonical Fields:") || !strings.Contains(out, "Dynamic Fields:") {
			t.Fatalf("output missing expected sections: %s", out)
		}
	}
}

// Test inspect command with no-llm flag and JSON output
func TestInspectNoLLMJSON(t *testing.T) {
	out, errOut, err := runCLI(t, []string{"inspect", "../../testdata/mixed", "--no-llm", "--json"}, nil)
	if err != nil {
		t.Fatalf("cli.Run returned error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("stderr should be empty, got: %s", errOut)
	}
	var resp struct {
		Overview interface{} `json:"overview"`
		Schema   interface{} `json:"schema"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("failed to unmarshal JSON output: %v", err)
	}
	if resp.Overview == nil || resp.Schema == nil {
		t.Fatalf("JSON output missing overview or schema: %s", out)
	}
}

// Test inspect command with LLM enrichment via mock server
func TestInspectWithLLMEnrichment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: `{"x_trace_id":{"inferred_meaning":"Distributed request trace identifier","semantic_type":"trace_id","confidence":"high","evidence":"tr-9042"}}`}}}}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	args := []string{"inspect", "../../testdata/mixed", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model"}
	out, errOut, err := runCLI(t, args, nil)
	if err != nil {
		t.Fatalf("cli.Run returned error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("stderr should be empty, got: %s", errOut)
	}
	if !strings.Contains(out, "inferred_by: llm") {
		t.Fatalf("output missing enriched field indicator: %s", out)
	}
}

// Test inspect command with LLM enrichment and JSON output
func TestInspectWithLLMEnrichmentJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: `{"x_trace_id":{"inferred_meaning":"Distributed request trace identifier","semantic_type":"trace_id","confidence":"high","evidence":"tr-9042"}}`}}}}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	args := []string{"inspect", "../../testdata/mixed", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model", "--json"}
	out, errOut, err := runCLI(t, args, nil)
	if err != nil {
		t.Fatalf("cli.Run returned error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("stderr should be empty, got: %s", errOut)
	}
	var resp struct {
		Overview interface{} `json:"overview"`
		Schema   interface{} `json:"schema"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("failed to unmarshal JSON output: %v", err)
	}
	schemaMap, ok := resp.Schema.(map[string]interface{})
	if !ok {
		t.Fatalf("schema not a map: %v", resp.Schema)
	}
	dyn, ok := schemaMap["dynamic_fields"].([]interface{})
	if !ok || len(dyn) == 0 {
		t.Fatalf("dynamic_fields missing or empty: %v", schemaMap["dynamic_fields"])
	}
	found := false
	for _, f := range dyn {
		m, ok := f.(map[string]interface{})
		if !ok {
			continue
		}
		if val, ok := m["inferred_by"]; ok && val == "llm" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("no field with inferred_by llm found: %v", dyn)
	}
}

// Test inspect graceful degradation when LLM server is unreachable
func TestInspectGracefulDegradation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close()

	args := []string{"inspect", "../../testdata/mixed", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model"}
	out, errOut, err := runCLI(t, args, nil)
	if err != nil {
		t.Fatalf("cli.Run returned error: %v", err)
	}
	if !strings.Contains(errOut, "warning: LLM schema enrichment failed") {
		t.Fatalf("stderr should contain warning, got: %s", errOut)
	}
	if !strings.Contains(out, "Overview:") {
		t.Fatalf("stdout missing overview after degradation: %s", out)
	}
}

// Test ask command with tool-calling mock server
func TestAskToolCalling(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		var req llm.ChatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		turn := int(calls.Add(1))
		var resp llm.ChatResponse
		switch turn {
		case 1:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{ToolCalls: []llm.ToolCall{{ID: "tc1", Type: "function", Function: llm.FunctionCall{Name: "get_log_overview", Arguments: "{}"}}, {ID: "tc2", Type: "function", Function: llm.FunctionCall{Name: "get_inferred_schema", Arguments: "{\"category\":\"all\"}"}}}}}}}
		case 2:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{ToolCalls: []llm.ToolCall{{ID: "tc3", Type: "function", Function: llm.FunctionCall{Name: "query_logs", Arguments: "{\"severities\":[\"ERROR\"]}"}}, {ID: "tc4", Type: "function", Function: llm.FunctionCall{Name: "get_log_context", Arguments: "{\"timestamp\":\"2026-11-27T18:15:06Z\",\"window\":\"2s\"}"}}}}}}}
		default:
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: "Repeated failed auth from 203.0.113.45 at [auth.log:2], followed by DB timeout for tr-9042 at [api_server.jsonl:7] and 504 at [gateway.log:8]."}}}}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	args := []string{"ask", "../../testdata/mixed", "Why did requests fail?", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model"}
	out, errOut, err := runCLI(t, args, nil)
	if err != nil {
		t.Fatalf("cli.Run returned error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("stderr should be empty, got: %s", errOut)
	}
	if !strings.Contains(out, "[auth.log:2]") || !strings.Contains(out, "[gateway.log:8]") {
		t.Fatalf("output missing citations: %s", out)
	}

	// JSON output
	calls.Store(0)
	argsJSON := []string{"ask", "../../testdata/mixed", "Why did requests fail?", "--json", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model"}
	outJSON, errOutJSON, err := runCLI(t, argsJSON, nil)
	if err != nil {
		t.Fatalf("cli.Run returned error: %v", err)
	}
	if errOutJSON != "" {
		t.Fatalf("stderr should be empty, got: %s", errOutJSON)
	}
	var res agent.AnswerResult
	if err := json.Unmarshal([]byte(outJSON), &res); err != nil {
		t.Fatalf("failed to unmarshal JSON answer: %v", err)
	}
	if res.TurnsUsed < 2 || res.ToolCalls < 1 || !strings.Contains(res.Answer, "[auth.log:2]") {
		t.Fatalf("answer result missing expected fields: %+v", res)
	}
}

// Test chat REPL with scripted input
func TestChatREPL(t *testing.T) {
	var requests [][]llm.Message

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		var req llm.ChatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		requests = append(requests, req.Messages)
		var resp llm.ChatResponse
		if len(requests) == 1 {
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: "Trace tr-9042 hit upstream timeout at [gateway.log:8]."}}}}
		} else {
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: "Auth failures came from 203.0.113.45 at [auth.log:2]."}}}}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	input := strings.NewReader("/help\n/files\n/overview\n/schema\n/model\nWhat happened with tr-9042?\n/reset\nWhat about auth.log?\n/quit\n")
	args := []string{"chat", "../../testdata/mixed", "--base-url", srv.URL, "--api-key", "super-secret-test-key", "--model", "test-model"}
	out, errOut, err := runCLI(t, args, input)
	if err != nil {
		t.Fatalf("cli.Run returned error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("stderr should be empty, got: %s", errOut)
	}
	if strings.Contains(out, "super-secret-test-key") || strings.Contains(errOut, "super-secret-test-key") {
		t.Fatalf("output leaked API key: %s", out)
	}
	expected := []string{
		"/quit",
		"api_server.jsonl",
		"gateway.log",
		"auth.log",
		"Total files: 3",
		"Total lines: 29",
		"Levels:",
		"Canonical Fields:",
		"Dynamic Fields:",
		"x_trace_id",
		"req_dur_ms",
		srv.URL,
		"test-model",
		"Trace tr-9042 hit upstream timeout at [gateway.log:8].",
		"History reset.",
		"Auth failures came from 203.0.113.45 at [auth.log:2].",
	}
	for _, exp := range expected {
		if !strings.Contains(out, exp) {
			t.Fatalf("output missing expected substring %q:\n%s", exp, out)
		}
	}
	if len(requests) != 2 {
		t.Fatalf("expected 2 LLM requests, got %d", len(requests))
	}
	if len(requests[1]) != 2 || requests[1][0].Role != "system" || requests[1][1].Role != "user" || requests[1][1].Content != "What about auth.log?" {
		t.Fatalf("expected /reset to clear prior turns, got messages on request 2: %+v", requests[1])
	}
}

// Test error cases
func TestErrorCases(t *testing.T) {
	// no args
	_, _, err := runCLI(t, []string{}, nil)
	if err == nil {
		t.Fatalf("expected error for no args")
	}
	// unknown subcommand
	_, _, err = runCLI(t, []string{"foo"}, nil)
	if err == nil {
		t.Fatalf("expected error for unknown subcommand")
	}
	// inspect missing path
	_, _, err = runCLI(t, []string{"inspect"}, nil)
	if err == nil {
		t.Fatalf("expected error for inspect missing path")
	}
	// ask missing question
	_, _, err = runCLI(t, []string{"ask", "../../testdata/mixed"}, nil)
	if err == nil {
		t.Fatalf("expected error for ask missing question")
	}
	// ask with --no-llm
	_, _, err = runCLI(t, []string{"ask", "../../testdata/mixed", "q", "--no-llm"}, nil)
	if err == nil {
		t.Fatalf("expected error for ask with --no-llm")
	}
	// chat with --no-llm
	_, _, err = runCLI(t, []string{"chat", "../../testdata/mixed", "--no-llm"}, nil)
	if err == nil {
		t.Fatalf("expected error for chat with --no-llm")
	}
	// help flag
	out, _, err := runCLI(t, []string{"--help"}, nil)
	if err != nil {
		t.Fatalf("--help returned error: %v", err)
	}
	if !strings.Contains(out, "Usage:") {
		t.Fatalf("--help output missing usage: %s", out)
	}
	// -h flag
	out, _, err = runCLI(t, []string{"-h"}, nil)
	if err != nil {
		t.Fatalf("-h returned error: %v", err)
	}
	if !strings.Contains(out, "Usage:") {
		t.Fatalf("-h output missing usage: %s", out)
	}
	// version flag
	out, _, err = runCLI(t, []string{"--version"}, nil)
	if err != nil {
		t.Fatalf("--version returned error: %v", err)
	}
	if strings.TrimSpace(out) != FormatVersion(CurrentBuildInfo()) {
		t.Fatalf("--version output incorrect: %s", out)
	}
}

func TestAskContextWindow8192Propagation(t *testing.T) {
	dir := t.TempDir()
	var sb strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&sb, "2026-11-27T18:15:%02dZ INFO app line %d\n", i, i)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.log"), []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("write app.log: %v", err)
	}

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		var req llm.ChatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		turn := int(calls.Add(1))
		var resp llm.ChatResponse
		if turn == 1 {
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
				ToolCalls: []llm.ToolCall{{ID: "tc1", Type: "function", Function: llm.FunctionCall{Name: "query_logs", Arguments: `{}`}}},
			}}}}
		} else {
			resp = llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{
				Content: "Found 15 lines [app.log:1].",
			}}}}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	args := []string{"ask", dir, "List logs", "--context-window", "8192", "--json", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model"}
	out, errOut, err := runCLI(t, args, nil)
	if err != nil {
		t.Fatalf("cli.Run returned error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("stderr should be empty, got: %s", errOut)
	}
	var res agent.AnswerResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal AnswerResult: %v", err)
	}
	if len(res.ToolTrace) != 1 {
		t.Fatalf("expected 1 tool trace entry, got %d", len(res.ToolTrace))
	}
	var qOut struct {
		TotalMatches  int  `json:"total_matches"`
		ReturnedCount int  `json:"returned_count"`
		Limit         int  `json:"limit"`
		HasMore       bool `json:"has_more"`
	}
	if err := json.Unmarshal([]byte(res.ToolTrace[0].Output), &qOut); err != nil {
		t.Fatalf("unmarshal tool output: %v", err)
	}
	if qOut.TotalMatches != 20 || qOut.Limit != 15 || qOut.ReturnedCount != 15 || !qOut.HasMore {
		t.Fatalf("expected 8K query_logs budget (limit=15, returned=15, has_more=true), got %+v", qOut)
	}
}

func TestVersionOutputInjected(t *testing.T) {
	origVer, origBuild, origBranch, origCommit, origDate := Version, BuildNumber, Branch, Commit, BuildDate
	t.Cleanup(func() {
		Version, BuildNumber, Branch, Commit, BuildDate = origVer, origBuild, origBranch, origCommit, origDate
	})

	Version = "v1.2.3"
	BuildNumber = "42"
	Branch = ""
	Commit = "abc1234"
	BuildDate = "2026-12-03T12:00:00Z"

	want := "dendro v1.2.3 (build 42, commit abc1234, built 2026-12-03T12:00:00Z)"
	for _, args := range [][]string{{"--version"}, {"version"}} {
		out, errOut, err := runCLI(t, args, nil)
		if err != nil {
			t.Fatalf("%v returned error: %v", args, err)
		}
		if errOut != "" {
			t.Fatalf("%v unexpected stderr: %s", args, errOut)
		}
		if strings.TrimSpace(out) != want {
			t.Fatalf("%v output = %q, want %q", args, strings.TrimSpace(out), want)
		}
	}

	Branch = "feat/test"
	wantWithBranch := "dendro v1.2.3 (build 42, branch feat/test, commit abc1234, built 2026-12-03T12:00:00Z)"
	for _, args := range [][]string{{"--version"}, {"version"}} {
		out, errOut, err := runCLI(t, args, nil)
		if err != nil {
			t.Fatalf("%v with branch returned error: %v", args, err)
		}
		if errOut != "" {
			t.Fatalf("%v with branch unexpected stderr: %s", args, errOut)
		}
		if strings.TrimSpace(out) != wantWithBranch {
			t.Fatalf("%v with branch output = %q, want %q", args, strings.TrimSpace(out), wantWithBranch)
		}
	}
}

func TestVersionJSONOutput(t *testing.T) {
	origVer, origBuild, origBranch, origCommit, origDate := Version, BuildNumber, Branch, Commit, BuildDate
	t.Cleanup(func() {
		Version, BuildNumber, Branch, Commit, BuildDate = origVer, origBuild, origBranch, origCommit, origDate
	})

	Version = "v1.2.3"
	BuildNumber = "99"
	Branch = ""
	Commit = "deadbee"
	BuildDate = "2026-12-03T00:00:00Z"

	for _, args := range [][]string{
		{"--version", "--json"},
		{"version", "--json"},
		{"--version", "--json", "--config", "/nonexistent/dendro.json"},
	} {
		out, errOut, err := runCLI(t, args, nil)
		if err != nil {
			t.Fatalf("%v returned error: %v", args, err)
		}
		if errOut != "" {
			t.Fatalf("%v unexpected stderr: %s", args, errOut)
		}
		var raw map[string]string
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			t.Fatalf("%v invalid JSON: %v\n%s", args, err, out)
		}
		for _, k := range []string{"version", "build", "commit", "build_date", "go_version"} {
			if _, ok := raw[k]; !ok {
				t.Fatalf("%v JSON missing key %q: %s", args, k, out)
			}
		}
		if _, ok := raw["branch"]; ok {
			t.Fatalf("%v JSON should omit empty branch key: %s", args, out)
		}
		var meta BuildMetadata
		if err := json.Unmarshal([]byte(out), &meta); err != nil {
			t.Fatalf("%v unmarshal BuildMetadata: %v", args, err)
		}
		if meta.Version != "v1.2.3" || meta.Build != "99" || meta.Branch != "" || meta.Commit != "deadbee" || meta.BuildDate != "2026-12-03T00:00:00Z" || meta.GoVersion == "" {
			t.Fatalf("%v metadata mismatch: %+v", args, meta)
		}
	}

	Branch = "main"
	out, errOut, err := runCLI(t, []string{"--version", "--json"}, nil)
	if err != nil {
		t.Fatalf("--version --json with branch returned error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("--version --json with branch unexpected stderr: %s", errOut)
	}
	var rawWithBranch map[string]string
	if err := json.Unmarshal([]byte(out), &rawWithBranch); err != nil {
		t.Fatalf("invalid JSON with branch: %v\n%s", err, out)
	}
	if rawWithBranch["branch"] != "main" {
		t.Fatalf("expected JSON branch=\"main\", got %q (%s)", rawWithBranch["branch"], out)
	}
	var metaWithBranch BuildMetadata
	if err := json.Unmarshal([]byte(out), &metaWithBranch); err != nil {
		t.Fatalf("unmarshal BuildMetadata with branch: %v", err)
	}
	if metaWithBranch.Branch != "main" {
		t.Fatalf("expected BuildMetadata.Branch=\"main\", got %+v", metaWithBranch)
	}
}

func TestCurrentBuildInfoFallbacks(t *testing.T) {
	origVer, origBuild, origBranch, origCommit, origDate := Version, BuildNumber, Branch, Commit, BuildDate
	origRead := readBuildInfo
	t.Cleanup(func() {
		Version, BuildNumber, Branch, Commit, BuildDate = origVer, origBuild, origBranch, origCommit, origDate
		readBuildInfo = origRead
	})

	wantEmbedded := strings.TrimSpace(embeddedVersion)
	if wantEmbedded != "v0.3.0" {
		t.Fatalf("embeddedVersion = %q, want %q", wantEmbedded, "v0.3.0")
	}

	// 1. Clean VCS revision + time (no explicit Version, (devel) module version -> embedded fallback)
	Version = ""
	BuildNumber = "local"
	Branch = ""
	Commit = ""
	BuildDate = ""
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{
			GoVersion: "go1.25.0",
			Main:      debug.Module{Version: "(devel)"},
			Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "1234567890abcdef"},
				{Key: "vcs.time", Value: "2026-12-03T01:02:03Z"},
				{Key: "vcs.modified", Value: "false"},
			},
		}, true
	}
	meta := CurrentBuildInfo()
	if meta.Version != wantEmbedded || meta.Commit != "1234567" || meta.BuildDate != "2026-12-03T01:02:03Z" || meta.GoVersion != "go1.25.0" || meta.Branch != "" {
		t.Fatalf("clean VCS fallback mismatch: %+v", meta)
	}

	// 2a. Dirty VCS revision (vcs.modified after vcs.revision)
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{
			GoVersion: "go1.25.0",
			Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "fedcba9876543210"},
				{Key: "vcs.modified", Value: "true"},
			},
		}, true
	}
	meta = CurrentBuildInfo()
	if meta.Commit != "fedcba9-dirty" {
		t.Fatalf("dirty VCS fallback (after) mismatch: got %q, want %q", meta.Commit, "fedcba9-dirty")
	}

	// 2b. Dirty VCS revision (vcs.modified before vcs.revision)
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{
			GoVersion: "go1.25.0",
			Settings: []debug.BuildSetting{
				{Key: "vcs.modified", Value: "true"},
				{Key: "vcs.revision", Value: "fedcba9876543210"},
			},
		}, true
	}
	meta = CurrentBuildInfo()
	if meta.Commit != "fedcba9-dirty" {
		t.Fatalf("dirty VCS fallback (before) mismatch: got %q, want %q", meta.Commit, "fedcba9-dirty")
	}

	// 2c. Explicit Commit is NOT suffixed with -dirty even when vcs.modified == "true"
	Commit = "deadbee"
	meta = CurrentBuildInfo()
	if meta.Commit != "deadbee" {
		t.Fatalf("explicit Commit with vcs.modified=true mismatch: got %q, want %q", meta.Commit, "deadbee")
	}

	// 3. No build info + blank Version/BuildNumber -> Layer 3 embedded VERSION fallback
	Version = "   "
	BuildNumber = ""
	Branch = "  "
	Commit = ""
	BuildDate = ""
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return nil, false
	}
	meta = CurrentBuildInfo()
	if meta.Version != wantEmbedded || meta.Build != "local" || meta.Branch != "" || meta.Commit != "unknown" || meta.BuildDate != "unknown" {
		t.Fatalf("missing BuildInfo fallback mismatch: %+v", meta)
	}

	// 4. Layer 2: Empty ldflags Version + stamped info.Main.Version (e.g. go install @v0.3.0)
	Version = ""
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{
			GoVersion: "go1.26.0",
			Main:      debug.Module{Version: "v0.3.0"},
		}, true
	}
	meta = CurrentBuildInfo()
	if meta.Version != "v0.3.0" {
		t.Fatalf("Layer 2 info.Main.Version mismatch: got %q, want %q", meta.Version, "v0.3.0")
	}

	// 5. Layer 1: Explicit ldflags Version overrides info.Main.Version and embedded VERSION
	Version = "v1.4.0-rc.1"
	Branch = "  main  "
	meta = CurrentBuildInfo()
	if meta.Version != "v1.4.0-rc.1" || meta.Branch != "main" {
		t.Fatalf("Layer 1 ldflags override mismatch: got %+v", meta)
	}
}

func TestChatBannerAndSlashVersion(t *testing.T) {
	origVer, origBuild, origBranch, origCommit, origDate := Version, BuildNumber, Branch, Commit, BuildDate
	t.Cleanup(func() {
		Version, BuildNumber, Branch, Commit, BuildDate = origVer, origBuild, origBranch, origCommit, origDate
	})

	Version = "v0.2.0"
	BuildNumber = "77"
	Branch = ""
	Commit = "deadbee"
	BuildDate = "2026-12-03T00:00:00Z"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	input := strings.NewReader("/help\n/version\n/quit\n")
	args := []string{"chat", "../../testdata/mixed", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model"}
	out, errOut, err := runCLI(t, args, input)
	if err != nil {
		t.Fatalf("chat returned error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("unexpected stderr: %s", errOut)
	}
	for _, want := range []string{
		"Dendro chat session (v0.2.0, build 77, commit deadbee)",
		"/version",
		"dendro v0.2.0 (build 77, commit deadbee, built 2026-12-03T00:00:00Z)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("chat output missing %q:\n%s", want, out)
		}
	}

	Branch = "feat/test"
	outBranch, errOutBranch, err := runCLI(t, args, strings.NewReader("/version\n/quit\n"))
	if err != nil {
		t.Fatalf("chat with branch returned error: %v", err)
	}
	if errOutBranch != "" {
		t.Fatalf("unexpected stderr with branch: %s", errOutBranch)
	}
	for _, want := range []string{
		"Dendro chat session (v0.2.0, build 77, branch feat/test, commit deadbee)",
		"dendro v0.2.0 (build 77, branch feat/test, commit deadbee, built 2026-12-03T00:00:00Z)",
	} {
		if !strings.Contains(outBranch, want) {
			t.Fatalf("chat output with branch missing %q:\n%s", want, outBranch)
		}
	}
}

func TestInspectEVTX_DeterministicAndJSON(t *testing.T) {
	dir := t.TempDir()
	evtxPath := evtxtest.WriteSampleEVTX(t, dir, "Security.evtx")

	out, errOut, err := runCLI(t, []string{"inspect", evtxPath, "--no-llm"}, nil)
	if err != nil {
		t.Fatalf("cli.Run inspect --no-llm returned error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("stderr should be empty, got: %s", errOut)
	}
	for _, want := range []string{"evtx", "event_id", "keywords", "TargetUserName"} {
		if !strings.Contains(out, want) {
			t.Fatalf("inspect text output missing %q:\n%s", want, out)
		}
	}

	outJSON, errOutJSON, err := runCLI(t, []string{"inspect", evtxPath, "--no-llm", "--json"}, nil)
	if err != nil {
		t.Fatalf("cli.Run inspect --no-llm --json returned error: %v", err)
	}
	if errOutJSON != "" {
		t.Fatalf("stderr should be empty, got: %s", errOutJSON)
	}
	var resp struct {
		Overview store.OverviewReport `json:"overview"`
		Schema   schema.SchemaReport  `json:"schema"`
	}
	if err := json.Unmarshal([]byte(outJSON), &resp); err != nil {
		t.Fatalf("failed to unmarshal inspect JSON: %v\n%s", err, outJSON)
	}
	if resp.Overview.TotalFiles != 1 || resp.Overview.TotalLines != 3 || resp.Overview.FormatCounts[parser.FormatEVTX] != 1 {
		t.Fatalf("unexpected EVTX overview: %+v", resp.Overview)
	}
	if len(resp.Overview.Files) != 1 || resp.Overview.Files[0].Format != parser.FormatEVTX || resp.Overview.Files[0].LineCount != 3 {
		t.Fatalf("unexpected EVTX file overview: %+v", resp.Overview.Files)
	}
	dynSeen := make(map[string]bool, len(resp.Schema.DynamicFields))
	for _, f := range resp.Schema.DynamicFields {
		dynSeen[f.Name] = true
	}
	for _, want := range []string{"event_id", "keywords", "TargetUserName", "IpAddress"} {
		if !dynSeen[want] {
			t.Fatalf("inspect JSON schema dynamic_fields missing %q: %+v", want, resp.Schema.DynamicFields)
		}
	}
}

func TestAskEVTX_EndToEnd(t *testing.T) {
	dir := t.TempDir()
	evtxPath := evtxtest.WriteSampleEVTX(t, dir, "Security.evtx")

	var turn atomic.Int32
	var sawToolResult atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		var req llm.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		n := turn.Add(1)
		if n == 1 {
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{
				ID: "cli-evtx-1",
				Choices: []llm.Choice{{
					FinishReason: "tool_calls",
					Message: llm.Message{
						Role: "assistant",
						ToolCalls: []llm.ToolCall{{
							ID:   "tc_cli_evtx_1",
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
			if m.Role == "tool" && strings.Contains(m.Content, "[Security.evtx:2]") && strings.Contains(m.Content, "Audit Failure") {
				sawToolResult.Store(true)
			}
		}
		_ = json.NewEncoder(w).Encode(llm.ChatResponse{
			ID: "cli-evtx-2",
			Choices: []llm.Choice{{
				FinishReason: "stop",
				Message: llm.Message{
					Role:    "assistant",
					Content: "User bob failed logon (Event ID 4625, Audit Failure) from 10.0.0.55 at [Security.evtx:2].",
				},
			}},
		})
	}))
	defer srv.Close()

	args := []string{"ask", evtxPath, "Which user failed logon?", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model"}
	out, errOut, err := runCLI(t, args, nil)
	if err != nil {
		t.Fatalf("cli.Run ask returned error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("stderr should be empty, got: %s", errOut)
	}
	if !sawToolResult.Load() {
		t.Fatalf("mock server did not receive expected tool result containing [Security.evtx:2] and Audit Failure")
	}
	if !strings.Contains(out, "[Security.evtx:2]") || !strings.Contains(out, "bob") {
		t.Fatalf("ask output missing expected citation or user: %s", out)
	}
}

func TestStreamAndNoStreamCLIFlags(t *testing.T) {
	// --help documents --stream and --no-stream
	helpOut, _, err := runCLI(t, []string{"--help"}, nil)
	if err != nil {
		t.Fatalf("--help failed: %v", err)
	}
	if !strings.Contains(helpOut, "--stream") || !strings.Contains(helpOut, "--no-stream") {
		t.Fatalf("--help missing --stream / --no-stream:\n%s", helpOut)
	}

	// ask and plain chat keep non-streaming ChatCompletion (req.Stream == false) even with --stream
	var sawStreamTrue atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		var req llm.ChatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Stream {
			sawStreamTrue.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(llm.ChatResponse{
			Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "Answer [auth.log:1]."}}},
		})
	}))
	defer srv.Close()

	// ask with default config (Stream=true in config, but ask stays non-streaming)
	out, errOut, err := runCLI(t, []string{"ask", "../../testdata/mixed", "Check", "--base-url", srv.URL, "--api-key", "k", "--model", "m"}, nil)
	if err != nil || errOut != "" || !strings.Contains(out, "[auth.log:1]") {
		t.Fatalf("ask failed: err=%v stderr=%q out=%q", err, errOut, out)
	}
	if sawStreamTrue.Load() {
		t.Fatal("expected dendro ask to use non-streaming ChatCompletion (req.Stream=false)")
	}

	// chat --plain --no-stream and chat --plain --stream both parse cleanly
	for _, flag := range []string{"--no-stream", "--stream"} {
		out, errOut, err = runCLI(t, []string{"chat", "../../testdata/mixed", "--plain", flag, "--base-url", srv.URL, "--api-key", "k", "--model", "m"}, strings.NewReader("Check\n/quit\n"))
		if err != nil || errOut != "" || !strings.Contains(out, "[auth.log:1]") {
			t.Fatalf("chat %s failed: err=%v stderr=%q out=%q", flag, err, errOut, out)
		}
	}
	if sawStreamTrue.Load() {
		t.Fatal("expected plain REPL chat to use non-streaming ChatCompletion (req.Stream=false)")
	}
}

func clearInitProviderEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"DENDRO_BASE_URL", "OPENAI_BASE_URL",
		"DENDRO_MODEL", "OPENAI_MODEL",
		"DENDRO_API_KEY", "OPENAI_API_KEY",
		"DENDRO_TIMEOUT_SECONDS", "DENDRO_MAX_TURNS",
		"DENDRO_CONTEXT_WINDOW", "OPENAI_CONTEXT_WINDOW",
		"DENDRO_STREAM",
	} {
		t.Setenv(k, "")
	}
}

func TestInitCommand(t *testing.T) {
	t.Run("interactive_discovery_numbered_selection_and_local_write", func(t *testing.T) {
		clearInitProviderEnv(t)
		t.Setenv("HOME", t.TempDir())
		workDir := t.TempDir()
		t.Chdir(workDir)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/models" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"llama3.2:latest","context_length":8192},{"id":"qwen2.5-coder:7b"}]}`)
		}))
		defer srv.Close()

		// Enter base URL, then select model 2.
		stdin := strings.NewReader(srv.URL + "/\n2\n")
		out, errOut, err := runCLI(t, []string{"init", "--local"}, stdin)
		if err != nil {
			t.Fatalf("init --local failed: %v (stderr=%q)", err, errOut)
		}
		if errOut != "" {
			t.Fatalf("unexpected stderr: %q", errOut)
		}
		for _, want := range []string{
			"Ollama:",
			"Foundry Local:",
			"1. llama3.2:latest (context_window: 8192)",
			"2. qwen2.5-coder:7b",
			"qwen2.5-coder:7b",
			"Next step: dendro chat <path>",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("init output missing %q:\n%s", want, out)
			}
		}

		localCfgPath := filepath.Join(workDir, ".dendro.json")
		raw, err := os.ReadFile(localCfgPath)
		if err != nil {
			t.Fatalf("failed to read %s: %v", localCfgPath, err)
		}
		var fc config.FileConfig
		if err := json.Unmarshal(raw, &fc); err != nil {
			t.Fatalf("invalid written JSON: %v\n%s", err, string(raw))
		}
		if fc.BaseURL != srv.URL || fc.Model != "qwen2.5-coder:7b" || fc.APIKey != config.DefaultAPIKey {
			t.Fatalf("unexpected written FileConfig: %+v", fc)
		}
		if fc.Stream == nil || !*fc.Stream {
			t.Fatalf("expected stream=true by default, got %v", fc.Stream)
		}
	})

	t.Run("interactive_config_flag_and_custom_model_and_overwrite_prompt", func(t *testing.T) {
		clearInitProviderEnv(t)
		t.Setenv("HOME", t.TempDir())
		cfgPath := filepath.Join(t.TempDir(), "nested", "custom.json")

		var modelReqs atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			modelReqs.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"m1"}]}`)
		}))
		defer srv.Close()

		// Write custom model name via interactive prompt.
		out, errOut, err := runCLI(t, []string{"init", "--config", cfgPath, "--base-url", srv.URL}, strings.NewReader("custom-model-v1\n"))
		if err != nil {
			t.Fatalf("init --config failed: %v (stderr=%q)", err, errOut)
		}
		if !strings.Contains(out, "custom-model-v1") {
			t.Fatalf("expected custom model in output: %s", out)
		}

		// Decline overwrite up front (including unrecognized reply re-prompt) -> aborts cleanly BEFORE hitting /models.
		reqsBeforeAbort := modelReqs.Load()
		out, _, err = runCLI(t, []string{"init", "--config", cfgPath, "--base-url", srv.URL}, strings.NewReader("maybe\nn\n"))
		if err != nil {
			t.Fatalf("expected clean abort when overwrite declined, got %v", err)
		}
		if !strings.Contains(out, "Please answer y or n.") || !strings.Contains(out, "Aborted") {
			t.Fatalf("expected re-prompt and Aborted message, got %s", out)
		}
		if modelReqs.Load() != reqsBeforeAbort {
			t.Fatalf("expected early overwrite abort without querying /models (got %d -> %d)", reqsBeforeAbort, modelReqs.Load())
		}
		raw, _ := os.ReadFile(cfgPath)
		if !strings.Contains(string(raw), "custom-model-v1") {
			t.Fatalf("expected original config to remain unchanged, got %s", string(raw))
		}

		// Decline overwrite with --json emits valid JSON with aborted=true on stdout without querying /models.
		abortOut, abortErrOut, err := runCLI(t, []string{"init", "--config", cfgPath, "--json", "--base-url", srv.URL}, strings.NewReader("n\n"))
		if err != nil {
			t.Fatalf("expected clean JSON abort when overwrite declined, got %v (stderr=%q)", err, abortErrOut)
		}
		if modelReqs.Load() != reqsBeforeAbort {
			t.Fatalf("expected early --json overwrite abort without querying /models")
		}
		var abortParsed struct {
			Aborted bool   `json:"aborted"`
			Path    string `json:"path"`
		}
		if err := json.Unmarshal([]byte(abortOut), &abortParsed); err != nil {
			t.Fatalf("expected valid JSON on --json overwrite abort, got %v\nout=%s", err, abortOut)
		}
		if !abortParsed.Aborted || abortParsed.Path != cfgPath {
			t.Fatalf("unexpected abort JSON payload: %+v", abortParsed)
		}

		// Accept overwrite (with unrecognized reply re-prompt first) -> updates model.
		out, _, err = runCLI(t, []string{"init", "--config", cfgPath, "--base-url", srv.URL}, strings.NewReader("maybe\ny\n1\n"))
		if err != nil {
			t.Fatalf("expected accepted overwrite to succeed, got %v", err)
		}
		if !strings.Contains(out, "Please answer y or n.") {
			t.Fatalf("expected re-prompt message, got %s", out)
		}
		raw, _ = os.ReadFile(cfgPath)
		if !strings.Contains(string(raw), `"model": "m1"`) {
			t.Fatalf("expected overwritten config with m1, got %s", string(raw))
		}
	})

	t.Run("yes_mode_picks_first_model_and_enforces_force_and_repairs_malformed_config", func(t *testing.T) {
		clearInitProviderEnv(t)
		t.Setenv("HOME", t.TempDir())
		workDir := t.TempDir()
		t.Chdir(workDir)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"first-model"},{"id":"second-model"}]}`)
		}))
		defer srv.Close()

		// Malformed pre-existing .dendro.json must not block init.
		localCfgPath := filepath.Join(workDir, ".dendro.json")
		if err := os.WriteFile(localCfgPath, []byte(`{malformed json`), 0o600); err != nil {
			t.Fatalf("write malformed config: %v", err)
		}

		// Without --force, --yes must fail with guidance.
		_, _, err := runCLI(t, []string{"init", "--local", "--yes", "--base-url", srv.URL}, nil)
		if err == nil || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("expected --force error on existing file in --yes mode, got %v", err)
		}

		// With --force, --yes succeeds and repairs malformed .dendro.json.
		out, errOut, err := runCLI(t, []string{
			"init", "--local", "--yes", "--force",
			"--base-url", srv.URL + "/",
			"--no-stream",
			"--timeout", "45s",
			"--max-turns", "6",
			"--context-window", "8192",
		}, nil)
		if err != nil {
			t.Fatalf("init --yes --force failed: %v (stderr=%q)", err, errOut)
		}
		if errOut != "" {
			t.Fatalf("unexpected stderr: %q", errOut)
		}
		if !strings.Contains(out, "first-model") {
			t.Fatalf("expected first-model in output: %s", out)
		}

		cfg, err := config.LoadFromDir(workDir, config.FlagOverrides{})
		if err != nil {
			t.Fatalf("LoadFromDir after repair failed: %v", err)
		}
		if cfg.BaseURL != srv.URL || cfg.Model != "first-model" || cfg.Stream || cfg.Timeout.Seconds() != 45 || cfg.MaxTurns != 6 || cfg.ContextWindow != 8192 {
			t.Fatalf("unexpected repaired config: %+v", cfg)
		}
	})

	t.Run("loopback_vs_non_loopback_api_key_security_and_json_redaction", func(t *testing.T) {
		// Verify isLoopbackURL directly.
		for _, tc := range []struct {
			url  string
			want bool
		}{
			{"http://localhost:11434/v1", true},
			{"http://LOCALHOST:11434/v1", true},
			{"http://localhost.:11434/v1", true},
			{"http://127.0.0.1:1234/v1", true},
			{"http://127.0.0.2:1234/v1", true},
			{"http://[::1]:8080/v1", true},
			{"http://[::ffff:127.0.0.1]:8080/v1", true},
			{"https://api.openai.com/v1", false},
			{"http://192.0.2.10:8080/v1", false},
		} {
			if got := isLoopbackURL(tc.url); got != tc.want {
				t.Fatalf("isLoopbackURL(%q) = %v, want %v", tc.url, got, tc.want)
			}
		}

		var nonLoopback = func(string) bool { return false }

		var sawAuth string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sawAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"remote-model"}]}`)
		}))
		defer srv.Close()

		// 1. --yes mode with DENDRO_API_KEY env var on remote host:
		// uses env key for /models auth, MUST NOT write env key to plaintext JSON.
		clearInitProviderEnv(t)
		t.Setenv("DENDRO_API_KEY", "env-secret-do-not-write")
		cfgEnvPath := filepath.Join(t.TempDir(), "remote-env.json")
		out, errOut, err := runCLIWithLoopback(t, []string{"init", "--config", cfgEnvPath, "--yes", "--json", "--base-url", srv.URL}, nil, nonLoopback)
		if err != nil {
			t.Fatalf("init remote env --yes --json failed: %v (stderr=%q)", err, errOut)
		}
		if sawAuth != "Bearer env-secret-do-not-write" {
			t.Fatalf("expected env key sent to /models, got %q", sawAuth)
		}
		raw, err := os.ReadFile(cfgEnvPath)
		if err != nil {
			t.Fatalf("read remote-env.json: %v", err)
		}
		if strings.Contains(string(raw), "env-secret-do-not-write") || strings.Contains(string(raw), `"api_key"`) {
			t.Fatalf("env API key leaked into config JSON:\n%s", string(raw))
		}
		if strings.Contains(out, "env-secret-do-not-write") {
			t.Fatalf("env API key leaked into --json stdout:\n%s", out)
		}

		// 2. --yes mode with explicit --api-key on remote host:
		// writes key to file (0600) AND redacts api_key in --json stdout.
		clearInitProviderEnv(t)
		cfgFlagPath := filepath.Join(t.TempDir(), "remote-flag.json")
		out, errOut, err = runCLIWithLoopback(t, []string{"init", "--config", cfgFlagPath, "--yes", "--json", "--base-url", srv.URL, "--api-key", "explicit-secret-key"}, nil, nonLoopback)
		if err != nil {
			t.Fatalf("init remote --api-key --yes --json failed: %v (stderr=%q)", err, errOut)
		}
		if strings.Contains(out, "explicit-secret-key") || strings.Contains(errOut, "explicit-secret-key") {
			t.Fatalf("explicit API key leaked into stdout/stderr:\nout=%s\nerr=%s", out, errOut)
		}
		if !strings.Contains(errOut, "unencrypted http://") || !strings.Contains(errOut, "plaintext") {
			t.Fatalf("expected unencrypted http:// and plaintext warnings on stderr, got %q", errOut)
		}
		var parsed initJSONOutput
		if err := json.Unmarshal([]byte(out), &parsed); err != nil {
			t.Fatalf("unmarshal init --json failed: %v\n%s", err, out)
		}
		if parsed.APIKey != "[REDACTED]" || parsed.Model != "remote-model" {
			t.Fatalf("expected redacted api_key in --json output, got %+v", parsed)
		}
		raw, _ = os.ReadFile(cfgFlagPath)
		if !strings.Contains(string(raw), "explicit-secret-key") {
			t.Fatalf("expected explicit --api-key written to file, got %s", string(raw))
		}

		// 3. Interactive mode on remote host: prompts for key, warns on plaintext, and omits when user accepts default [Y/n].
		clearInitProviderEnv(t)
		cfgInteractivePath := filepath.Join(t.TempDir(), "remote-interactive.json")
		out, _, err = runCLIWithLoopback(t, []string{"init", "--config", cfgInteractivePath, "--base-url", srv.URL}, strings.NewReader("interactive-secret\n1\ny\n"), nonLoopback)
		if err != nil {
			t.Fatalf("init interactive remote failed: %v", err)
		}
		if !strings.Contains(out, "Warning: storing an API key in plaintext on disk is discouraged") {
			t.Fatalf("expected plaintext API key warning, got:\n%s", out)
		}
		raw, _ = os.ReadFile(cfgInteractivePath)
		if strings.Contains(string(raw), "interactive-secret") {
			t.Fatalf("expected api_key omitted when user chose to omit, got:\n%s", string(raw))
		}
	})

	t.Run("http_401_and_invalid_url_and_empty_models_and_model_warning", func(t *testing.T) {
		clearInitProviderEnv(t)
		t.Setenv("HOME", t.TempDir())

		// 1. HTTP 401 and HTTP 403 actionable error + runtimeAPIKey redaction.
		for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			srvAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
				fmt.Fprint(w, "rejected key: super-secret-runtime-key")
			}))
			_, _, err := runCLI(t, []string{"init", "--yes", "--base-url", srvAuth.URL, "--api-key", "super-secret-runtime-key"}, nil)
			srvAuth.Close()
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d", code)) || !strings.Contains(err.Error(), "--api-key") || !strings.Contains(err.Error(), "DENDRO_API_KEY") {
				t.Fatalf("expected actionable %d error, got %v", code, err)
			}
			if strings.Contains(err.Error(), "super-secret-runtime-key") {
				t.Fatalf("error leaked runtimeAPIKey: %v", err)
			}
			if !strings.Contains(err.Error(), "[REDACTED]") {
				t.Fatalf("expected [REDACTED] in error message, got %v", err)
			}
		}

		// 2. Invalid URL rejection (including credentials, queries, fragments).
		for _, badURL := range []string{
			"ftp://localhost:11434/v1",
			"not-a-url",
			"http:///v1",
			"   ",
			"https://user:pass@example.com/v1",
			"https://example.com/v1?api-version=1",
			"https://example.com/v1#frag",
		} {
			_, _, err := runCLI(t, []string{"init", "--yes", "--base-url", badURL}, nil)
			if err == nil {
				t.Fatalf("expected invalid URL error for %q", badURL)
			}
		}

		// 3. Empty /models list: --yes fails clearly, interactive falls back to manual model prompt.
		srvEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[]}`)
		}))
		defer srvEmpty.Close()

		_, _, err := runCLI(t, []string{"init", "--yes", "--base-url", srvEmpty.URL}, nil)
		if err == nil || !strings.Contains(err.Error(), "no models returned") {
			t.Fatalf("expected empty models error in --yes mode, got %v", err)
		}

		manualPath := filepath.Join(t.TempDir(), "manual.json")
		out, _, err := runCLI(t, []string{"init", "--config", manualPath, "--base-url", srvEmpty.URL}, strings.NewReader("phi-4-mini\n"))
		if err != nil {
			t.Fatalf("expected interactive manual model fallback to succeed, got %v", err)
		}
		if !strings.Contains(out, "phi-4-mini") {
			t.Fatalf("expected phi-4-mini in output: %s", out)
		}

		// 4. --model override not in discovered list warns on stderr without failing.
		srvModels := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"known-model"}]}`)
		}))
		defer srvModels.Close()

		overridePath := filepath.Join(t.TempDir(), "override.json")
		_, errOut, err := runCLI(t, []string{"init", "--config", overridePath, "--yes", "--base-url", srvModels.URL, "--model", "unlisted-model"}, nil)
		if err != nil {
			t.Fatalf("expected --model override to succeed, got %v", err)
		}
		if !strings.Contains(errOut, "warning:") || !strings.Contains(errOut, "unlisted-model") {
			t.Fatalf("expected non-fatal warning on stderr for unlisted --model, got %q", errOut)
		}

		// 5. Flag validation: conflicting --local/--config, extra positional arg, --no-llm/--plain, sub-second --timeout, invalid DENDRO_TIMEOUT_SECONDS, closed stdin EOF, and init-only flags on non-init commands.
		for _, badArgs := range [][]string{
			{"init", "--local", "--config", "foo.json"},
			{"init", "extra"},
			{"init", "--no-llm"},
			{"init", "--plain"},
			{"init", "--timeout", "500ms"},
			{"inspect", "../../testdata/mixed", "--no-llm", "--local"},
			{"version", "--local"},
			{"help", "--yes"},
			{"--version", "--force"},
		} {
			if _, _, err := runCLI(t, badArgs, nil); err == nil {
				t.Fatalf("expected error for %v, got nil", badArgs)
			}
		}

		eofCfgPath := filepath.Join(t.TempDir(), "eof.json")
		if _, _, err := runCLI(t, []string{"init", "--config", eofCfgPath}, strings.NewReader("")); err == nil || !strings.Contains(err.Error(), "EOF") {
			t.Fatalf("expected EOF error on closed interactive stdin, got %v", err)
		}
		if _, statErr := os.Stat(eofCfgPath); !os.IsNotExist(statErr) {
			t.Fatalf("expected no file written on closed stdin EOF, statErr=%v", statErr)
		}

		t.Setenv("DENDRO_TIMEOUT_SECONDS", "not-an-int")
		if _, _, err := runCLI(t, []string{"init", "--config", filepath.Join(t.TempDir(), "bad-timeout.json"), "--yes", "--base-url", srvModels.URL}, nil); err == nil {
			t.Fatal("expected error for invalid DENDRO_TIMEOUT_SECONDS")
		}
		t.Setenv("DENDRO_TIMEOUT_SECONDS", "5")
		if _, _, err := runCLI(t, []string{"init", "--config", filepath.Join(t.TempDir(), "ok-timeout.json"), "--yes", "--base-url", srvModels.URL}, nil); err != nil {
			t.Fatalf("expected valid DENDRO_TIMEOUT_SECONDS=5 to succeed, got %v", err)
		}
	})
}

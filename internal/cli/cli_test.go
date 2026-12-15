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
	if wantEmbedded != "v0.3.0-beta" {
		t.Fatalf("embeddedVersion = %q, want %q", wantEmbedded, "v0.3.0-beta")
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

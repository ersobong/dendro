package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ersobong/dendro/internal/llm"
)

func TestChatREPLNoTrailingNewlineEOF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := llm.ChatResponse{Choices: []llm.Choice{{Message: llm.Message{Content: "Final line processed at [gateway.log:8]."}}}}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	input := strings.NewReader("What failed?")
	args := []string{"chat", "../../testdata/mixed", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model"}
	out, errOut, err := runCLI(t, args, input)
	if err != nil {
		t.Fatalf("cli.Run returned error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("stderr should be empty, got: %s", errOut)
	}
	if !strings.Contains(out, "Final line processed at [gateway.log:8].") {
		t.Fatalf("expected final line without newline to be processed, got: %s", out)
	}

	// nil stdin should exit cleanly on EOF
	outNil, errNilOut, err := runCLI(t, args, nil)
	if err != nil {
		t.Fatalf("cli.Run with nil stdin returned error: %v", err)
	}
	if errNilOut != "" || !strings.Contains(outNil, "Dendro chat session") {
		t.Fatalf("unexpected output for nil stdin: out=%q err=%q", outNil, errNilOut)
	}
}

func TestChatAndInspectValidation(t *testing.T) {
	if _, _, err := runCLI(t, []string{"chat", "../../testdata/mixed", "--json"}, nil); err == nil || !strings.Contains(err.Error(), "--json") {
		t.Fatalf("expected --json error for chat, got: %v", err)
	}
	if _, _, err := runCLI(t, []string{"inspect", "../../testdata/mixed", "extra", "--no-llm"}, nil); err == nil {
		t.Fatalf("expected error for extra positional args in inspect")
	}
	if _, _, err := runCLI(t, []string{"chat", "../../testdata/mixed", "extra"}, nil); err == nil {
		t.Fatalf("expected error for extra positional args in chat")
	}
}

func TestInspectJSONPreservesLLMError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close()

	args := []string{"inspect", "../../testdata/mixed", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model", "--json"}
	out, errOut, err := runCLI(t, args, nil)
	if err != nil {
		t.Fatalf("cli.Run returned error: %v", err)
	}
	if !strings.Contains(errOut, "warning:") {
		t.Fatalf("expected warning on stderr, got: %s", errOut)
	}
	var parsed struct {
		Schema struct {
			LLMEnriched bool   `json:"llm_enriched"`
			LLMError    string `json:"llm_error"`
		} `json:"schema"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("failed to unmarshal JSON output: %v\nout=%s", err, out)
	}
	if parsed.Schema.LLMEnriched {
		t.Fatalf("expected llm_enriched=false on closed server")
	}
	if strings.TrimSpace(parsed.Schema.LLMError) == "" {
		t.Fatalf("expected non-empty llm_error in JSON output, got: %s", out)
	}
}

func TestFlagAndHelpEdgeCases(t *testing.T) {
	// --flag=value syntax
	out, errOut, err := runCLI(t, []string{"inspect", "../../testdata/mixed", "--no-llm=true", "--json=true"}, nil)
	if err != nil || errOut != "" {
		t.Fatalf("--flag=value failed: err=%v stderr=%s", err, errOut)
	}
	if !strings.Contains(out, `"overview"`) {
		t.Fatalf("expected JSON output with --json=true, got: %s", out)
	}

	// -- flag terminator
	out, errOut, err = runCLI(t, []string{"inspect", "--no-llm", "--", "../../testdata/mixed"}, nil)
	if err != nil || errOut != "" || !strings.Contains(out, "Overview:") {
		t.Fatalf("-- terminator failed: err=%v stderr=%s out=%s", err, errOut, out)
	}

	// -help and --help=true
	for _, flagArg := range []string{"-help", "--help=true"} {
		out, _, err = runCLI(t, []string{flagArg}, nil)
		if err != nil || !strings.Contains(out, "Usage:") {
			t.Fatalf("%s failed: err=%v out=%s", flagArg, err, out)
		}
	}

	// --model -h should NOT trigger help
	out, errOut, err = runCLI(t, []string{"inspect", "../../testdata/mixed", "--no-llm", "--model", "-h"}, nil)
	if err != nil || errOut != "" || !strings.Contains(out, "Overview:") {
		t.Fatalf("--model -h falsely triggered help or failed: err=%v stderr=%s out=%s", err, errOut, out)
	}

	// unknown flag returns error
	if _, _, err = runCLI(t, []string{"inspect", "../../testdata/mixed", "--bogus-flag"}, nil); err == nil {
		t.Fatalf("expected error for unknown flag")
	}
}

func TestContextWindowFlagParsing(t *testing.T) {
	for _, args := range [][]string{
		{"inspect", "../../testdata/mixed", "--no-llm", "--context-window", "8192"},
		{"inspect", "--context-window", "8192", "../../testdata/mixed", "--no-llm"},
	} {
		out, errOut, err := runCLI(t, args, nil)
		if err != nil {
			t.Fatalf("runCLI(%v) returned error: %v (stderr=%s)", args, err, errOut)
		}
		if !strings.Contains(out, "Overview:") {
			t.Fatalf("runCLI(%v) missing Overview output: %s", args, out)
		}
	}

	if _, _, err := runCLI(t, []string{"inspect", "../../testdata/mixed", "--no-llm", "--context-window", "512"}, nil); err == nil {
		t.Fatal("expected validation error for --context-window 512")
	}
}

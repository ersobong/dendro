package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ersobong/dendro/internal/llm"
)

func TestChatPlainFlagAndRejectOnOtherCommands(t *testing.T) {
	if _, _, err := runCLI(t, []string{"inspect", "../../testdata/mixed", "--no-llm", "--plain"}, nil); err == nil {
		t.Fatal("expected error for inspect --plain")
	}
	if _, _, err := runCLI(t, []string{"ask", "../../testdata/mixed", "Why?", "--plain"}, nil); err == nil {
		t.Fatal("expected error for ask --plain")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	for _, args := range [][]string{
		{"chat", "../../testdata/mixed", "--plain", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model"},
		{"chat", "--plain", "../../testdata/mixed", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model"},
	} {
		out, errOut, err := runCLI(t, args, strings.NewReader("/quit\n"))
		if err != nil {
			t.Fatalf("%v returned error: %v", args, err)
		}
		if errOut != "" {
			t.Fatalf("%v unexpected stderr: %s", args, errOut)
		}
		if !strings.Contains(out, "Dendro chat session") {
			t.Fatalf("%v missing banner: %s", args, out)
		}
	}
}

func TestChatPlainExportMarkdown(t *testing.T) {
	var turn atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if turn.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(llm.ChatResponse{
				Choices: []llm.Choice{{
					FinishReason: "tool_calls",
					Message: llm.Message{
						Role: "assistant",
						ToolCalls: []llm.ToolCall{{
							ID:       "tc_exp_1",
							Type:     "function",
							Function: llm.FunctionCall{Name: "query_logs", Arguments: `{"severities":["ERROR"]}`},
						}},
					},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(llm.ChatResponse{
			Choices: []llm.Choice{{
				FinishReason: "stop",
				Message: llm.Message{
					Role:    "assistant",
					Content: "Upstream timeout occurred at [gateway.log:8].",
				},
			}},
		})
	}))
	defer srv.Close()

	dir := t.TempDir()
	fullPath := filepath.Join(dir, "session")
	cleanPath := filepath.Join(dir, "session-clean.md")
	input := strings.NewReader("Why did requests fail?\n/export " + fullPath + "\n/export --clean " + cleanPath + "\n/quit\n")
	args := []string{"chat", "../../testdata/mixed", "--plain", "--base-url", srv.URL, "--api-key", "test-key", "--model", "test-model"}
	out, errOut, err := runCLI(t, args, input)
	if err != nil {
		t.Fatalf("cli.Run chat --plain error: %v", err)
	}
	if errOut != "" {
		t.Fatalf("unexpected stderr: %s", errOut)
	}
	if !strings.Contains(out, "Exported transcript to") {
		t.Fatalf("expected export confirmation in stdout:\n%s", out)
	}

	fullBytes, err := os.ReadFile(fullPath + ".md")
	if err != nil {
		t.Fatalf("read full export: %v", err)
	}
	fullText := string(fullBytes)
	for _, want := range []string{"# Dendro Chat Transcript", "Why did requests fail?", "[gateway.log:8]", "<details>", "query_logs"} {
		if !strings.Contains(fullText, want) {
			t.Fatalf("full export missing %q:\n%s", want, fullText)
		}
	}

	cleanBytes, err := os.ReadFile(cleanPath)
	if err != nil {
		t.Fatalf("read clean export: %v", err)
	}
	cleanText := string(cleanBytes)
	if !strings.Contains(cleanText, "Why did requests fail?") || !strings.Contains(cleanText, "[gateway.log:8]") {
		t.Fatalf("clean export missing Q&A or citation:\n%s", cleanText)
	}
	if strings.Contains(cleanText, "<details>") {
		t.Fatalf("clean export must omit <details> tool trace:\n%s", cleanText)
	}
}

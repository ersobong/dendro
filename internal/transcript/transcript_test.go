package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ersobong/dendro/internal/agent"
)

func TestDefaultFilenameAndNormalizeExportPath(t *testing.T) {
	now := time.Date(2026, 5, 10, 14, 30, 5, 0, time.FixedZone("PST", -8*3600))
	wantDefault := "dendro-chat-20260510-223005.md"

	if got := DefaultFilename(now); got != wantDefault {
		t.Fatalf("DefaultFilename = %q, want %q", got, wantDefault)
	}

	cases := []struct {
		in   string
		want string
	}{
		{"", wantDefault},
		{"   \t\n ", wantDefault},
		{"notes/session", "notes/session.md"},
		{"  notes/session  ", "notes/session.md"},
		{"report.md", "report.md"},
		{"REPORT.MD", "REPORT.MD"},
		{"report.markdown", "report.markdown"},
		{"report.MARKDOWN", "report.MARKDOWN"},
		{"report.txt", "report.txt.md"},
		{"exports/", "exports/" + wantDefault},
		{`exports\\`, `exports\\` + wantDefault},
		{".", wantDefault},
		{"..", filepath.Join("..", wantDefault)},
	}
	for _, tc := range cases {
		if got := NormalizeExportPath(tc.in, now); got != tc.want {
			t.Errorf("NormalizeExportPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRenderMarkdownIncludeToolsAndCleanMode(t *testing.T) {
	started := time.Date(2026, 5, 10, 22, 0, 0, 0, time.UTC)
	exported := time.Date(2026, 5, 10, 22, 15, 0, 0, time.UTC)

	rec := NewRecorder(SessionMeta{
		Version:       "0.5.0",
		Build:         "dev",
		Commit:        "abc1234",
		TargetPath:    "/var/log/app",
		TotalFiles:    3,
		TotalLines:    120,
		Formats:       []string{"syslog", "json"},
		Model:         "gpt-oss-20b",
		ContextWindow: 65536,
		StartedAt:     started,
	})

	emptyMD := rec.RenderMarkdown(ExportOptions{IncludeTools: true, ExportedAt: exported})
	if !strings.Contains(emptyMD, "# Dendro Chat Transcript") || !strings.Contains(emptyMD, "_No conversation turns recorded._") {
		t.Fatalf("unexpected empty transcript:\n%s", emptyMD)
	}

	trace := []agent.ToolExecution{
		{ToolCallID: "tc1", Name: "get_log_overview", Arguments: "{}", Output: `{"total_files":3}`, IsError: false},
		{ToolCallID: "tc2", Name: "query_logs", Arguments: `{"regex":"[bad"}`, Output: `{"error":"invalid regex"}`, IsError: true},
	}
	rec.AddTurn("Why did auth fail?", "Auth failed for alice at [auth.log:2] due to bad_token.", trace, 250*time.Millisecond)

	withTools := rec.RenderMarkdown(ExportOptions{IncludeTools: true, ExportedAt: exported})
	for _, want := range []string{
		"# Dendro Chat Transcript",
		"0.5.0",
		"abc1234",
		"/var/log/app",
		"3 file(s), 120 line(s)",
		"syslog, json",
		"gpt-oss-20b",
		"65536",
		"2026-05-10T22:15:00Z",
		"## Turn 1 — User",
		"_Timestamp: ",
		"_\n\nWhy did auth fail?",
		"### Assistant",
		"_Duration: 250ms | Tool Calls: 2_\n\nAuth failed for alice at [auth.log:2] due to bad_token.",
		"<details>",
		"<summary>Tool Calls (2)</summary>",
		"**Tool 1: `get_log_overview`** (ok)",
		"**Tool 2: `query_logs`** (error)",
		"```json\n{}",
		"</details>",
	} {
		if !strings.Contains(withTools, want) {
			t.Errorf("withTools missing %q:\n%s", want, withTools)
		}
	}

	cleanMD := rec.RenderMarkdown(ExportOptions{IncludeTools: false, ExportedAt: exported})
	for _, forbidden := range []string{"<details>", "<summary>", "Tool Calls (2)", "get_log_overview"} {
		if strings.Contains(cleanMD, forbidden) {
			t.Errorf("clean mode should not contain %q:\n%s", forbidden, cleanMD)
		}
	}
	for _, want := range []string{"# Dendro Chat Transcript", "Why did auth fail?", "[auth.log:2]", "_Duration: 250ms | Tool Calls: 2_\n\nAuth failed"} {
		if !strings.Contains(cleanMD, want) {
			t.Errorf("clean mode missing %q:\n%s", want, cleanMD)
		}
	}
}

func TestSafeCodeFenceEscapingAndPlainPayloads(t *testing.T) {
	rec := NewRecorder(SessionMeta{TargetPath: "logs", Model: "m"})
	bt3 := strings.Repeat("`", 3)
	bt4 := strings.Repeat("`", 4)
	bt5 := strings.Repeat("`", 5)
	tripleOut := "line1\n" + bt3 + "\ninside triple\n" + bt3 + "\nline2"
	quadOut := "line1\n" + bt4 + "\ninside quad\n" + bt4 + "\nline2"
	detailsOut := "raw log line\n</details>\nafter closing tag"

	rec.AddTurn("Check fences", "Observed [app.log:1].", []agent.ToolExecution{
		{Name: "query_logs", Arguments: `{not-json`, Output: tripleOut},
		{Name: "query_logs", Arguments: `{"q":"quad"}`, Output: quadOut},
		{Name: "get_log_context", Arguments: `{"file":"app.log"}`, Output: detailsOut},
	}, 10*time.Millisecond)

	md := rec.RenderMarkdown(ExportOptions{IncludeTools: true, ExportedAt: time.Now().UTC()})
	if !strings.Contains(md, bt3+"\n{not-json\n"+bt3) {
		t.Fatalf("expected plain non-json fence for malformed JSON arguments:\n%s", md)
	}
	if !strings.Contains(md, bt4+"\n"+tripleOut+"\n"+bt4) {
		t.Fatalf("expected 4-backtick fence around triple-backtick payload:\n%s", md)
	}
	if !strings.Contains(md, bt5+"\n"+quadOut+"\n"+bt5) {
		t.Fatalf("expected 5-backtick fence around quad-backtick payload:\n%s", md)
	}
	if !strings.Contains(md, bt3+"\n"+detailsOut+"\n"+bt3) {
		t.Fatalf("expected payload containing </details> preserved inside fence:\n%s", md)
	}
	if !strings.HasSuffix(strings.TrimSpace(md), "</details>") {
		t.Fatalf("expected outer </details> closing tag at end:\n%s", md)
	}
}

func TestResetAndDefensiveCloning(t *testing.T) {
	formats := []string{"syslog"}
	rec := NewRecorder(SessionMeta{TargetPath: "logs", Formats: formats, Model: "test-model"})
	formats[0] = "mutated"

	metaCopy := rec.Meta()
	if len(metaCopy.Formats) != 1 || metaCopy.Formats[0] != "syslog" {
		t.Fatalf("expected defensive clone of Formats on NewRecorder, got %v", metaCopy.Formats)
	}
	metaCopy.Formats[0] = "mutated2"
	if rec.Meta().Formats[0] != "syslog" {
		t.Fatalf("Meta() returned non-cloned slice")
	}

	trace := []agent.ToolExecution{{Name: "get_log_overview", Arguments: "{}", Output: "ok"}}
	rec.AddTurn("Q1", "A1", trace, time.Second)
	trace[0].Name = "mutated_tool"

	turns := rec.Turns()
	if len(turns) != 1 || turns[0].ToolTrace[0].Name != "get_log_overview" {
		t.Fatalf("expected defensive clone on AddTurn, got %+v", turns)
	}
	turns[0].ToolTrace[0].Name = "mutated_again"
	if rec.Turns()[0].ToolTrace[0].Name != "get_log_overview" {
		t.Fatalf("Turns() returned non-cloned ToolTrace")
	}

	rec.Reset()
	if len(rec.Turns()) != 0 {
		t.Fatalf("expected 0 turns after Reset, got %d", len(rec.Turns()))
	}
	if rec.Meta().Model != "test-model" {
		t.Fatalf("expected SessionMeta preserved after Reset, got %+v", rec.Meta())
	}
	rec.AddTurn("Q2", "A2", nil, time.Millisecond)
	if got := rec.Turns(); len(got) != 1 || got[0].Index != 1 {
		t.Fatalf("expected turn Index 1 after Reset, got %+v", got)
	}
}

func TestWriteMarkdownFile(t *testing.T) {
	dir := t.TempDir()
	rec := NewRecorder(SessionMeta{TargetPath: "logs", Model: "test-model"})
	rec.AddTurn("Check", "Found [app.log:5].", nil, 50*time.Millisecond)

	exportedAt := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	rawPath := filepath.Join(dir, "sub", "session-export")
	writtenPath, err := rec.WriteMarkdownFile(rawPath, ExportOptions{IncludeTools: true, ExportedAt: exportedAt})
	if err != nil {
		t.Fatalf("WriteMarkdownFile: %v", err)
	}
	if wantPath := rawPath + ".md"; writtenPath != wantPath {
		t.Fatalf("writtenPath = %q, want %q", writtenPath, wantPath)
	}
	data, err := os.ReadFile(writtenPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	wantContent := rec.RenderMarkdown(ExportOptions{IncludeTools: true, ExportedAt: exportedAt})
	if string(data) != wantContent {
		t.Fatalf("file content mismatch:\ngot:\n%s\nwant:\n%s", string(data), wantContent)
	}
}

func TestParseExportArgs(t *testing.T) {
	cases := []struct {
		raw       string
		wantPath  string
		wantClean bool
		wantErr   string
	}{
		{"", "", false, ""},
		{"   ", "", false, ""},
		{"--clean", "", true, ""},
		{"report.md", "report.md", false, ""},
		{"--clean report.md", "report.md", true, ""},
		{"report.md --clean", "report.md", true, ""},
		{`"my logs/out.md"`, "my logs/out.md", false, ""},
		{`--clean 'my logs/out.md'`, "my logs/out.md", true, ""},
		{`'my logs/out.md' --clean`, "my logs/out.md", true, ""},
		{"my logs/unquoted out.md", "my logs/unquoted out.md", false, ""},
		{"--clean my logs/unquoted out.md", "my logs/unquoted out.md", true, ""},
		{"--unknown", "", false, "unknown export flag"},
		{"-x out.md", "", false, "unknown export flag"},
		{`"unclosed path.md`, "", false, "unclosed quote"},
		{`"one.md" "two.md"`, "", false, "single path"},
	}

	for _, tc := range cases {
		p, clean, err := ParseExportArgs(tc.raw)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ParseExportArgs(%q) err = %v, want substring %q", tc.raw, err, tc.wantErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParseExportArgs(%q) unexpected err: %v", tc.raw, err)
		}
		if p != tc.wantPath || clean != tc.wantClean {
			t.Fatalf("ParseExportArgs(%q) = (%q, %v), want (%q, %v)", tc.raw, p, clean, tc.wantPath, tc.wantClean)
		}
	}
}

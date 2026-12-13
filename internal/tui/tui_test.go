package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"dendro/internal/agent"
	"dendro/internal/parser"
	"dendro/internal/schema"
	"dendro/internal/store"
	"dendro/internal/transcript"
)

// fakeAgent implements the Agent interface for tests.
// It records Ask calls and can simulate blocking.

type fakeAgent struct {
	res        agent.AnswerResult
	err        error
	block      bool
	resetCalls atomic.Int32
}

func (f *fakeAgent) Ask(ctx context.Context, question string) (agent.AnswerResult, error) {
	if f.block {
		<-ctx.Done()
		return agent.AnswerResult{}, ctx.Err()
	}
	return f.res, f.err
}

func (f *fakeAgent) ResetHistory() {
	f.resetCalls.Add(1)
}

func testOptions(ag Agent, rec *transcript.Recorder) Options {
	return Options{
		Agent: ag,
		Overview: store.OverviewReport{
			TotalFiles:     2,
			TotalLines:     42,
			FormatCounts:   map[string]int{"syslog": 1, "json": 1},
			SeverityCounts: map[parser.Severity]int{parser.SeverityError: 3, parser.SeverityInfo: 39},
			Files: []store.FileOverview{
				{RelPath: "gateway.log", Format: "syslog", LineCount: 20},
				{RelPath: "api.jsonl", Format: "json", LineCount: 22, Warnings: []string{"partial timestamp"}},
			},
		},
		Schema: schema.SchemaReport{
			TotalLines:   42,
			SampledLines: 42,
			CanonicalFields: []schema.FieldProfile{
				{Name: "severity", InferredType: "string", InferredMeaning: "Log level"},
			},
			DynamicFields: []schema.FieldProfile{
				{Name: "x_trace_id", InferredType: "string", PresenceRatio: 0.5, InferredMeaning: "Trace ID", SemanticType: "trace_id", Confidence: "high", InferredBy: "llm", SampleValues: []string{"tr-9042"}},
			},
		},
		Recorder:      rec,
		ModelName:     "test-model",
		BaseURL:       "http://localhost:11434/v1",
		ContextWindow: 65536,
		BuildInfo:     "dendro v0.1.0-test",
		TargetPath:    "testdata/mixed",
	}
}

func newTestRecorder() *transcript.Recorder {
	return transcript.NewRecorder(transcript.SessionMeta{
		Version:       "0.1.0-test",
		TargetPath:    "testdata/mixed",
		TotalFiles:    2,
		TotalLines:    42,
		Formats:       []string{"json", "syslog"},
		Model:         "test-model",
		ContextWindow: 65536,
		StartedAt:     time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
	})
}

func TestWindowSizeAndLayout(t *testing.T) {
	m := NewModel(context.Background(), testOptions(&fakeAgent{}, newTestRecorder()))
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = updated.(*Model)
	view := m.View()
	for _, want := range []string{"testdata/mixed", "Files:", "42", "test-model", "64K", "Turns:", "Inspector", "Export"} {
		if !strings.Contains(view, want) {
			t.Fatalf("View missing %q:\n%s", want, view)
		}
	}
}

func TestPromptSubmissionAndLiveEvents(t *testing.T) {
	ag := &fakeAgent{
		res: agent.AnswerResult{
			Answer:    "Gateway timed out at [gateway.log:8].",
			TurnsUsed: 1,
			ToolCalls: 1,
			ToolTrace: []agent.ToolExecution{
				{ToolCallID: "tc1", Name: "query_logs", Arguments: `{"severities":["ERROR"]}`, Output: `{"total_matches":1}`},
			},
		},
	}
	rec := newTestRecorder()
	m := NewModel(context.Background(), testOptions(ag, rec))
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	m.composer.SetValue("Why did gateway fail?")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.busy {
		t.Fatal("expected model to become busy after Enter")
	}
	if cmd == nil {
		t.Fatal("expected non-nil command on submit")
	}

	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventLLMStart, Turn: 1}))
	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventToolStart, Turn: 1, ToolName: "query_logs", Arguments: `{"severities":["ERROR"]}`}))
	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventToolEnd, Turn: 1, ToolName: "query_logs", Duration: 12 * time.Millisecond}))
	if !strings.Contains(m.View(), "Running query_logs") {
		t.Fatalf("expected live tool activity in view:\n%s", m.View())
	}

	m.Update(askResultMsg{
		question: "Why did gateway fail?",
		result:   ag.res,
		duration: 50 * time.Millisecond,
	})
	if m.busy {
		t.Fatal("expected model not busy after askResultMsg")
	}
	if m.turnCounter != 1 {
		t.Fatalf("turnCounter = %d, want 1", m.turnCounter)
	}
	if len(rec.Turns()) != 1 {
		t.Fatalf("recorder turns = %d, want 1", len(rec.Turns()))
	}
	view := m.View()
	if !strings.Contains(view, "gateway.log:8") || !strings.Contains(view, "Tool Calls: 1") {
		t.Fatalf("view missing answer or collapsed tool summary:\n%s", view)
	}
}

func TestToggleToolTrace(t *testing.T) {
	m := NewModel(context.Background(), testOptions(&fakeAgent{}, newTestRecorder()))
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(askResultMsg{
		question: "q",
		result: agent.AnswerResult{
			Answer:    "Done.",
			ToolTrace: []agent.ToolExecution{{Name: "aggregate_logs", Arguments: `{"group_by":"severity"}`, Output: "{}"}},
		},
	})
	if strings.Contains(m.View(), "aggregate_logs") {
		t.Fatal("expected tool details collapsed initially")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	if !strings.Contains(m.View(), "aggregate_logs") {
		t.Fatalf("expected tool details expanded after Ctrl+T:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	if strings.Contains(m.View(), "aggregate_logs") {
		t.Fatal("expected tool details collapsed after second Ctrl+T")
	}
}

func TestInspectorOverlayTabs(t *testing.T) {
	m := NewModel(context.Background(), testOptions(&fakeAgent{}, newTestRecorder()))
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if !m.showInspector || !strings.Contains(m.View(), "Severity Counts") {
		t.Fatalf("expected Inspector Overview tab:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	if !strings.Contains(m.View(), "gateway.log") {
		t.Fatalf("expected Inspector Files tab:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if !strings.Contains(m.View(), "x_trace_id") {
		t.Fatalf("expected Inspector Schema tab:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.showInspector {
		t.Fatal("expected Esc to close inspector")
	}
}

func TestExportSlashAndCtrlE(t *testing.T) {
	dir := t.TempDir()
	rec := newTestRecorder()
	rec.AddTurn("Why error?", "See [gateway.log:8].", []agent.ToolExecution{{Name: "query_logs", Arguments: "{}", Output: "ok"}}, 10*time.Millisecond)

	m := NewModel(context.Background(), testOptions(&fakeAgent{}, rec))
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	fullPath := filepath.Join(dir, "full-report")
	m.composer.SetValue("/export " + fullPath)
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	b, err := os.ReadFile(fullPath + ".md")
	if err != nil {
		t.Fatalf("read full export: %v", err)
	}
	if !strings.Contains(string(b), "<details>") || !strings.Contains(string(b), "[gateway.log:8]") {
		t.Fatalf("unexpected full export:\n%s", string(b))
	}

	cleanPath := filepath.Join(dir, "clean.md")
	m.composer.SetValue("/export --clean " + cleanPath)
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	bClean, err := os.ReadFile(cleanPath)
	if err != nil {
		t.Fatalf("read clean export: %v", err)
	}
	if strings.Contains(string(bClean), "<details>") || !strings.Contains(string(bClean), "[gateway.log:8]") {
		t.Fatalf("unexpected clean export:\n%s", string(bClean))
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlE})
	if !m.exportMode || !strings.HasPrefix(m.exportInput, "dendro-chat-") {
		t.Fatalf("expected Ctrl+E export prompt prefilled, got mode=%v input=%q", m.exportMode, m.exportInput)
	}
	m.exportInput = filepath.Join(dir, "ctrl-e.md")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.exportMode {
		t.Fatal("expected Enter to close exportMode")
	}
	if _, err := os.Stat(filepath.Join(dir, "ctrl-e.md")); err != nil {
		t.Fatalf("expected ctrl-e.md to be written: %v", err)
	}
}

func TestCancelInFlightTurnCtrlC(t *testing.T) {
	ag := &fakeAgent{block: true}
	m := NewModel(context.Background(), testOptions(ag, newTestRecorder()))
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	m.composer.SetValue("Hang forever")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.busy || m.cancelTurn == nil {
		t.Fatal("expected busy turn with cancelTurn")
	}

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd != nil {
		if _, ok := cmd().(tea.QuitMsg); ok {
			t.Fatal("Ctrl+C during busy turn must not quit")
		}
	}
	m.Update(askResultMsg{question: "Hang forever", err: context.Canceled})
	if m.busy {
		t.Fatal("expected busy=false after cancelled askResultMsg")
	}
	if !strings.Contains(m.View(), "Turn cancelled.") {
		t.Fatalf("expected Turn cancelled notice in view:\n%s", m.View())
	}
}

func TestSlashResetAndClear(t *testing.T) {
	ag := &fakeAgent{}
	rec := newTestRecorder()
	rec.AddTurn("Q1", "A1", nil, time.Millisecond)

	m := NewModel(context.Background(), testOptions(ag, rec))
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.turnCounter = 1
	m.entries = append(m.entries, transcriptEntry{User: "Q1", Assistant: "A1"})

	m.composer.SetValue("/reset")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if ag.resetCalls.Load() != 1 {
		t.Fatalf("expected ResetHistory called once, got %d", ag.resetCalls.Load())
	}
	if len(rec.Turns()) != 0 {
		t.Fatalf("expected recorder turns cleared, got %d", len(rec.Turns()))
	}
	if m.turnCounter != 0 || !strings.Contains(m.View(), "History reset.") {
		t.Fatalf("expected turnCounter=0 and History reset notice:\n%s", m.View())
	}

	m.composer.SetValue("/clear")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.entries) != 0 {
		t.Fatalf("expected /clear to empty entries, got %d", len(m.entries))
	}
}

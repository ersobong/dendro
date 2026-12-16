package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ersobong/dendro/internal/agent"
	"github.com/ersobong/dendro/internal/parser"
	"github.com/ersobong/dendro/internal/schema"
	"github.com/ersobong/dendro/internal/store"
	"github.com/ersobong/dendro/internal/transcript"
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
	defer m.Shutdown()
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

type blockingNotifyAgent struct {
	started chan struct{}
}

func (b *blockingNotifyAgent) Ask(ctx context.Context, _ string) (agent.AnswerResult, error) {
	close(b.started)
	<-ctx.Done()
	return agent.AnswerResult{}, ctx.Err()
}

func (b *blockingNotifyAgent) ResetHistory() {}

func TestCtrlDDuringActiveTurnAndOverlays(t *testing.T) {
	ag := &blockingNotifyAgent{started: make(chan struct{})}
	m := NewModel(context.Background(), testOptions(ag, newTestRecorder()))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	m.composer.SetValue("long query")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected cmd on submit")
	}
	resCh := make(chan tea.Msg, 1)
	msg0 := cmd()
	if bm, ok := msg0.(tea.BatchMsg); ok {
		for _, sub := range bm {
			if sub == nil {
				continue
			}
			s := sub
			go func() {
				if out := s(); out != nil {
					if ar, ok := out.(askResultMsg); ok {
						resCh <- ar
					}
				}
			}()
		}
	} else {
		go func() { resCh <- msg0 }()
	}
	<-ag.started

	_, quitCmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if quitCmd == nil {
		t.Fatal("expected quitCmd on Ctrl+D")
	}
	if _, ok := quitCmd().(tea.QuitMsg); !ok {
		t.Fatal("expected tea.QuitMsg on Ctrl+D during active turn")
	}
	msg := <-resCh
	resMsg, ok := msg.(askResultMsg)
	if !ok || !errors.Is(resMsg.err, context.Canceled) {
		t.Fatalf("expected cancelled askResultMsg after Ctrl+D shutdown, got %#v", msg)
	}
	m.Shutdown()

	m2 := NewModel(context.Background(), testOptions(&fakeAgent{}, newTestRecorder()))
	m2.Update(tea.KeyMsg{Type: tea.KeyTab})
	if !m2.showInspector {
		t.Fatal("expected inspector open")
	}
	_, q2 := m2.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if q2 == nil {
		t.Fatal("expected Ctrl+D to quit from inspector overlay")
	}
	if _, ok := q2().(tea.QuitMsg); !ok {
		t.Fatal("expected tea.QuitMsg on Ctrl+D inside overlay")
	}
}

func TestSmallAnd80x24TerminalSizing(t *testing.T) {
	sizes := [][2]int{{80, 24}, {20, 10}}
	for _, sz := range sizes {
		w, h := sz[0], sz[1]
		m := NewModel(context.Background(), testOptions(&fakeAgent{}, newTestRecorder()))
		m.Update(tea.WindowSizeMsg{Width: w, Height: h})
		v := m.View()
		if gotH := lipgloss.Height(v); gotH > h {
			t.Fatalf("%dx%d normal view height=%d exceeds %d:\n%s", w, h, gotH, h, v)
		}
		if gotW := lipgloss.Width(v); gotW > w {
			t.Fatalf("%dx%d normal view width=%d exceeds %d:\n%s", w, h, gotW, w, v)
		}

		m.Update(tea.KeyMsg{Type: tea.KeyTab})
		iv := m.View()
		if gotH := lipgloss.Height(iv); gotH > h {
			t.Fatalf("%dx%d inspector view height=%d exceeds %d:\n%s", w, h, gotH, h, iv)
		}
		if gotW := lipgloss.Width(iv); gotW > w {
			t.Fatalf("%dx%d inspector view width=%d exceeds %d:\n%s", w, h, gotW, w, iv)
		}
	}
}

func TestExportSpacesFlagsAndEmptyTranscript(t *testing.T) {
	dir := t.TempDir()
	rec := newTestRecorder()
	m := NewModel(context.Background(), testOptions(&fakeAgent{}, rec))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	// Empty transcript Ctrl+E export with quoted path containing spaces.
	quotedTarget := filepath.Join(dir, "my logs", "empty session")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlE})
	m.exportInput = `"` + quotedTarget + `"`
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	b, err := os.ReadFile(quotedTarget + ".md")
	if err != nil {
		t.Fatalf("read empty quoted export: %v", err)
	}
	if !strings.Contains(string(b), "_No conversation turns recorded._") {
		t.Fatalf("expected empty transcript marker:\n%s", string(b))
	}

	// Unquoted path with spaces and --clean.
	rec.AddTurn("Q", "A [app.log:1]", []agent.ToolExecution{{Name: "query_logs", Arguments: "{}", Output: "ok"}}, time.Millisecond)
	unquotedTarget := filepath.Join(dir, "team notes", "clean report.md")
	m.composer.SetValue("/export --clean " + unquotedTarget)
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	bClean, err := os.ReadFile(unquotedTarget)
	if err != nil {
		t.Fatalf("read unquoted clean export: %v", err)
	}
	if strings.Contains(string(bClean), "<details>") || !strings.Contains(string(bClean), "[app.log:1]") {
		t.Fatalf("unexpected clean export with spaces:\n%s", string(bClean))
	}

	// Unknown flag produces an error in view.
	m.composer.SetValue("/export --badflag out.md")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.View(), "unknown export flag") {
		t.Fatalf("expected unknown export flag error in view:\n%s", m.View())
	}
}

func TestHelpOverlayAndPromptHistory(t *testing.T) {
	m := NewModel(context.Background(), testOptions(&fakeAgent{res: agent.AnswerResult{Answer: "ok"}}, newTestRecorder()))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	// '?' on empty composer toggles help overlay.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	if !m.showHelp || !strings.Contains(m.View(), "Dendro TUI Keybindings") {
		t.Fatalf("expected help overlay:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.showHelp {
		t.Fatal("expected Esc to close help overlay")
	}

	// Submit two prompts and navigate Up/Down history.
	m.composer.SetValue("first question")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(askResultMsg{question: "first question", result: agent.AnswerResult{Answer: "ok"}})

	m.composer.SetValue("second question")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(askResultMsg{question: "second question", result: agent.AnswerResult{Answer: "ok"}})

	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if got := m.composer.Value(); got != "second question" {
		t.Fatalf("Up #1 composer = %q, want %q", got, "second question")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if got := m.composer.Value(); got != "first question" {
		t.Fatalf("Up #2 composer = %q, want %q", got, "first question")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if got := m.composer.Value(); got != "second question" {
		t.Fatalf("Down #1 composer = %q, want %q", got, "second question")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if got := m.composer.Value(); got != "" {
		t.Fatalf("Down #2 composer = %q, want empty", got)
	}
}

func startHeadlessProgram(t *testing.T, ctx context.Context, m *Model) (*tea.Program, <-chan error) {
	t.Helper()
	p := tea.NewProgram(
		m,
		tea.WithInput(nil),
		tea.WithOutput(io.Discard),
		tea.WithoutRenderer(),
		tea.WithoutSignalHandler(),
		tea.WithContext(ctx),
	)
	done := make(chan error, 1)
	go func() {
		_, err := p.Run()
		done <- err
	}()
	return p, done
}

func waitProgramAndShutdown(t *testing.T, done <-chan error, m *Model) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("p.Run() returned unexpected error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for p.Run() to exit")
	}

	shutdownDone := make(chan struct{})
	go func() {
		m.Shutdown()
		close(shutdownDone)
	}()
	select {
	case <-shutdownDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for m.Shutdown() (possible askWG deadlock)")
	}
}

func TestHeadlessProgramCleanQuit(t *testing.T) {
	t.Run("idle Ctrl+D", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		m := NewModel(ctx, testOptions(&fakeAgent{}, newTestRecorder()))
		p, done := startHeadlessProgram(t, ctx, m)

		p.Send(tea.KeyMsg{Type: tea.KeyCtrlD})
		waitProgramAndShutdown(t, done, m)
	})

	t.Run("idle /quit", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		m := NewModel(ctx, testOptions(&fakeAgent{}, newTestRecorder()))
		p, done := startHeadlessProgram(t, ctx, m)

		p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/quit")})
		p.Send(tea.KeyMsg{Type: tea.KeyEnter})
		waitProgramAndShutdown(t, done, m)
	})

	t.Run("active Ask Ctrl+D", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		ag := &blockingNotifyAgent{started: make(chan struct{})}
		m := NewModel(ctx, testOptions(ag, newTestRecorder()))
		p, done := startHeadlessProgram(t, ctx, m)

		p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("long query")})
		p.Send(tea.KeyMsg{Type: tea.KeyEnter})

		select {
		case <-ag.started:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for active Ask to start")
		}

		p.Send(tea.KeyMsg{Type: tea.KeyCtrlD})
		waitProgramAndShutdown(t, done, m)
	})
}

func TestRenderMarkdownEdgeCases(t *testing.T) {
	st := DefaultStyles()
	st.Bold = lipgloss.NewStyle().Transform(func(s string) string { return "<<" + s + ">>" })
	st.InlineCode = lipgloss.NewStyle().Transform(func(s string) string { return "[CODE:" + s + "]" })
	st.Citation = lipgloss.NewStyle().Transform(func(s string) string { return "[CITE:" + s + "]" })

	inlineOut := RenderMarkdown("Use `**not_bold**` and `[app.log:1]` with **real_bold** and [gateway.log:8]", 80, st)
	if !strings.Contains(inlineOut, "[CODE:**not_bold**]") {
		t.Fatalf("expected inline code to preserve literal **not_bold**, got:\n%s", inlineOut)
	}
	if !strings.Contains(inlineOut, "[CODE:[app.log:1]]") {
		t.Fatalf("expected inline code to preserve literal citation, got:\n%s", inlineOut)
	}
	if !strings.Contains(inlineOut, "<<real_bold>>") || !strings.Contains(inlineOut, "[CITE:[gateway.log:8]]") {
		t.Fatalf("expected non-code bold and citation to be styled, got:\n%s", inlineOut)
	}

	const width = 30
	md := strings.Join([]string{
		"# Very Long Heading About Distributed Gateway Timeouts",
		"",
		"1. First numbered investigation step with extra details",
		"",
		"```go",
		"fmt.Println(\"a fairly long log line with spaces that should wrap cleanly\")",
		"token=abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ",
		"```",
	}, "\n")
	wrappedOut := RenderMarkdown(md, width, DefaultStyles())
	for _, line := range strings.Split(strings.TrimSuffix(wrappedOut, "\n"), "\n") {
		if w := lipgloss.Width(line); w > width {
			t.Fatalf("rendered markdown line width %d exceeds %d: %q", w, width, line)
		}
	}
}

func TestInspectorFilesTabResponsive80x24(t *testing.T) {
	opts := testOptions(&fakeAgent{}, newTestRecorder())
	opts.Overview.Files = []store.FileOverview{
		{
			RelPath:      "services/edge/production/very-long-gateway-service.log",
			Format:       "syslog",
			LineCount:    12345,
			MinTimestamp: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
			MaxTimestamp: time.Date(2026, 12, 13, 11, 30, 0, 0, time.UTC),
			Warnings:     []string{"partial timestamp parse warning on line 42", "truncated trailing record"},
		},
	}

	m := NewModel(context.Background(), opts)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})

	v := m.View()
	if gotW := lipgloss.Width(v); gotW > 80 {
		t.Fatalf("80x24 Files tab view width=%d exceeds 80:\n%s", gotW, v)
	}
	if gotH := lipgloss.Height(v); gotH > 24 {
		t.Fatalf("80x24 Files tab view height=%d exceeds 24:\n%s", gotH, v)
	}
	for _, line := range strings.Split(m.inspector.vp.View(), "\n") {
		if w := lipgloss.Width(line); w > m.inspector.vp.Width {
			t.Fatalf("Files tab viewport line width=%d exceeds vp.Width=%d: %q", w, m.inspector.vp.Width, line)
		}
	}

	m.Update(tea.WindowSizeMsg{Width: 20, Height: 10})
	vSmall := m.View()
	if gotW := lipgloss.Width(vSmall); gotW > 20 {
		t.Fatalf("20x10 Files tab view width=%d exceeds 20:\n%s", gotW, vSmall)
	}
	if gotH := lipgloss.Height(vSmall); gotH > 10 {
		t.Fatalf("20x10 Files tab view height=%d exceeds 10:\n%s", gotH, vSmall)
	}
}

func TestHelpOverlayShortTerminalsAndQuestionMarkComposer(t *testing.T) {
	m := NewModel(context.Background(), testOptions(&fakeAgent{}, newTestRecorder()))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 14})

	// Typing '?' with non-empty composer inserts '?' instead of opening help.
	m.composer.SetValue("why error")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	if m.showHelp {
		t.Fatal("expected '?' with non-empty composer not to open help overlay")
	}
	if got := m.composer.Value(); got != "why error?" {
		t.Fatalf("composer = %q, want %q", got, "why error?")
	}

	// Typing '?' on empty composer opens help, clamped within 80x14.
	m.composer.SetValue("")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	if !m.showHelp {
		t.Fatal("expected '?' on empty composer to open help overlay")
	}
	v14 := m.View()
	if gotH := lipgloss.Height(v14); gotH > 14 {
		t.Fatalf("80x14 help overlay height=%d exceeds 14:\n%s", gotH, v14)
	}
	if gotW := lipgloss.Width(v14); gotW > 80 {
		t.Fatalf("80x14 help overlay width=%d exceeds 80:\n%s", gotW, v14)
	}
	if !strings.Contains(v14, "Press Esc") {
		t.Fatalf("expected 80x14 help overlay to retain close hint:\n%s", v14)
	}

	m.Update(tea.WindowSizeMsg{Width: 20, Height: 10})
	v10 := m.View()
	if gotH := lipgloss.Height(v10); gotH > 10 {
		t.Fatalf("20x10 help overlay height=%d exceeds 10:\n%s", gotH, v10)
	}
	if gotW := lipgloss.Width(v10); gotW > 20 {
		t.Fatalf("20x10 help overlay width=%d exceeds 20:\n%s", gotW, v10)
	}
}

func TestAltEnterInsertsNewlineWithoutSubmitting(t *testing.T) {
	m := NewModel(context.Background(), testOptions(&fakeAgent{}, newTestRecorder()))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.composer.SetValue("first line")
	initialEntries := len(m.entries)

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	if m.busy {
		t.Fatal("expected Alt+Enter not to start a turn")
	}
	if len(m.entries) != initialEntries {
		t.Fatalf("expected entries count to stay %d on Alt+Enter, got %d", initialEntries, len(m.entries))
	}
	if got := m.composer.Value(); got != "first line\n" {
		t.Fatalf("composer = %q, want %q", got, "first line\n")
	}
	_ = cmd
}

func TestLiveStreamingTokensAndSmartAutoScroll(t *testing.T) {
	opts := testOptions(&fakeAgent{}, newTestRecorder())
	opts.Stream = true
	m := NewModel(context.Background(), opts)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 18})

	m.composer.SetValue("Explain errors")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.busy {
		t.Fatal("expected busy=true after Enter")
	}

	// Turn 1 preamble followed by tool start should reset streamingBuf cleanly.
	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventLLMStart, Turn: 1}))
	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventTokenDelta, Turn: 1, Message: "stale preamble"}))
	if !strings.Contains(m.View(), "stale preamble") {
		t.Fatalf("expected live delta in View():\n%s", m.View())
	}
	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventToolStart, Turn: 1, ToolName: "query_logs", Arguments: "{}"}))
	if m.streamingBuf.Len() != 0 || strings.Contains(m.View(), "stale preamble") {
		t.Fatalf("expected streamingBuf reset on EventToolStart, got len=%d view:\n%s", m.streamingBuf.Len(), m.View())
	}

	// Turn 2 streams many lines; smart autoScroll keeps viewport at bottom initially.
	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventLLMStart, Turn: 2}))
	for i := 1; i <= 25; i++ {
		m.Update(agentEventMsg(agent.AgentEvent{
			Type:    agent.EventTokenDelta,
			Turn:    2,
			Message: "Line " + string(rune('A'+(i-1)%26)) + " [gateway.log:8]\n",
		}))
	}
	if !m.autoScroll || !m.viewport.AtBottom() {
		t.Fatalf("expected autoScroll=true and viewport AtBottom() while streaming, autoScroll=%v atBottom=%v", m.autoScroll, m.viewport.AtBottom())
	}
	if !strings.Contains(m.View(), "Line Y") {
		t.Fatalf("expected streamed tail line in View():\n%s", m.View())
	}

	// User scrolls up with Home: autoScroll turns off and stays off on further deltas.
	m.Update(tea.KeyMsg{Type: tea.KeyHome})
	if m.autoScroll {
		t.Fatal("expected autoScroll=false after KeyHome")
	}
	offsetAfterHome := m.viewport.YOffset
	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventTokenDelta, Turn: 2, Message: "Final streamed tail\n"}))
	if m.autoScroll {
		t.Fatal("expected autoScroll to stay false after subsequent delta")
	}
	if m.viewport.YOffset != offsetAfterHome {
		t.Fatalf("expected viewport YOffset to stay at %d, jumped to %d", offsetAfterHome, m.viewport.YOffset)
	}

	// Finalized askResultMsg clears streamingBuf and renders finalized answer.
	m.Update(askResultMsg{
		question: "Explain errors",
		result: agent.AnswerResult{
			Answer:    "Final **markdown** summary [gateway.log:8].",
			TurnsUsed: 2,
		},
	})
	if m.busy {
		t.Fatal("expected busy=false after askResultMsg")
	}
	if m.streamingBuf.Len() != 0 {
		t.Fatalf("expected streamingBuf cleared after askResultMsg, got %q", m.streamingBuf.String())
	}
	view := m.View()
	if !strings.Contains(view, "Final") || !strings.Contains(view, "summary") || strings.Contains(view, "Final streamed tail") {
		t.Fatalf("expected finalized answer replacing streaming buffer:\n%s", view)
	}
}

func TestStreamingCancelCtrlCAndSlashModelStatus(t *testing.T) {
	// 1. Ctrl+C cancellation clears streaming buffer cleanly.
	ag := &fakeAgent{block: true}
	opts := testOptions(ag, newTestRecorder())
	opts.Stream = true
	m := NewModel(context.Background(), opts)
	defer m.Shutdown()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	m.composer.SetValue("Stream then cancel")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventTokenDelta, Turn: 1, Message: "Partial streamed chunk"}))
	if !strings.Contains(m.View(), "Partial streamed chunk") {
		t.Fatalf("expected partial streamed chunk before cancel:\n%s", m.View())
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !m.cancelling {
		t.Fatal("expected cancelling=true after Ctrl+C during busy turn")
	}
	// Deltas arriving after Ctrl+C while cancelling must be ignored.
	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventTokenDelta, Turn: 1, Message: "post-cancel delta"}))
	if strings.Contains(m.streamingBuf.String(), "post-cancel delta") || strings.Contains(m.View(), "post-cancel delta") {
		t.Fatalf("expected EventTokenDelta ignored after Ctrl+C:\n%s", m.View())
	}

	m.Update(askResultMsg{question: "Stream then cancel", err: context.Canceled})
	if m.busy || m.cancelling || m.streamingBuf.Len() != 0 {
		t.Fatalf("expected busy=false, cancelling=false, and empty streamingBuf after cancel, busy=%v cancelling=%v len=%d", m.busy, m.cancelling, m.streamingBuf.Len())
	}
	view := m.View()
	if !strings.Contains(view, "Turn cancelled.") || strings.Contains(view, "Partial streamed chunk") {
		t.Fatalf("expected Turn cancelled and cleared streaming chunk:\n%s", view)
	}

	// Stale EventTokenDelta arriving while idle (!m.busy) must be ignored.
	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventTokenDelta, Turn: 1, Message: "stale idle delta"}))
	if m.streamingBuf.Len() != 0 || strings.Contains(m.View(), "stale idle delta") {
		t.Fatalf("expected stale EventTokenDelta while idle to be ignored:\n%s", m.View())
	}

	// 2. /model shows stream: on when Stream=true and stream: off when Stream=false.
	m.composer.SetValue("/model")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.View(), "stream: on") {
		t.Fatalf("expected /model to show stream: on:\n%s", m.View())
	}

	optsOff := testOptions(&fakeAgent{}, newTestRecorder())
	optsOff.Stream = false
	mOff := NewModel(context.Background(), optsOff)
	mOff.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	mOff.composer.SetValue("/model")
	mOff.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(mOff.View(), "stream: off") {
		t.Fatalf("expected /model to show stream: off:\n%s", mOff.View())
	}
}

func TestTranscriptEntriesCacheDuringStreaming(t *testing.T) {
	opts := testOptions(&fakeAgent{}, newTestRecorder())
	opts.Stream = true
	m := NewModel(context.Background(), opts)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	m.Update(askResultMsg{
		question: "q1",
		result: agent.AnswerResult{
			Answer:    "First finalized answer [gateway.log:8].",
			ToolTrace: []agent.ToolExecution{{Name: "query_logs", Arguments: "{}", Output: "{}"}},
		},
	})
	if !m.cachedEntriesValid {
		t.Fatal("expected cachedEntriesValid=true after askResultMsg")
	}
	cachedBeforeStream := m.cachedEntriesRendered

	// Streaming deltas and spinner ticks must reuse the cached finalized prefix.
	m.composer.SetValue("q2")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	cachedDuringTurn := m.cachedEntriesRendered
	m.Update(agentEventMsg(agent.AgentEvent{Type: agent.EventTokenDelta, Turn: 1, Message: "streaming..."}))
	m.Update(m.spinner.Tick())
	if !m.cachedEntriesValid || m.cachedEntriesRendered != cachedDuringTurn || cachedDuringTurn == cachedBeforeStream {
		t.Fatal("expected finalized entries cache to stay valid and invariant during streaming deltas and spinner ticks")
	}
	m.Update(askResultMsg{question: "q2", result: agent.AnswerResult{Answer: "Second answer."}})

	// Ctrl+T must invalidate and rebuild the cache with expanded tool cards.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	if !m.cachedEntriesValid || !strings.Contains(m.cachedEntriesRendered, "query_logs") {
		t.Fatal("expected Ctrl+T to refresh cached entries with expanded tool details")
	}

	// WindowSizeMsg with new width updates cachedEntriesWrapW.
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 24})
	if !m.cachedEntriesValid || m.cachedEntriesWrapW != 58 {
		t.Fatalf("expected cache rebuilt for wrapW=58, valid=%v wrapW=%d", m.cachedEntriesValid, m.cachedEntriesWrapW)
	}
}

type testProgramModel struct {
	*Model
	onAskResult chan struct{}
}

func (w *testProgramModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := w.Model.Update(msg)
	if _, ok := msg.(askResultMsg); ok && w.onAskResult != nil {
		select {
		case <-w.onAskResult:
		default:
			close(w.onAskResult)
		}
	}
	return w, cmd
}

func TestHeadlessProgramStreamingEventChannel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	eventCh := make(chan agent.AgentEvent, 16)
	ag := &streamingFakeAgent{eventCh: eventCh, done: make(chan struct{})}
	opts := testOptions(ag, newTestRecorder())
	opts.EventCh = eventCh
	opts.Stream = true

	m := NewModel(ctx, opts)
	wrapped := &testProgramModel{Model: m, onAskResult: make(chan struct{})}
	p := tea.NewProgram(
		wrapped,
		tea.WithInput(nil),
		tea.WithOutput(io.Discard),
		tea.WithoutRenderer(),
		tea.WithoutSignalHandler(),
		tea.WithContext(ctx),
	)
	done := make(chan error, 1)
	go func() {
		_, err := p.Run()
		done <- err
	}()

	p.Send(tea.WindowSizeMsg{Width: 80, Height: 24})
	p.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("stream check")})
	p.Send(tea.KeyMsg{Type: tea.KeyEnter})

	select {
	case <-ag.done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for streamingFakeAgent to finish")
	}
	select {
	case <-wrapped.onAskResult:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Bubble Tea loop to process askResultMsg")
	}

	p.Send(tea.KeyMsg{Type: tea.KeyCtrlD})
	waitProgramAndShutdown(t, done, m)

	view := m.View()
	if !strings.Contains(view, "Streamed complete answer [gateway.log:8].") {
		t.Fatalf("expected finalized streamed answer in headless program view:\n%s", view)
	}
}

type streamingFakeAgent struct {
	eventCh chan<- agent.AgentEvent
	done    chan struct{}
}

func (s *streamingFakeAgent) Ask(_ context.Context, _ string) (agent.AnswerResult, error) {
	s.eventCh <- agent.AgentEvent{Type: agent.EventLLMStart, Turn: 1}
	s.eventCh <- agent.AgentEvent{Type: agent.EventTokenDelta, Turn: 1, Message: "Streamed "}
	s.eventCh <- agent.AgentEvent{Type: agent.EventTokenDelta, Turn: 1, Message: "complete answer [gateway.log:8]."}
	s.eventCh <- agent.AgentEvent{Type: agent.EventComplete, Turn: 1}
	if s.done != nil {
		close(s.done)
	}
	return agent.AnswerResult{
		Answer:    "Streamed complete answer [gateway.log:8].",
		TurnsUsed: 1,
	}, nil
}

func (s *streamingFakeAgent) ResetHistory() {}

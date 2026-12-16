package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/ersobong/dendro/internal/agent"
	"github.com/ersobong/dendro/internal/schema"
	"github.com/ersobong/dendro/internal/store"
	"github.com/ersobong/dendro/internal/transcript"
)

// Agent is the conversation backend interface required by the TUI.
type Agent interface {
	Ask(ctx context.Context, question string) (agent.AnswerResult, error)
	ResetHistory()
}

// Options configures a Dendro TUI session.
type Options struct {
	Agent         Agent
	Overview      store.OverviewReport
	Schema        schema.SchemaReport
	Recorder      *transcript.Recorder
	ModelName     string
	BaseURL       string
	ContextWindow int
	BuildInfo     string
	TargetPath    string
	EventCh       <-chan agent.AgentEvent
	Stream        bool
}

type transcriptEntry struct {
	User      string
	Assistant string
	ToolTrace []agent.ToolExecution
	System    string
	Error     string
}

type agentEventMsg agent.AgentEvent

type askResultMsg struct {
	question string
	result   agent.AnswerResult
	err      error
	duration time.Duration
}

// Model implements tea.Model for the 3-zone Dendro chat interface.
type Model struct {
	ctx       context.Context
	runCtx    context.Context
	runCancel context.CancelFunc
	askWG     *sync.WaitGroup
	opts      Options

	styles    Styles
	viewport  viewport.Model
	composer  textarea.Model
	spinner   spinner.Model
	inspector Inspector

	width      int
	height     int
	autoScroll bool

	entries               []transcriptEntry
	history               []string
	historyIdx            int
	turnCounter           int
	busy                  bool
	cancelling            bool
	turnStart             time.Time
	cancelTurn            context.CancelFunc
	liveEvents            []string
	streamingBuf          strings.Builder
	cachedEntriesRendered string
	cachedEntriesValid    bool
	cachedEntriesWrapW    int
	cachedEntriesExpanded bool
	showToolsExpanded     bool
	showInspector         bool
	showHelp              bool
	exportMode            bool
	exportInput           string
}

// NewModel initializes a Bubble Tea Model for Dendro chat.
func NewModel(ctx context.Context, opts Options) *Model {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, runCancel := context.WithCancel(ctx)
	st := DefaultStyles()

	ta := textarea.New()
	ta.Placeholder = "Ask about your logs, or type /help (? for shortcuts)..."
	ta.ShowLineNumbers = false
	ta.SetHeight(3)
	ta.SetWidth(74)
	ta.Focus()

	vp := viewport.New(80, 15)
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = st.ToolSpinner

	insp := NewInspector()

	m := &Model{
		ctx:        ctx,
		runCtx:     runCtx,
		runCancel:  runCancel,
		askWG:      &sync.WaitGroup{},
		opts:       opts,
		styles:     st,
		viewport:   vp,
		composer:   ta,
		spinner:    sp,
		inspector:  insp,
		width:      80,
		height:     24,
		autoScroll: true,
		historyIdx: -1,
	}
	m.entries = append(m.entries, transcriptEntry{
		System: "Dendro chat ready. Press ? for keybindings, Tab for log/schema inspector, Ctrl+E to export Markdown.",
	})
	m.recalcLayout()
	return m
}

// Shutdown cancels any active turn/program context and waits for in-flight Ask goroutines to finish.
func (m *Model) Shutdown() {
	if m.cancelTurn != nil {
		m.cancelTurn()
		m.cancelTurn = nil
	}
	if m.runCancel != nil {
		m.runCancel()
	}
	if m.askWG != nil {
		waitDone := make(chan struct{})
		go func() {
			m.askWG.Wait()
			close(waitDone)
		}()
		for {
			select {
			case <-waitDone:
				return
			case _, ok := <-m.opts.EventCh:
				if !ok {
					<-waitDone
					return
				}
			}
		}
	}
}

// Run starts the full-screen Bubble Tea TUI program and waits for in-flight work before returning.
func Run(ctx context.Context, opts Options) error {
	if opts.Agent == nil {
		return errors.New("agent must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m := NewModel(ctx, opts)
	defer m.Shutdown()
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithContext(ctx))
	_, err := p.Run()
	return err
}

// Init starts cursor blink and optional AgentEvent subscription.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, waitForEventCmd(m.runCtx, m.opts.EventCh))
}

func waitForEventCmd(ctx context.Context, ch <-chan agent.AgentEvent) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-ch:
			if !ok {
				return nil
			}
			return agentEventMsg(ev)
		}
	}
}

func waitForAskResultCmd(ctx context.Context, resCh <-chan askResultMsg) tea.Cmd {
	return func() tea.Msg {
		select {
		case res := <-resCh:
			return res
		case <-ctx.Done():
			return nil
		}
	}
}

func (m *Model) triggerQuit() tea.Cmd {
	if m.cancelTurn != nil {
		m.cancelTurn()
		m.cancelTurn = nil
	}
	return tea.Quit
}

// Update processes Bubble Tea messages.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = max(1, msg.Width)
		m.height = max(1, msg.Height)
		m.invalidateEntriesCache()
		m.recalcLayout()
		if m.showInspector {
			m.inspector.Refresh(m.opts.Overview, m.opts.Schema, m.styles)
		}
		return m, nil

	case tea.MouseMsg:
		if m.showInspector {
			return m, m.inspector.Update(msg)
		}
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		m.autoScroll = m.viewport.AtBottom()
		return m, cmd

	case spinner.TickMsg:
		if m.busy {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			m.refreshViewport()
			return m, cmd
		}
		return m, nil

	case agentEventMsg:
		ev := agent.AgentEvent(msg)
		switch ev.Type {
		case agent.EventTokenDelta:
			if m.busy && !m.cancelling && ev.Message != "" {
				m.streamingBuf.WriteString(ev.Message)
				m.refreshViewport()
			}
		case agent.EventLLMStart, agent.EventToolStart:
			if !m.cancelling {
				m.streamingBuf.Reset()
				if line := formatAgentEvent(ev); line != "" {
					m.liveEvents = append(m.liveEvents, line)
					if len(m.liveEvents) > 6 {
						m.liveEvents = m.liveEvents[len(m.liveEvents)-6:]
					}
				}
				m.refreshViewport()
			}
		default:
			if line := formatAgentEvent(ev); line != "" {
				m.liveEvents = append(m.liveEvents, line)
				if len(m.liveEvents) > 6 {
					m.liveEvents = m.liveEvents[len(m.liveEvents)-6:]
				}
				m.refreshViewport()
			}
		}
		return m, waitForEventCmd(m.runCtx, m.opts.EventCh)

	case askResultMsg:
		m.busy = false
		m.cancelling = false
		if m.cancelTurn != nil {
			m.cancelTurn()
			m.cancelTurn = nil
		}
		m.streamingBuf.Reset()
		m.liveEvents = nil
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) {
				m.entries = append(m.entries, transcriptEntry{System: "Turn cancelled."})
			} else {
				m.entries = append(m.entries, transcriptEntry{Error: msg.err.Error()})
			}
		} else {
			m.turnCounter++
			if m.opts.Recorder != nil {
				m.opts.Recorder.AddTurn(msg.question, msg.result.Answer, msg.result.ToolTrace, msg.duration)
			}
			m.entries = append(m.entries, transcriptEntry{
				Assistant: msg.result.Answer,
				ToolTrace: msg.result.ToolTrace,
			})
		}
		m.invalidateEntriesCache()
		m.recalcLayout()
		return m, nil

	case tea.KeyMsg:
		return m.handleKeyMsg(msg)
	}

	if !m.showInspector && !m.showHelp && !m.exportMode {
		var cmd tea.Cmd
		m.composer, cmd = m.composer.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Model) handleKeyMsg(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+d" {
		return m, m.triggerQuit()
	}
	if m.showHelp {
		if key == "esc" || key == "?" || key == "q" || key == "enter" {
			m.showHelp = false
		}
		return m, nil
	}
	if m.showInspector {
		switch key {
		case "esc", "tab", "f2":
			m.showInspector = false
		case "1":
			m.inspector.SetTab(TabOverview, m.opts.Overview, m.opts.Schema, m.styles)
		case "2":
			m.inspector.SetTab(TabFiles, m.opts.Overview, m.opts.Schema, m.styles)
		case "3":
			m.inspector.SetTab(TabSchema, m.opts.Overview, m.opts.Schema, m.styles)
		case "left", "h":
			m.inspector.PrevTab(m.opts.Overview, m.opts.Schema, m.styles)
		case "right", "l":
			m.inspector.NextTab(m.opts.Overview, m.opts.Schema, m.styles)
		default:
			return m, m.inspector.Update(msg)
		}
		return m, nil
	}
	if m.exportMode {
		switch msg.Type {
		case tea.KeyEnter:
			m.exportMode = false
			m.performExport(m.exportInput)
			m.invalidateEntriesCache()
			m.recalcLayout()
		case tea.KeyEsc:
			m.exportMode = false
			m.recalcLayout()
		case tea.KeyBackspace:
			if len(m.exportInput) > 0 {
				_, size := utf8.DecodeLastRuneInString(m.exportInput)
				m.exportInput = m.exportInput[:len(m.exportInput)-size]
			}
		case tea.KeyRunes:
			m.exportInput += string(msg.Runes)
		case tea.KeySpace:
			m.exportInput += " "
		}
		return m, nil
	}

	switch key {
	case "ctrl+c":
		if m.busy && m.cancelTurn != nil {
			m.cancelling = true
			m.cancelTurn()
			if len(m.liveEvents) == 0 || m.liveEvents[len(m.liveEvents)-1] != "Cancelling turn..." {
				m.liveEvents = append(m.liveEvents, "Cancelling turn...")
			}
			m.refreshViewport()
			return m, nil
		}
		if m.composer.Value() != "" {
			m.composer.SetValue("")
			return m, nil
		}
		m.entries = append(m.entries, transcriptEntry{System: "Press Ctrl+D or type /quit to exit."})
		m.invalidateEntriesCache()
		m.refreshViewport()
		return m, nil
	case "ctrl+t":
		m.showToolsExpanded = !m.showToolsExpanded
		m.invalidateEntriesCache()
		m.refreshViewport()
		return m, nil
	case "tab", "f2":
		m.showInspector = true
		m.inspector.SetSize(m.width, m.height)
		m.inspector.Refresh(m.opts.Overview, m.opts.Schema, m.styles)
		return m, nil
	case "ctrl+e":
		m.exportMode = true
		m.exportInput = transcript.DefaultFilename(time.Now())
		m.recalcLayout()
		return m, nil
	case "?":
		if strings.TrimSpace(m.composer.Value()) == "" {
			m.showHelp = true
			return m, nil
		}
	case "pgup", "pgdown", "ctrl+u":
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		m.autoScroll = m.viewport.AtBottom()
		return m, cmd
	case "home":
		m.viewport.GotoTop()
		m.autoScroll = false
		return m, nil
	case "end":
		m.viewport.GotoBottom()
		m.autoScroll = true
		return m, nil
	case "alt+enter", "shift+enter":
		m.composer.InsertString("\n")
		return m, nil
	case "up":
		if m.composer.Line() == 0 && len(m.history) > 0 {
			if m.historyIdx == -1 {
				m.historyIdx = len(m.history) - 1
			} else if m.historyIdx > 0 {
				m.historyIdx--
			}
			m.composer.SetValue(m.history[m.historyIdx])
			return m, nil
		}
	case "down":
		if m.composer.Line() == m.composer.LineCount()-1 && m.historyIdx != -1 {
			if m.historyIdx < len(m.history)-1 {
				m.historyIdx++
				m.composer.SetValue(m.history[m.historyIdx])
			} else {
				m.historyIdx = -1
				m.composer.SetValue("")
			}
			return m, nil
		}
	case "enter":
		if m.busy {
			return m, nil
		}
		txt := strings.TrimSpace(m.composer.Value())
		if txt == "" {
			return m, nil
		}
		m.history = append(m.history, txt)
		m.historyIdx = -1
		m.composer.SetValue("")
		if strings.HasPrefix(txt, "/") {
			return m.handleSlashCommand(txt)
		}
		m.entries = append(m.entries, transcriptEntry{User: txt})
		m.invalidateEntriesCache()
		m.busy = true
		m.cancelling = false
		m.turnStart = time.Now()
		m.streamingBuf.Reset()
		m.liveEvents = nil
		m.autoScroll = true
		turnCtx, cancel := context.WithCancel(m.runCtx)
		m.cancelTurn = cancel
		resCh := make(chan askResultMsg, 1)
		if m.askWG != nil {
			m.askWG.Add(1)
		}
		ag := m.opts.Agent
		wg := m.askWG
		go func() {
			if wg != nil {
				defer wg.Done()
			}
			start := time.Now()
			res, err := ag.Ask(turnCtx, txt)
			resCh <- askResultMsg{
				question: txt,
				result:   res,
				err:      err,
				duration: time.Since(start),
			}
		}()
		m.recalcLayout()
		return m, tea.Batch(m.spinner.Tick, waitForAskResultCmd(m.runCtx, resCh))
	}

	var cmd tea.Cmd
	m.composer, cmd = m.composer.Update(msg)
	return m, cmd
}

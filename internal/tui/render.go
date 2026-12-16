package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/ersobong/dendro/internal/agent"
	"github.com/ersobong/dendro/internal/transcript"
)

func (m *Model) handleSlashCommand(raw string) (tea.Model, tea.Cmd) {
	parts := strings.Fields(raw)
	if len(parts) == 0 {
		return m, nil
	}
	cmd := strings.ToLower(parts[0])
	switch cmd {
	case "/help":
		m.showHelp = true
	case "/overview":
		m.entries = append(m.entries, transcriptEntry{System: formatOverview(m.opts.Overview, m.styles)})
	case "/files":
		w := m.viewport.Width - 2
		if w < 20 {
			w = max(1, m.viewport.Width)
		}
		m.entries = append(m.entries, transcriptEntry{System: formatFiles(m.opts.Overview, m.styles, w)})
	case "/schema":
		m.entries = append(m.entries, transcriptEntry{System: formatSchema(m.opts.Schema, m.styles)})
	case "/model":
		streamStatus := "off"
		if m.opts.Stream {
			streamStatus = "on"
		}
		m.entries = append(m.entries, transcriptEntry{
			System: fmt.Sprintf("BaseURL: %s | Model: %s | ContextWindow: %d | stream: %s", m.opts.BaseURL, m.opts.ModelName, m.opts.ContextWindow, streamStatus),
		})
	case "/version":
		info := m.opts.BuildInfo
		if info == "" {
			info = "dendro"
		}
		m.entries = append(m.entries, transcriptEntry{System: info})
	case "/export":
		rest := strings.TrimSpace(raw[len(parts[0]):])
		m.performExport(rest)
	case "/reset":
		if m.opts.Agent != nil {
			m.opts.Agent.ResetHistory()
		}
		if m.opts.Recorder != nil {
			m.opts.Recorder.Reset()
		}
		m.entries = []transcriptEntry{{System: "History reset."}}
		m.turnCounter = 0
	case "/clear":
		m.entries = nil
	case "/quit", "/exit":
		return m, m.triggerQuit()
	default:
		m.entries = append(m.entries, transcriptEntry{Error: fmt.Sprintf("unknown command: %s", parts[0])})
	}
	m.autoScroll = true
	m.invalidateEntriesCache()
	m.refreshViewport()
	return m, nil
}

func (m *Model) invalidateEntriesCache() {
	m.cachedEntriesValid = false
}

func (m *Model) renderEntriesPrefix(wrapW int) string {
	if m.cachedEntriesValid && m.cachedEntriesWrapW == wrapW && m.cachedEntriesExpanded == m.showToolsExpanded {
		return m.cachedEntriesRendered
	}
	var sb strings.Builder
	for _, e := range m.entries {
		if e.User != "" {
			sb.WriteString(m.styles.UserHeader.Render("You") + "\n")
			sb.WriteString(lipgloss.NewStyle().Width(wrapW).Render(e.User) + "\n\n")
		}
		if e.Assistant != "" {
			sb.WriteString(m.styles.AssistantHeader.Render("Dendro") + "\n")
			sb.WriteString(RenderMarkdown(e.Assistant, wrapW, m.styles))
			if len(e.ToolTrace) > 0 {
				if m.showToolsExpanded {
					for i, tc := range e.ToolTrace {
						status := m.styles.ToolStatusOK.Render("ok")
						if tc.IsError {
							status = m.styles.ToolStatusErr.Render("error")
						}
						card := fmt.Sprintf("Tool %d: %s (%s)\nArgs: %s", i+1, m.styles.ToolName.Render(tc.Name), status, tc.Arguments)
						sb.WriteString(m.styles.ToolCard.Width(wrapW).Render(card) + "\n")
					}
				} else {
					summary := fmt.Sprintf("Tool Calls: %d — press Ctrl+T to expand", len(e.ToolTrace))
					sb.WriteString(m.styles.Muted.Render(summary) + "\n")
				}
			}
			sb.WriteString("\n")
		}
		if e.System != "" {
			sb.WriteString(m.styles.SystemHeader.Render("System") + "\n")
			sb.WriteString(lipgloss.NewStyle().Width(wrapW).Render(e.System) + "\n\n")
		}
		if e.Error != "" {
			sb.WriteString(m.styles.ErrorHeader.Render("Error") + "\n")
			sb.WriteString(m.styles.ErrorBody.Width(wrapW).Render(e.Error) + "\n\n")
		}
	}
	m.cachedEntriesRendered = sb.String()
	m.cachedEntriesValid = true
	m.cachedEntriesWrapW = wrapW
	m.cachedEntriesExpanded = m.showToolsExpanded
	return m.cachedEntriesRendered
}

func (m *Model) performExport(rawArgs string) {
	if m.opts.Recorder == nil {
		m.entries = append(m.entries, transcriptEntry{Error: "transcript recorder unavailable"})
		return
	}
	path, clean, err := transcript.ParseExportArgs(rawArgs)
	if err != nil {
		m.entries = append(m.entries, transcriptEntry{Error: fmt.Sprintf("export failed: %v", err)})
		return
	}
	outPath, err := m.opts.Recorder.WriteMarkdownFile(path, transcript.ExportOptions{
		IncludeTools: !clean,
		ExportedAt:   time.Now().UTC(),
	})
	if err != nil {
		m.entries = append(m.entries, transcriptEntry{Error: fmt.Sprintf("export failed: %v", err)})
		return
	}
	mode := "full"
	if clean {
		mode = "clean"
	}
	m.entries = append(m.entries, transcriptEntry{
		System: fmt.Sprintf("Exported %s transcript to %s", mode, outPath),
	})
}

func (m *Model) bottomBoxStyle() lipgloss.Style {
	box := m.styles.ComposerBox
	if m.exportMode {
		box = m.styles.ExportPromptBox
	} else if m.busy {
		box = m.styles.ComposerBusyBox
	}
	if m.height < 14 {
		box = box.Padding(0, 1)
	}
	return box
}

func (m *Model) recalcLayout() {
	if m.height < 16 {
		m.composer.SetHeight(1)
	} else {
		m.composer.SetHeight(3)
	}
	box := m.bottomBoxStyle()
	frameW, _ := box.GetFrameSize()
	m.composer.SetWidth(max(1, m.width-frameW))
	m.inspector.SetSize(m.width, m.height)

	topH := lipgloss.Height(m.renderTopBar())
	botH := lipgloss.Height(m.renderBottom())
	footH := lipgloss.Height(m.renderFooter())
	m.viewport.Width = max(1, m.width)
	m.viewport.Height = max(1, m.height-topH-botH-footH)
	m.refreshViewport()
}

func (m *Model) renderTopBar() string {
	formats := sortedKeys(m.opts.Overview.FormatCounts)
	fmtLabel := "none"
	if len(formats) > 0 {
		fmtLabel = strings.Join(formats, ",")
	}
	cwLabel := formatContextWindow(m.opts.ContextWindow)
	status := fmt.Sprintf(
		"%s %s | %s %d %s %d | %s%s | %s%s (%s) | %s %d",
		m.styles.TopBarKey.Render("Target:"), m.opts.TargetPath,
		m.styles.TopBarKey.Render("Files:"), m.opts.Overview.TotalFiles,
		m.styles.TopBarKey.Render("Lines:"), m.opts.Overview.TotalLines,
		"", fmtLabel,
		"", m.opts.ModelName, cwLabel,
		m.styles.TopBarKey.Render("Turns:"), m.turnCounter,
	)
	status = strings.ReplaceAll(status, "\n", " ")
	w := max(1, m.width)
	return m.styles.TopBar.MaxWidth(w).MaxHeight(1).Render(ansi.Truncate(status, w, ""))
}

func (m *Model) renderBottom() string {
	box := m.bottomBoxStyle()
	frameW, _ := box.GetFrameSize()
	innerW := max(1, m.width-frameW)
	if m.exportMode {
		prompt := ansi.Truncate(fmt.Sprintf("Export path (--clean supported): %s_", m.exportInput), innerW, "")
		return box.MaxWidth(max(1, m.width)).Render(prompt)
	}
	return box.MaxWidth(max(1, m.width)).Render(m.composer.View())
}

func (m *Model) renderFooter() string {
	hints := m.styles.FooterKey.Render("Enter") + " Send " +
		m.styles.FooterKey.Render("Tab") + " Inspector " +
		m.styles.FooterKey.Render("Ctrl+T") + " Tools " +
		m.styles.FooterKey.Render("Ctrl+E") + " Export " +
		m.styles.FooterKey.Render("Ctrl+C") + " Cancel " +
		m.styles.FooterKey.Render("Ctrl+D") + " Quit " +
		m.styles.FooterKey.Render("?") + " Help"
	hints = strings.ReplaceAll(hints, "\n", " ")
	w := max(1, m.width)
	return m.styles.FooterBar.MaxWidth(w).MaxHeight(1).Render(ansi.Truncate(hints, w, ""))
}

func (m *Model) refreshViewport() {
	wrapW := m.viewport.Width - 2
	if wrapW < 20 {
		wrapW = max(1, m.viewport.Width)
	}
	var sb strings.Builder
	sb.WriteString(m.renderEntriesPrefix(wrapW))

	if m.busy {
		if strings.TrimSpace(m.streamingBuf.String()) != "" {
			sb.WriteString(m.styles.AssistantHeader.Render("Dendro") + "\n")
			sb.WriteString(RenderMarkdown(m.streamingBuf.String(), wrapW, m.styles))
			sb.WriteString("\n")
		}
		elapsed := time.Since(m.turnStart).Truncate(100 * time.Millisecond)
		sb.WriteString(fmt.Sprintf("%s Investigating logs (%s)...\n", m.spinner.View(), elapsed))
		for _, line := range m.liveEvents {
			sb.WriteString(m.styles.Muted.Render("  • "+line) + "\n")
		}
	}

	m.viewport.SetContent(sb.String())
	if m.autoScroll {
		m.viewport.GotoBottom()
	}
}

// View renders the active 3-zone TUI or active overlay.
func (m *Model) View() string {
	w := max(1, m.width)
	h := max(1, m.height)
	if m.showInspector {
		return m.inspector.View(m.styles)
	}
	if m.showHelp {
		return lipgloss.NewStyle().MaxWidth(w).MaxHeight(h).Render(m.renderHelpOverlay())
	}

	view := lipgloss.JoinVertical(lipgloss.Left, m.renderTopBar(), m.viewport.View(), m.renderBottom(), m.renderFooter())
	return lipgloss.NewStyle().MaxWidth(w).MaxHeight(h).Render(view)
}

func (m *Model) renderHelpOverlay() string {
	lines := []string{
		m.styles.OverlayTitle.Render("Dendro TUI Keybindings & Commands"),
		"",
		"Keybindings:",
		"  Enter             Submit prompt or slash command",
		"  Up / Down         Cycle prompt history (at top/bottom line)",
		"  PgUp/PgDn/Mouse   Scroll transcript viewport",
		"  Tab / F2          Toggle Inspector overlay (Overview / Files / Schema)",
		"  Ctrl+T            Expand / collapse tool-call traces",
		"  Ctrl+E            Export session transcript to Markdown",
		"  Ctrl+C            Cancel active turn without exiting",
		"  Ctrl+D            Exit chat session",
		"  ?                 Toggle this help overlay",
		"",
		"Slash Commands:",
		"  /overview  /files  /schema  /model  /version",
		"  /export [--clean] [path]   /reset   /clear   /quit",
		"",
		m.styles.Muted.Render("Press Esc, ?, q, or Enter to close."),
	}
	w := max(1, m.width)
	h := max(1, m.height)
	box := m.styles.OverlayBox
	frameW, frameH := box.GetFrameSize()
	if h < frameH+3 || w < frameW+6 {
		box = box.Padding(0, 0)
		frameW, frameH = box.GetFrameSize()
	}
	innerW := max(1, w-frameW)
	innerH := max(1, h-frameH)
	if len(lines) > innerH {
		if innerH == 1 {
			lines = lines[:1]
		} else {
			footer := lines[len(lines)-1]
			lines = append(lines[:innerH-1], footer)
		}
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, innerW, "")
	}
	rendered := box.Render(strings.Join(lines, "\n"))
	return lipgloss.NewStyle().MaxWidth(w).MaxHeight(h).Render(rendered)
}

func formatAgentEvent(ev agent.AgentEvent) string {
	switch ev.Type {
	case agent.EventLLMStart:
		return fmt.Sprintf("Turn %d: reasoning with LLM...", ev.Turn)
	case agent.EventToolStart:
		if ev.Arguments != "" {
			return fmt.Sprintf("Running %s(%s)", ev.ToolName, ev.Arguments)
		}
		return fmt.Sprintf("Running %s", ev.ToolName)
	case agent.EventToolEnd:
		status := "ok"
		if ev.IsError {
			status = "error"
		}
		return fmt.Sprintf("Finished %s (%s, %s)", ev.ToolName, status, ev.Duration.Truncate(time.Millisecond))
	case agent.EventComplete:
		return ev.Message
	case agent.EventError:
		return "Error: " + ev.Message
	default:
		return ""
	}
}

func formatContextWindow(tokens int) string {
	if tokens <= 0 {
		return "auto"
	}
	if tokens%1024 == 0 {
		return fmt.Sprintf("%dK", tokens/1024)
	}
	if tokens >= 1024 {
		return fmt.Sprintf("%.1fK", float64(tokens)/1024.0)
	}
	return fmt.Sprintf("%d", tokens)
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

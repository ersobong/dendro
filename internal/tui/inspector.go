package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/ersobong/dendro/internal/parser"
	"github.com/ersobong/dendro/internal/schema"
	"github.com/ersobong/dendro/internal/store"
)

// InspectorTab represents the active tab in the inspector overlay.
type InspectorTab int

const (
	TabOverview InspectorTab = iota
	TabFiles
	TabSchema
)

func (t InspectorTab) String() string {
	switch t {
	case TabOverview:
		return "Overview"
	case TabFiles:
		return "Files"
	case TabSchema:
		return "Schema"
	default:
		return "Unknown"
	}
}

// Inspector holds the state for the overlay inspector.
type Inspector struct {
	ActiveTab InspectorTab
	vp        viewport.Model
	Width     int
	Height    int
}

// NewInspector creates a new Inspector with an empty viewport.
func NewInspector() Inspector {
	vp := viewport.New(0, 0)
	vp.YPosition = 0
	vp.SetContent("")
	return Inspector{ActiveTab: TabOverview, vp: vp}
}

// SetSize updates the inspector dimensions, subtracting border/padding and header/footer chrome.
func (i *Inspector) SetSize(width, height int) {
	i.Width = max(1, width)
	i.Height = max(1, height)
	frameW, frameH := DefaultStyles().OverlayBox.GetFrameSize()
	if i.Height < frameH+3 {
		frameH = 2
	}
	if i.Width < frameW+6 {
		frameW = 2
	}
	i.vp.Width = max(1, i.Width-frameW)
	i.vp.Height = max(1, i.Height-frameH-2)
}

// Refresh updates the viewport content based on the current active tab.
func (i *Inspector) Refresh(ov store.OverviewReport, rep schema.SchemaReport, st Styles) {
	switch i.ActiveTab {
	case TabOverview:
		i.vp.SetContent(formatOverview(ov, st))
	case TabFiles:
		i.vp.SetContent(formatFiles(ov, st, i.vp.Width))
	case TabSchema:
		i.vp.SetContent(formatSchema(rep, st))
	}
}

// SetTab changes the active tab, resets scroll to top, and refreshes content.
func (i *Inspector) SetTab(tab InspectorTab, ov store.OverviewReport, rep schema.SchemaReport, st Styles) {
	i.ActiveTab = tab
	i.Refresh(ov, rep, st)
	i.vp.GotoTop()
}

// NextTab moves to the next tab, resets scroll to top, and refreshes content.
func (i *Inspector) NextTab(ov store.OverviewReport, rep schema.SchemaReport, st Styles) {
	i.ActiveTab = (i.ActiveTab + 1) % 3
	i.Refresh(ov, rep, st)
	i.vp.GotoTop()
}

// PrevTab moves to the previous tab, resets scroll to top, and refreshes content.
func (i *Inspector) PrevTab(ov store.OverviewReport, rep schema.SchemaReport, st Styles) {
	i.ActiveTab = (i.ActiveTab + 2) % 3
	i.Refresh(ov, rep, st)
	i.vp.GotoTop()
}

// Update forwards messages to the viewport.
func (i *Inspector) Update(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	i.vp, cmd = i.vp.Update(msg)
	return cmd
}

// View renders the inspector overlay constrained to Width x Height.
func (i *Inspector) View(st Styles) string {
	tabs := []string{"Overview", "Files", "Schema"}
	var tabStr strings.Builder
	for idx, name := range tabs {
		if i.ActiveTab == InspectorTab(idx) {
			tabStr.WriteString(st.TabActive.Render(fmt.Sprintf("[%d] %s", idx+1, name)))
		} else {
			tabStr.WriteString(st.TabInactive.Render(fmt.Sprintf("[%d] %s", idx+1, name)))
		}
		if idx < len(tabs)-1 {
			tabStr.WriteString(" ")
		}
	}

	hint := st.FooterDesc.Render("←/→ or 1/2/3 switch tabs • ↑/↓/PgUp/PgDn scroll • Esc/Tab close")

	box := st.OverlayBox
	frameW, frameH := box.GetFrameSize()
	if i.Height > 0 && i.Height < frameH+3 {
		box = box.Padding(0, 0)
		frameW, frameH = box.GetFrameSize()
	}
	if i.Width > 0 && i.Width < frameW+6 {
		box = box.Padding(0, 0)
		frameW, frameH = box.GetFrameSize()
	}

	innerW := i.vp.Width
	if i.Width > 0 {
		innerW = max(1, i.Width-frameW)
	}
	innerH := i.vp.Height
	if i.Height > 0 {
		innerH = max(1, i.Height-frameH-2)
	}
	i.vp.Width = innerW
	i.vp.Height = innerH

	tabLine := ansi.Truncate(tabStr.String(), innerW, "")
	hintLine := ansi.Truncate(hint, innerW, "")
	body := i.vp.View()
	rendered := box.Render(lipgloss.JoinVertical(lipgloss.Left, tabLine, body, hintLine))
	if i.Width > 0 && i.Height > 0 {
		return lipgloss.NewStyle().MaxWidth(i.Width).MaxHeight(i.Height).Render(rendered)
	}
	return rendered
}

func formatOverview(ov store.OverviewReport, st Styles) string {
	var sb strings.Builder
	sb.WriteString(st.Heading1.Render("Overview"))
	sb.WriteString("\n")
	sb.WriteString(st.Heading2.Render("Summary"))
	sb.WriteString("\n")
	sb.WriteString(fmt.Sprintf("  Total files: %d\n", ov.TotalFiles))
	sb.WriteString(fmt.Sprintf("  Total lines: %d\n", ov.TotalLines))
	sb.WriteString(fmt.Sprintf("  Time range: %s to %s\n", formatTime(ov.MinTimestamp), formatTime(ov.MaxTimestamp)))

	sb.WriteString(st.Heading2.Render("Formats"))
	sb.WriteString("\n")
	for _, f := range sortedMap(ov.FormatCounts) {
		sb.WriteString(fmt.Sprintf("  %s: %d\n", f, ov.FormatCounts[f]))
	}

	sb.WriteString(st.Heading2.Render("Severity Counts"))
	sb.WriteString("\n")
	for _, s := range sortedSeverityMap(ov.SeverityCounts) {
		sb.WriteString(fmt.Sprintf("  %s: %d\n", s, ov.SeverityCounts[parser.Severity(s)]))
	}

	sb.WriteString(st.Heading2.Render("Warnings"))
	sb.WriteString("\n")
	anyWarn := false
	for _, f := range ov.Files {
		if len(f.Warnings) > 0 {
			anyWarn = true
			sb.WriteString(fmt.Sprintf("  %s:\n", f.RelPath))
			for _, w := range f.Warnings {
				sb.WriteString(st.WarnText.Render("    • "+w) + "\n")
			}
		}
	}
	if !anyWarn {
		sb.WriteString("  None\n")
	}
	return sb.String()
}

func formatFiles(ov store.OverviewReport, st Styles, width int) string {
	if width <= 0 {
		width = 80
	}
	var sb strings.Builder
	sb.WriteString(st.Heading1.Width(width).Render("Files"))
	sb.WriteString("\n")
	if width < 68 {
		for _, f := range ov.Files {
			line := fmt.Sprintf("  %s (%s, %d)", f.RelPath, f.Format, f.LineCount)
			sb.WriteString(ansi.Truncate(line, width, "…") + "\n")
			timeRange := fmt.Sprintf("    %s .. %s", formatCompactTime(f.MinTimestamp, 16), formatCompactTime(f.MaxTimestamp, 16))
			sb.WriteString(ansi.Truncate(timeRange, width, "…") + "\n")
			if len(f.Warnings) > 0 {
				warnLine := fmt.Sprintf("    warn: %s", strings.Join(f.Warnings, "; "))
				sb.WriteString(ansi.Truncate(warnLine, width, "…") + "\n")
			}
		}
		return sb.String()
	}

	avail := width - 7 // 2-space indent + 5 single-space column separators
	fmtW, linesW, timeW := 7, 7, 16
	if avail >= 100 {
		fmtW, linesW, timeW = 10, 10, 20
	}
	rem := avail - fmtW - linesW - 2*timeW
	warnW := max(4, rem/3)
	pathW := max(1, rem-warnW)

	header := fmt.Sprintf("  %s %s %s %s %s %s",
		padCell("Path", pathW),
		padCell("Format", fmtW),
		padCell("Lines", linesW),
		padCell("Min Time", timeW),
		padCell("Max Time", timeW),
		ansi.Truncate("Warnings", warnW, "…"),
	)
	sb.WriteString(header + "\n")
	sb.WriteString(strings.Repeat("-", lipgloss.Width(header)) + "\n")
	for _, f := range ov.Files {
		warnCol := "-"
		if len(f.Warnings) > 0 {
			warnCol = strings.Join(f.Warnings, "; ")
		}
		row := fmt.Sprintf("  %s %s %s %s %s %s",
			padCell(f.RelPath, pathW),
			padCell(f.Format, fmtW),
			padCell(fmt.Sprintf("%d", f.LineCount), linesW),
			padCell(formatCompactTime(f.MinTimestamp, timeW), timeW),
			padCell(formatCompactTime(f.MaxTimestamp, timeW), timeW),
			ansi.Truncate(warnCol, warnW, "…"),
		)
		sb.WriteString(row + "\n")
	}
	return sb.String()
}

func padCell(s string, w int) string {
	if w <= 0 {
		return ""
	}
	t := ansi.Truncate(s, w, "…")
	if gap := w - lipgloss.Width(t); gap > 0 {
		return t + strings.Repeat(" ", gap)
	}
	return t
}

func formatCompactTime(t time.Time, maxW int) string {
	if t.IsZero() {
		return "n/a"
	}
	if maxW >= 20 {
		return t.Format(time.RFC3339)
	}
	return t.Format("2006-01-02 15:04")
}

func formatSchema(rep schema.SchemaReport, st Styles) string {
	var sb strings.Builder
	sb.WriteString(st.Heading1.Render("Schema"))
	sb.WriteString("\n")
	sb.WriteString(st.Heading2.Render("Summary"))
	sb.WriteString("\n")
	sb.WriteString(fmt.Sprintf("  Total lines: %d\n", rep.TotalLines))
	sb.WriteString(fmt.Sprintf("  Sampled lines: %d\n", rep.SampledLines))
	sb.WriteString(fmt.Sprintf("  Formats: %v\n", sortedMapKeys(rep.Formats)))
	sb.WriteString(fmt.Sprintf("  Timestamp layouts: %v\n", rep.TimestampLayouts))
	sb.WriteString(fmt.Sprintf("  LLM enriched: %t\n", rep.LLMEnriched))
	if rep.LLMError != "" {
		sb.WriteString(fmt.Sprintf("  LLM error: %s\n", rep.LLMError))
	}

	sb.WriteString(st.Heading2.Render("Canonical Fields"))
	sb.WriteString("\n")
	for _, fp := range rep.CanonicalFields {
		sb.WriteString(fmt.Sprintf("  %s (%s) %s\n", fp.Name, fp.InferredType, fp.InferredMeaning))
	}

	sb.WriteString(st.Heading2.Render("Dynamic Fields"))
	sb.WriteString("\n")
	for _, fp := range rep.DynamicFields {
		sb.WriteString(fmt.Sprintf("  %s (%s) presence: %.2f%%, meaning: %s, semantic: %s, confidence: %s, inferred_by: %s\n",
			fp.Name, fp.InferredType, fp.PresenceRatio*100, fp.InferredMeaning, fp.SemanticType, fp.Confidence, fp.InferredBy))
		if len(fp.SampleValues) > 0 {
			sb.WriteString(fmt.Sprintf("    samples: %v\n", fp.SampleValues))
		}
	}
	return sb.String()
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "n/a"
	}
	return t.Format(time.RFC3339)
}

func sortedMap(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedMapKeys(m map[string]int) []string {
	return sortedMap(m)
}

func sortedSeverityMap(m map[parser.Severity]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, string(k))
	}
	sort.Strings(keys)
	return keys
}

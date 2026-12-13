package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"dendro/internal/parser"
	"dendro/internal/schema"
	"dendro/internal/store"
)

// InspectorTab represents the active tab in the inspector overlay.
// The String method returns a human‑readable name.
//
// The order of the constants determines the tab navigation order.
//
//go:generate stringer -type=InspectorTab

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
// It contains a viewport for scrolling content and tracks the active tab.
// Width and Height are used to size the viewport.
//
// The inspector is intentionally lightweight; it only renders text
// and delegates scrolling to the viewport component.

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

// SetSize updates the inspector viewport dimensions.
func (i *Inspector) SetSize(width, height int) {
	i.Width = width
	i.Height = height
	i.vp.Width = width
	i.vp.Height = height
}

// Refresh updates the viewport content based on the current active tab.
func (i *Inspector) Refresh(ov store.OverviewReport, rep schema.SchemaReport, st Styles) {
	switch i.ActiveTab {
	case TabOverview:
		i.vp.SetContent(formatOverview(ov, st))
	case TabFiles:
		i.vp.SetContent(formatFiles(ov, st))
	case TabSchema:
		i.vp.SetContent(formatSchema(rep, st))
	}
}

// SetTab changes the active tab and refreshes the content.
func (i *Inspector) SetTab(tab InspectorTab, ov store.OverviewReport, rep schema.SchemaReport, st Styles) {
	i.ActiveTab = tab
	i.Refresh(ov, rep, st)
}

// NextTab moves to the next tab, wrapping around.
func (i *Inspector) NextTab(ov store.OverviewReport, rep schema.SchemaReport, st Styles) {
	i.ActiveTab = (i.ActiveTab + 1) % 3
	i.Refresh(ov, rep, st)
}

// PrevTab moves to the previous tab, wrapping around.
func (i *Inspector) PrevTab(ov store.OverviewReport, rep schema.SchemaReport, st Styles) {
	i.ActiveTab = (i.ActiveTab + 2) % 3
	i.Refresh(ov, rep, st)
}

// Update forwards messages to the viewport.
func (i *Inspector) Update(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	i.vp, cmd = i.vp.Update(msg)
	return cmd
}

// View renders the inspector overlay.
func (i *Inspector) View(st Styles) string {
	// Header tabs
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

	// Footer hint
	hint := st.FooterDesc.Render("←/→ or 1/2/3 switch tabs • ↑/↓/PgUp/PgDn scroll • Esc close")

	// Combine
	body := i.vp.View()
	return st.OverlayBox.Render(lipgloss.JoinVertical(lipgloss.Left, tabStr.String(), body, hint))
}

// formatOverview renders the overview tab content.
func formatOverview(ov store.OverviewReport, st Styles) string {
	var sb strings.Builder
	sb.WriteString(st.Heading1.Render("Overview"))
	sb.WriteString("\n")
	sb.WriteString(st.Heading2.Render("Summary"))
	sb.WriteString("\n")
	sb.WriteString(fmt.Sprintf("  Total files: %d\n", ov.TotalFiles))
	sb.WriteString(fmt.Sprintf("  Total lines: %d\n", ov.TotalLines))
	sb.WriteString(fmt.Sprintf("  Time range: %s to %s\n", formatTime(ov.MinTimestamp), formatTime(ov.MaxTimestamp)))

	// Formats
	sb.WriteString(st.Heading2.Render("Formats"))
	sb.WriteString("\n")
	for _, f := range sortedMap(ov.FormatCounts) {
		sb.WriteString(fmt.Sprintf("  %s: %d\n", f, ov.FormatCounts[f]))
	}

	// Severity counts
	sb.WriteString(st.Heading2.Render("Severity Counts"))
	sb.WriteString("\n")
	for _, s := range sortedSeverityMap(ov.SeverityCounts) {
		sb.WriteString(fmt.Sprintf("  %s: %d\n", s, ov.SeverityCounts[parser.Severity(s)]))
	}

	// Warnings per file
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

// formatFiles renders the files tab content.
func formatFiles(ov store.OverviewReport, st Styles) string {
	var sb strings.Builder
	sb.WriteString(st.Heading1.Render("Files"))
	sb.WriteString("\n")
	header := fmt.Sprintf("  %-30s %-10s %-10s %-20s %-20s %-10s", "Path", "Format", "Lines", "Min Time", "Max Time", "Warnings")
	sb.WriteString(header + "\n")
	sb.WriteString(strings.Repeat("-", len(header)) + "\n")
	for _, f := range ov.Files {
		warnCol := "-"
		if len(f.Warnings) > 0 {
			warnCol = strings.Join(f.Warnings, "; ")
		}
		sb.WriteString(fmt.Sprintf("  %-30s %-10s %-10d %-20s %-20s %s\n", f.RelPath, f.Format, f.LineCount, formatTime(f.MinTimestamp), formatTime(f.MaxTimestamp), warnCol))
	}
	return sb.String()
}

// formatSchema renders the schema tab content.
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

// Helper: formatTime formats a time.Time or returns "n/a".
func formatTime(t time.Time) string {
	if t.IsZero() {
		return "n/a"
	}
	return t.Format(time.RFC3339)
}

// sortedMap returns a slice of keys sorted alphabetically.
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

// sortedSeverityMap returns a slice of severity keys sorted by string value.
func sortedSeverityMap(m map[parser.Severity]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, string(k))
	}
	sort.Strings(keys)
	return keys
}

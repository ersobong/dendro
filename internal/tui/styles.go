package tui

import (
	"github.com/charmbracelet/lipgloss"
)

// Styles holds all lipgloss styles used by the TUI.
// The fields are intentionally kept simple; the actual color values are
// chosen to provide a clean, professional look while respecting the
// terminal's color capabilities via AdaptiveColor.
//
// The struct is exported so that callers can tweak individual styles
// if desired.
//
// NOTE: The values are not exhaustive; only the fields referenced by
// the rest of the package are defined.
//
// The default values are provided by DefaultStyles.

type Styles struct {
	// Top status bar
	TopBar      lipgloss.Style
	TopBarKey   lipgloss.Style
	TopBarVal   lipgloss.Style
	TopBarBadge lipgloss.Style

	// Transcript blocks
	UserHeader      lipgloss.Style
	UserBody        lipgloss.Style
	AssistantHeader lipgloss.Style
	AssistantBody   lipgloss.Style
	SystemHeader    lipgloss.Style
	SystemBody      lipgloss.Style
	ErrorHeader     lipgloss.Style
	ErrorBody       lipgloss.Style
	Muted           lipgloss.Style
	Divider         lipgloss.Style

	// Markdown & citation styles
	Heading1      lipgloss.Style
	Heading2      lipgloss.Style
	Heading3      lipgloss.Style
	Bold          lipgloss.Style
	InlineCode    lipgloss.Style
	CodeBlock     lipgloss.Style
	CodeBlockLang lipgloss.Style
	ListBullet    lipgloss.Style
	Citation      lipgloss.Style

	// Tool call styles
	ToolCard      lipgloss.Style
	ToolName      lipgloss.Style
	ToolArgs      lipgloss.Style
	ToolStatusOK  lipgloss.Style
	ToolStatusErr lipgloss.Style
	ToolSpinner   lipgloss.Style

	// Overlay / Inspector / Help styles
	OverlayBox   lipgloss.Style
	OverlayTitle lipgloss.Style
	TabActive    lipgloss.Style
	TabInactive  lipgloss.Style
	TableHeader  lipgloss.Style
	TableRow     lipgloss.Style
	WarnText     lipgloss.Style

	// Bottom composer & footer styles
	ComposerBox     lipgloss.Style
	ComposerBusyBox lipgloss.Style
	FooterBar       lipgloss.Style
	FooterKey       lipgloss.Style
	FooterDesc      lipgloss.Style
	ExportPromptBox lipgloss.Style
}

// DefaultStyles returns a Styles instance with sensible defaults.
func DefaultStyles() Styles {
	// Helper to create adaptive colors.
	ac := func(fg, bg string) lipgloss.AdaptiveColor {
		return lipgloss.AdaptiveColor{Light: fg, Dark: bg}
	}

	// Common colors
	primary := ac("#1E90FF", "#1E90FF")    // DodgerBlue
	secondary := ac("#708090", "#708090")  // SlateGray
	success := ac("#32CD32", "#32CD32")    // LimeGreen
	errorColor := ac("#FF4500", "#FF4500") // OrangeRed
	mutedColor := ac("#A9A9A9", "#A9A9A9") // DarkGray

	// Build styles
	return Styles{
		// Top bar
		TopBar:      lipgloss.NewStyle().Background(primary).Foreground(lipgloss.Color("0")),
		TopBarKey:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("0")),
		TopBarVal:   lipgloss.NewStyle().Foreground(lipgloss.Color("0")),
		TopBarBadge: lipgloss.NewStyle().Background(lipgloss.Color("5")).Foreground(lipgloss.Color("0")),

		// Transcript blocks
		UserHeader:      lipgloss.NewStyle().Foreground(primary).Bold(true),
		UserBody:        lipgloss.NewStyle().Foreground(lipgloss.Color("7")),
		AssistantHeader: lipgloss.NewStyle().Foreground(success).Bold(true),
		AssistantBody:   lipgloss.NewStyle().Foreground(lipgloss.Color("7")),
		SystemHeader:    lipgloss.NewStyle().Foreground(secondary).Bold(true),
		SystemBody:      lipgloss.NewStyle().Foreground(lipgloss.Color("7")),
		ErrorHeader:     lipgloss.NewStyle().Foreground(errorColor).Bold(true),
		ErrorBody:       lipgloss.NewStyle().Foreground(lipgloss.Color("7")),
		Muted:           lipgloss.NewStyle().Foreground(mutedColor),
		Divider:         lipgloss.NewStyle().Foreground(lipgloss.Color("8")),

		// Markdown & citation
		Heading1:      lipgloss.NewStyle().Bold(true).Underline(true).MarginBottom(1),
		Heading2:      lipgloss.NewStyle().Bold(true).MarginBottom(1),
		Heading3:      lipgloss.NewStyle().Bold(true).MarginBottom(1),
		Bold:          lipgloss.NewStyle().Bold(true),
		InlineCode:    lipgloss.NewStyle().Background(lipgloss.Color("240")).Foreground(lipgloss.Color("7")),
		CodeBlock:     lipgloss.NewStyle().Background(lipgloss.Color("240")).Padding(0, 1),
		CodeBlockLang: lipgloss.NewStyle().Foreground(lipgloss.Color("5")),
		ListBullet:    lipgloss.NewStyle().Foreground(lipgloss.Color("5")),
		Citation:      lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true),

		// Tool call styles
		ToolCard:      lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 2),
		ToolName:      lipgloss.NewStyle().Bold(true),
		ToolArgs:      lipgloss.NewStyle().Foreground(lipgloss.Color("7")),
		ToolStatusOK:  lipgloss.NewStyle().Foreground(success),
		ToolStatusErr: lipgloss.NewStyle().Foreground(errorColor),
		ToolSpinner:   lipgloss.NewStyle().Foreground(lipgloss.Color("5")),

		// Overlay / Inspector / Help
		OverlayBox:   lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 2),
		OverlayTitle: lipgloss.NewStyle().Bold(true),
		TabActive:    lipgloss.NewStyle().Bold(true).Foreground(primary),
		TabInactive:  lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
		TableHeader:  lipgloss.NewStyle().Bold(true).Underline(true),
		TableRow:     lipgloss.NewStyle(),
		WarnText:     lipgloss.NewStyle().Foreground(errorColor),

		// Bottom composer & footer
		ComposerBox:     lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 2),
		ComposerBusyBox: lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 2),
		FooterBar:       lipgloss.NewStyle().Background(primary).Foreground(lipgloss.Color("0")),
		FooterKey:       lipgloss.NewStyle().Bold(true),
		FooterDesc:      lipgloss.NewStyle(),
		ExportPromptBox: lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 2),
	}
}

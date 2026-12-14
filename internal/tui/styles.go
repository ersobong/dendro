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
	// Helper to create adaptive colors for light and dark terminal backgrounds.
	ac := func(light, dark string) lipgloss.AdaptiveColor {
		return lipgloss.AdaptiveColor{Light: light, Dark: dark}
	}

	// Common high-contrast palette
	primary := ac("#1D4ED8", "#60A5FA")
	onPrimary := ac("#FFFFFF", "#0F172A")
	secondary := ac("#475569", "#94A3B8")
	success := ac("#15803D", "#4ADE80")
	errorColor := ac("#B91C1C", "#F87171")
	mutedColor := ac("#6B7280", "#9CA3AF")
	bodyText := ac("#1F2937", "#E5E7EB")
	codeBg := ac("#E5E7EB", "#1F2937")
	codeFg := ac("#111827", "#F3F4F6")
	accent := ac("#7C3AED", "#C084FC")
	citationColor := ac("#0E7490", "#22D3EE")

	// Build styles
	return Styles{
		// Top bar
		TopBar:      lipgloss.NewStyle().Background(primary).Foreground(onPrimary),
		TopBarKey:   lipgloss.NewStyle().Bold(true).Foreground(onPrimary),
		TopBarVal:   lipgloss.NewStyle().Foreground(onPrimary),
		TopBarBadge: lipgloss.NewStyle().Background(accent).Foreground(onPrimary),

		// Transcript blocks
		UserHeader:      lipgloss.NewStyle().Foreground(primary).Bold(true),
		UserBody:        lipgloss.NewStyle().Foreground(bodyText),
		AssistantHeader: lipgloss.NewStyle().Foreground(success).Bold(true),
		AssistantBody:   lipgloss.NewStyle().Foreground(bodyText),
		SystemHeader:    lipgloss.NewStyle().Foreground(secondary).Bold(true),
		SystemBody:      lipgloss.NewStyle().Foreground(bodyText),
		ErrorHeader:     lipgloss.NewStyle().Foreground(errorColor).Bold(true),
		ErrorBody:       lipgloss.NewStyle().Foreground(bodyText),
		Muted:           lipgloss.NewStyle().Foreground(mutedColor),
		Divider:         lipgloss.NewStyle().Foreground(mutedColor),

		// Markdown & citation
		Heading1:      lipgloss.NewStyle().Bold(true).Underline(true).MarginBottom(1),
		Heading2:      lipgloss.NewStyle().Bold(true).MarginBottom(1),
		Heading3:      lipgloss.NewStyle().Bold(true).MarginBottom(1),
		Bold:          lipgloss.NewStyle().Bold(true),
		InlineCode:    lipgloss.NewStyle().Background(codeBg).Foreground(codeFg),
		CodeBlock:     lipgloss.NewStyle().Background(codeBg).Foreground(codeFg).Padding(0, 1),
		CodeBlockLang: lipgloss.NewStyle().Foreground(accent),
		ListBullet:    lipgloss.NewStyle().Foreground(accent),
		Citation:      lipgloss.NewStyle().Foreground(citationColor).Bold(true),

		// Tool call styles
		ToolCard:      lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 2),
		ToolName:      lipgloss.NewStyle().Bold(true),
		ToolArgs:      lipgloss.NewStyle().Foreground(bodyText),
		ToolStatusOK:  lipgloss.NewStyle().Foreground(success),
		ToolStatusErr: lipgloss.NewStyle().Foreground(errorColor),
		ToolSpinner:   lipgloss.NewStyle().Foreground(accent),

		// Overlay / Inspector / Help
		OverlayBox:   lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 2),
		OverlayTitle: lipgloss.NewStyle().Bold(true),
		TabActive:    lipgloss.NewStyle().Bold(true).Foreground(primary),
		TabInactive:  lipgloss.NewStyle().Foreground(mutedColor),
		TableHeader:  lipgloss.NewStyle().Bold(true).Underline(true),
		TableRow:     lipgloss.NewStyle(),
		WarnText:     lipgloss.NewStyle().Foreground(errorColor),

		// Bottom composer & footer
		ComposerBox:     lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 2),
		ComposerBusyBox: lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 2),
		FooterBar:       lipgloss.NewStyle().Background(primary).Foreground(onPrimary),
		FooterKey:       lipgloss.NewStyle().Bold(true),
		FooterDesc:      lipgloss.NewStyle(),
		ExportPromptBox: lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 2),
	}
}

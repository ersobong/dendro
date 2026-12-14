package tui

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Precompiled regexes for performance and RE2 compatibility.
var (
	citationRe     = regexp.MustCompile(`\[[^\[\]\s]+:\d+(?:-\d+)?\]`)
	boldRe         = regexp.MustCompile(`\*\*(.+?)\*\*`)
	inlineCodeRe   = regexp.MustCompile("`([^`]+?)`")
	numberedListRe = regexp.MustCompile(`^\d+\. `)
)

// RenderMarkdown renders a subset of Markdown to terminal output using the provided Styles.
// It supports headings (#, ##, ###, ####), fenced code blocks, bullet and numbered lists,
// bold (**text**), inline code (`code`), and citations of the form [file:line] or [path/file.log:10-12].
// The output is wrapped to the specified width using lipgloss, which preserves ANSI escape sequences.
// If width <= 0, a default of 80 is used.
func RenderMarkdown(md string, width int, st Styles) string {
	if width <= 0 {
		width = 80
	}
	if width < 20 {
		width = 20
	}

	var out strings.Builder
	lines := strings.Split(md, "\n")
	inCodeBlock := false
	var codeLang string
	var codeLines []string

	for _, rawLine := range lines {
		line := rawLine
		// Handle fenced code blocks
		if strings.HasPrefix(line, "```") {
			if inCodeBlock {
				flushCodeBlock(&out, codeLang, codeLines, width, st)
				codeLines = nil
				codeLang = ""
				inCodeBlock = false
				continue
			}
			// Start of code block
			inCodeBlock = true
			codeLang = strings.TrimSpace(strings.TrimPrefix(line, "```"))
			continue
		}
		if inCodeBlock {
			codeLines = append(codeLines, line)
			continue
		}

		// Headings
		if strings.HasPrefix(line, "#### ") {
			content := strings.TrimSpace(line[5:])
			out.WriteString(st.Heading4().Width(width).Render(content) + "\n")
			continue
		}
		if strings.HasPrefix(line, "### ") {
			content := strings.TrimSpace(line[4:])
			out.WriteString(st.Heading3.Width(width).Render(content) + "\n")
			continue
		}
		if strings.HasPrefix(line, "## ") {
			content := strings.TrimSpace(line[3:])
			out.WriteString(st.Heading2.Width(width).Render(content) + "\n")
			continue
		}
		if strings.HasPrefix(line, "# ") {
			content := strings.TrimSpace(line[2:])
			out.WriteString(st.Heading1.Width(width).Render(content) + "\n")
			continue
		}

		// Lists
		trimmed := strings.TrimSpace(line)
		var listPrefix string
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "+ ") {
			listPrefix = st.ListBullet.Render("•") + " "
			line = trimmed[2:]
		} else if numberedListRe.MatchString(trimmed) {
			dot := strings.Index(trimmed, ". ")
			if dot >= 0 {
				listPrefix = st.ListBullet.Render(trimmed[:dot+1]) + " "
				line = trimmed[dot+2:]
			}
		}

		// Inline formatting
		line = listPrefix + applyInlineFormatting(line, st)

		// Wrap line
		wrapped := lipgloss.NewStyle().Width(width).Render(line)
		out.WriteString(wrapped + "\n")
	}
	// Flush any unclosed fenced code block at EOF
	if inCodeBlock {
		flushCodeBlock(&out, codeLang, codeLines, width, st)
	}

	return out.String()
}

func flushCodeBlock(out *strings.Builder, codeLang string, codeLines []string, width int, st Styles) {
	if codeLang != "" {
		out.WriteString(st.CodeBlockLang.Width(width).Render(codeLang) + "\n")
	}
	for _, cl := range codeLines {
		out.WriteString(st.CodeBlock.Width(width).Render(cl) + "\n")
	}
}

// applyInlineFormatting applies inline code, bold, and citations to a single line.
// Inline code spans are isolated first so bold and citation patterns inside backticks
// are rendered literally without injecting nested ANSI styling.
func applyInlineFormatting(s string, st Styles) string {
	codeSpans := inlineCodeRe.FindAllStringIndex(s, -1)
	if len(codeSpans) == 0 {
		return formatNonCodeSegment(s, st)
	}

	var sb strings.Builder
	last := 0
	for _, idx := range codeSpans {
		start, end := idx[0], idx[1]
		if start > last {
			sb.WriteString(formatNonCodeSegment(s[last:start], st))
		}
		inner := s[start+1 : end-1]
		sb.WriteString(st.InlineCode.Render(inner))
		last = end
	}
	if last < len(s) {
		sb.WriteString(formatNonCodeSegment(s[last:], st))
	}
	return sb.String()
}

func formatNonCodeSegment(s string, st Styles) string {
	// Bold (**text**)
	s = boldRe.ReplaceAllStringFunc(s, func(m string) string {
		inner := m[2 : len(m)-2]
		return st.Bold.Render(inner)
	})

	// Citations [file:line] or [path/file.log:10-12]
	// Manually handle matches to skip those followed by '('
	indices := citationRe.FindAllStringIndex(s, -1)
	if len(indices) == 0 {
		return s
	}
	var sb strings.Builder
	last := 0
	for _, idx := range indices {
		start, end := idx[0], idx[1]
		// Append text before match
		sb.WriteString(s[last:start])
		// Check if immediately followed by '('
		if end < len(s) && s[end] == '(' {
			// Skip rendering, keep original
			sb.WriteString(s[start:end])
		} else {
			sb.WriteString(st.Citation.Render(s[start:end]))
		}
		last = end
	}
	sb.WriteString(s[last:])
	return sb.String()
}

// Heading4 returns a style for level 4 headings.
func (st Styles) Heading4() lipgloss.Style {
	return st.Heading3 // fallback to Heading3
}

// HighlightCitations highlights citation patterns in a string using the provided Styles.
func HighlightCitations(s string, st Styles) string {
	return citationRe.ReplaceAllStringFunc(s, func(m string) string {
		return st.Citation.Render(m)
	})
}

package tui

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Precompiled regexes for performance and RE2 compatibility.
var (
	citationRe   = regexp.MustCompile(`\[[^\[\]\s]+:\d+(?:-\d+)?\]`)
	boldRe       = regexp.MustCompile(`\*\*(.+?)\*\*`)
	inlineCodeRe = regexp.MustCompile("`([^`]+?)`")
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
				// End of code block
				if codeLang != "" {
					out.WriteString(st.CodeBlockLang.Render(codeLang) + "\n")
				}
				for _, cl := range codeLines {
					out.WriteString(st.CodeBlock.Render(cl) + "\n")
				}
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
			out.WriteString(st.Heading4().Render(content) + "\n")
			continue
		}
		if strings.HasPrefix(line, "### ") {
			content := strings.TrimSpace(line[4:])
			out.WriteString(st.Heading3.Render(content) + "\n")
			continue
		}
		if strings.HasPrefix(line, "## ") {
			content := strings.TrimSpace(line[3:])
			out.WriteString(st.Heading2.Render(content) + "\n")
			continue
		}
		if strings.HasPrefix(line, "# ") {
			content := strings.TrimSpace(line[2:])
			out.WriteString(st.Heading1.Render(content) + "\n")
			continue
		}

		// Lists
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "+ ") {
			out.WriteString(st.ListBullet.Render("•") + " ")
			line = trimmed[2:]
		} else if matched, _ := regexp.MatchString(`^\d+\. `, trimmed); matched {
			dot := strings.Index(trimmed, ". ")
			if dot >= 0 {
				out.WriteString(st.ListBullet.Render(trimmed[:dot+1]) + " ")
				line = trimmed[dot+2:]
			}
		}

		// Inline formatting
		line = applyInlineFormatting(line, st)

		// Wrap line
		wrapped := lipgloss.NewStyle().Width(width).Render(line)
		out.WriteString(wrapped + "\n")
	}
	// Flush any unclosed fenced code block at EOF
	if inCodeBlock {
		if codeLang != "" {
			out.WriteString(st.CodeBlockLang.Render(codeLang) + "\n")
		}
		for _, cl := range codeLines {
			out.WriteString(st.CodeBlock.Render(cl) + "\n")
		}
	}

	return out.String()
}

// applyInlineFormatting applies bold, inline code, and citations to a single line.
func applyInlineFormatting(s string, st Styles) string {
	// Bold (**text**)
	s = boldRe.ReplaceAllStringFunc(s, func(m string) string {
		inner := m[2 : len(m)-2]
		return st.Bold.Render(inner)
	})

	// Inline code (`code`)
	s = inlineCodeRe.ReplaceAllStringFunc(s, func(m string) string {
		inner := m[1 : len(m)-1]
		return st.InlineCode.Render(inner)
	})

	// Citations [file:line] or [path/file.log:10-12]
	// Manually handle matches to skip those followed by '('
	indices := citationRe.FindAllStringIndex(s, -1)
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

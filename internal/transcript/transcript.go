package transcript

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/ersobong/dendro/internal/agent"
)

// SessionMeta holds metadata for a chat session.
type SessionMeta struct {
	Version       string
	Build         string
	Commit        string
	TargetPath    string
	TotalFiles    int
	TotalLines    int
	Formats       []string
	Model         string
	ContextWindow int
	StartedAt     time.Time
}

// Turn represents a single user-assistant interaction.
type Turn struct {
	Index     int
	Timestamp time.Time
	Question  string
	Answer    string
	Duration  time.Duration
	ToolTrace []agent.ToolExecution
}

// ExportOptions controls how a transcript is exported.
type ExportOptions struct {
	IncludeTools bool
	ExportedAt   time.Time
}

// Recorder records a session's turns and metadata.
type Recorder struct {
	meta  SessionMeta
	turns []Turn
}

// NewRecorder creates a new Recorder with the given metadata.
func NewRecorder(meta SessionMeta) *Recorder {
	formats := make([]string, len(meta.Formats))
	copy(formats, meta.Formats)
	meta.Formats = formats
	if meta.StartedAt.IsZero() {
		meta.StartedAt = time.Now().UTC()
	} else {
		meta.StartedAt = meta.StartedAt.UTC()
	}
	return &Recorder{meta: meta}
}

// Meta returns a defensive copy of the recorder's metadata.
func (r *Recorder) Meta() SessionMeta {
	meta := r.meta
	formats := make([]string, len(meta.Formats))
	copy(formats, meta.Formats)
	meta.Formats = formats
	return meta
}

// AddTurn records a new turn.
func (r *Recorder) AddTurn(question, answer string, toolTrace []agent.ToolExecution, duration time.Duration) {
	traceCopy := make([]agent.ToolExecution, len(toolTrace))
	copy(traceCopy, toolTrace)
	turn := Turn{
		Index:     len(r.turns) + 1,
		Timestamp: time.Now().UTC(),
		Question:  question,
		Answer:    answer,
		Duration:  duration,
		ToolTrace: traceCopy,
	}
	r.turns = append(r.turns, turn)
}

// Turns returns a defensive copy of all recorded turns.
func (r *Recorder) Turns() []Turn {
	turnsCopy := make([]Turn, len(r.turns))
	for i, t := range r.turns {
		traceCopy := make([]agent.ToolExecution, len(t.ToolTrace))
		copy(traceCopy, t.ToolTrace)
		turnsCopy[i] = Turn{
			Index:     t.Index,
			Timestamp: t.Timestamp,
			Question:  t.Question,
			Answer:    t.Answer,
			Duration:  t.Duration,
			ToolTrace: traceCopy,
		}
	}
	return turnsCopy
}

// Reset clears all recorded turns while preserving metadata.
func (r *Recorder) Reset() {
	r.turns = nil
}

// RenderMarkdown renders the transcript as Markdown.
func (r *Recorder) RenderMarkdown(opts ExportOptions) string {
	exportedAt := opts.ExportedAt
	if exportedAt.IsZero() {
		exportedAt = time.Now().UTC()
	} else {
		exportedAt = exportedAt.UTC()
	}

	var b strings.Builder
	b.WriteString("# Dendro Chat Transcript\n\n")

	meta := r.meta
	if meta.Version != "" {
		fmt.Fprintf(&b, "- **Version**: %s\n", meta.Version)
	}
	if meta.Build != "" {
		fmt.Fprintf(&b, "- **Build**: %s\n", meta.Build)
	}
	if meta.Commit != "" {
		fmt.Fprintf(&b, "- **Commit**: %s\n", meta.Commit)
	}
	fmt.Fprintf(&b, "- **Started (UTC)**: %s\n", meta.StartedAt.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Exported (UTC)**: %s\n", exportedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "- **Target Path**: %s\n", meta.TargetPath)
	fmt.Fprintf(&b, "- **Indexed Scope**: %d file(s), %d line(s)\n", meta.TotalFiles, meta.TotalLines)
	if len(meta.Formats) > 0 {
		fmt.Fprintf(&b, "- **Formats**: %s\n", strings.Join(meta.Formats, ", "))
	} else {
		b.WriteString("- **Formats**: none\n")
	}
	fmt.Fprintf(&b, "- **Model**: %s (Context Window: %d)\n\n", meta.Model, meta.ContextWindow)

	if len(r.turns) == 0 {
		b.WriteString("_No conversation turns recorded._\n")
		return b.String()
	}

	for _, t := range r.turns {
		fmt.Fprintf(&b, "## Turn %d — User\n", t.Index)
		fmt.Fprintf(&b, "_Timestamp: %s_\n\n", t.Timestamp.UTC().Format(time.RFC3339))
		b.WriteString(t.Question + "\n\n")
		b.WriteString("### Assistant\n")
		if t.Duration > 0 || len(t.ToolTrace) > 0 {
			fmt.Fprintf(&b, "_Duration: %s | Tool Calls: %d_\n\n", t.Duration.String(), len(t.ToolTrace))
		}
		b.WriteString(t.Answer + "\n\n")

		if opts.IncludeTools && len(t.ToolTrace) > 0 {
			b.WriteString("<details>\n")
			fmt.Fprintf(&b, "<summary>Tool Calls (%d)</summary>\n\n", len(t.ToolTrace))
			for i, tc := range t.ToolTrace {
				status := "ok"
				if tc.IsError {
					status = "error"
				}
				fmt.Fprintf(&b, "**Tool %d: `%s`** (%s)\n", i+1, tc.Name, status)

				argsFence := safeFence(tc.Arguments)
				argsLang := ""
				if json.Valid([]byte(strings.TrimSpace(tc.Arguments))) {
					argsLang = "json"
				}
				b.WriteString("- **Arguments**:\n")
				fmt.Fprintf(&b, "%s%s\n%s\n%s\n\n", argsFence, argsLang, strings.TrimRight(tc.Arguments, "\r\n"), argsFence)

				outFence := safeFence(tc.Output)
				outLang := ""
				if json.Valid([]byte(strings.TrimSpace(tc.Output))) {
					outLang = "json"
				}
				b.WriteString("- **Output**:\n")
				fmt.Fprintf(&b, "%s%s\n%s\n%s\n\n", outFence, outLang, strings.TrimRight(tc.Output, "\r\n"), outFence)
			}
			b.WriteString("</details>\n\n")
		}
	}

	return b.String()
}

// WriteMarkdownFile writes the rendered transcript to a file.
func (r *Recorder) WriteMarkdownFile(path string, opts ExportOptions) (string, error) {
	now := opts.ExportedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	norm := NormalizeExportPath(path, now)
	opts.ExportedAt = now
	content := r.RenderMarkdown(opts)

	dir := filepath.Dir(norm)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return norm, err
		}
	}
	if err := os.WriteFile(norm, []byte(content), 0o644); err != nil {
		return norm, err
	}
	return norm, nil
}

// ParseExportArgs parses `/export` or Ctrl+E arguments into an optional path and `--clean` flag.
// Supports quoted paths (`"my logs/out.md"`, `'my logs/out.md'`) and unquoted paths containing spaces.
func ParseExportArgs(raw string) (path string, clean bool, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, nil
	}

	type token struct {
		val    string
		quoted bool
	}
	var tokens []token
	var cur strings.Builder
	inToken := false
	inQuoted := false
	var quoteChar rune

	for _, r := range s {
		if quoteChar != 0 {
			if r == quoteChar {
				quoteChar = 0
				continue
			}
			cur.WriteRune(r)
			continue
		}
		if r == '"' || r == '\'' {
			quoteChar = r
			inToken = true
			inQuoted = true
			continue
		}
		if unicode.IsSpace(r) {
			if inToken {
				tokens = append(tokens, token{val: cur.String(), quoted: inQuoted})
				cur.Reset()
				inToken = false
				inQuoted = false
			}
			continue
		}
		cur.WriteRune(r)
		inToken = true
	}
	if quoteChar != 0 {
		return "", false, errors.New("unclosed quote in export path")
	}
	if inToken {
		tokens = append(tokens, token{val: cur.String(), quoted: inQuoted})
	}

	var pathParts []token
	for _, tok := range tokens {
		if !tok.quoted && strings.HasPrefix(tok.val, "-") {
			if tok.val == "--clean" {
				clean = true
				continue
			}
			return "", false, fmt.Errorf("unknown export flag %q (supported: --clean)", tok.val)
		}
		pathParts = append(pathParts, tok)
	}

	if len(pathParts) == 0 {
		return "", clean, nil
	}
	if len(pathParts) == 1 {
		return strings.TrimSpace(pathParts[0].val), clean, nil
	}
	for _, p := range pathParts {
		if p.quoted {
			return "", false, errors.New("export accepts a single path argument")
		}
	}
	joined := make([]string, len(pathParts))
	for i, p := range pathParts {
		joined[i] = p.val
	}
	return strings.Join(joined, " "), clean, nil
}

// DefaultFilename returns a default filename based on the given time.
func DefaultFilename(now time.Time) string {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return fmt.Sprintf("dendro-chat-%s.md", now.UTC().Format("20060102-150405"))
}

// NormalizeExportPath normalizes a user-provided path.
func NormalizeExportPath(path string, now time.Time) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return DefaultFilename(now)
	}
	if strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, "\\") || strings.HasSuffix(trimmed, string(os.PathSeparator)) {
		return trimmed + DefaultFilename(now)
	}
	if trimmed == "." || trimmed == ".." {
		return filepath.Join(trimmed, DefaultFilename(now))
	}
	ext := strings.ToLower(filepath.Ext(trimmed))
	if ext != ".md" && ext != ".markdown" {
		trimmed += ".md"
	}
	return trimmed
}

// maxBacktickRun returns the maximum consecutive backtick run length in s.
func maxBacktickRun(s string) int {
	maxRun := 0
	cur := 0
	for _, r := range s {
		if r == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	return maxRun
}

// safeFence returns a fence string longer than any backtick run in s.
func safeFence(s string) string {
	run := maxBacktickRun(s)
	fenceLen := run + 1
	if fenceLen < 3 {
		fenceLen = 3
	}
	return strings.Repeat("`", fenceLen)
}

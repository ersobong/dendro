package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"dendro/internal/agent"
	"dendro/internal/config"
	"dendro/internal/llm"
	"dendro/internal/parser"
	"dendro/internal/schema"
	"dendro/internal/store"
)

// Version of the dendro CLI.
const Version = "0.1.0"

// Run executes the dendro CLI with the provided arguments and I/O streams.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	// Separate flags from positional arguments.
	flags, pos := splitFlagsAndArgs(args)

	// Handle help and version flags before parsing.
	for _, f := range flags {
		if f == "-h" || f == "--help" {
			fmt.Fprintln(stdout, usage())
			return nil
		}
		if f == "--version" {
			fmt.Fprintln(stdout, Version)
			return nil
		}
	}

	// Bind flags to overrides.
	var overrides config.FlagOverrides
	fs := flag.NewFlagSet("dendro", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // suppress default flag output
	config.BindFlags(fs, &overrides)
	if err := fs.Parse(flags); err != nil {
		return fmt.Errorf("failed to parse flags: %w", err)
	}

	if len(pos) > 0 {
		switch strings.ToLower(pos[0]) {
		case "help":
			fmt.Fprintln(stdout, usage())
			return nil
		case "version":
			fmt.Fprintln(stdout, Version)
			return nil
		}
	}

	// Load configuration.
	cfg, err := config.Load(overrides)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	if len(pos) == 0 {
		fmt.Fprintln(stderr, "no subcommand provided")
		fmt.Fprintln(stderr, usage())
		return errors.New("no subcommand provided")
	}

	cmd := strings.ToLower(pos[0])
	switch cmd {
	case "inspect":
		return runInspect(ctx, pos, cfg, stdin, stdout, stderr)
	case "ask":
		return runAsk(ctx, pos, cfg, stdin, stdout, stderr)
	case "chat":
		return runChat(ctx, pos, cfg, stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown subcommand: %s\n", cmd)
		fmt.Fprintln(stderr, usage())
		return fmt.Errorf("unknown subcommand: %s", cmd)
	}
}

// splitFlagsAndArgs separates flag tokens from positional arguments.
func splitFlagsAndArgs(args []string) ([]string, []string) {
	var flags []string
	var pos []string
	valueFlags := map[string]bool{
		"config":    true,
		"base-url":  true,
		"model":     true,
		"api-key":   true,
		"timeout":   true,
		"max-turns": true,
	}
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			// flag token
			flags = append(flags, a)
			// check for value-bearing flag without '='
			name := strings.TrimLeft(a, "-")
			if idx := strings.IndexByte(name, '='); idx >= 0 {
				name = name[:idx]
			}
			hasEq := strings.Contains(a, "=")
			// boolean flags that should not consume next arg
			if !hasEq && valueFlags[name] && i+1 < len(args) {
				// next token is value
				flags = append(flags, args[i+1])
				i++
			}
			i++
			continue
		}
		pos = append(pos, a)
		i++
	}
	return flags, pos
}

func usage() string {
	return `Usage: dendro <command> [options] [args]

Commands:
  inspect <path> [--no-llm] [--json]   Inspect log dataset at <path>
  ask <path> <question> [--json]       Ask a question about logs at <path>
  chat <path>                          Interactive chat session

Options:
  --config <path>      Path to JSON configuration file
  --base-url <url>     Base URL for LLM API
  --model <model>      LLM model identifier
  --api-key <key>      API key for LLM API
  --timeout <seconds>  HTTP timeout for LLM requests
  --max-turns <n>      Maximum tool-calling turns per query
  --no-llm             Disable LLM usage for deterministic-only inspection
  --json               Emit machine-readable JSON output
  -h, --help           Show this help message
  --version             Show version`
}

// runInspect handles the inspect subcommand.
func runInspect(ctx context.Context, pos []string, cfg config.Config, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(pos) < 2 {
		return errors.New("inspect requires a path argument")
	}
	path := pos[1]
	st, err := store.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open store: %w", err)
	}
	defer st.Close()

	ov := st.Overview()
	rep := schema.ProfileStore(st)

	if !cfg.NoLLM {
		enriched, err := schema.EnrichWithLLM(ctx, rep, st.Samples(), llm.NewClient(cfg))
		if err != nil {
			fmt.Fprintf(stderr, "warning: LLM schema enrichment failed: %v\n", err)
		} else {
			rep = enriched
		}
	}

	if cfg.JSONOutput {
		out := struct {
			Overview interface{} `json:"overview"`
			Schema   interface{} `json:"schema"`
		}{Overview: ov, Schema: rep}
		b, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal JSON: %w", err)
		}
		fmt.Fprintln(stdout, string(b))
		return nil
	}

	// Human-readable output
	fmt.Fprintln(stdout, "Overview:")
	fmt.Fprintf(stdout, "  Total files: %d\n", ov.TotalFiles)
	fmt.Fprintf(stdout, "  Total lines: %d\n", ov.TotalLines)
	if !ov.MinTimestamp.IsZero() {
		fmt.Fprintf(stdout, "  Time range: %s to %s\n", ov.MinTimestamp.Format(time.RFC3339), ov.MaxTimestamp.Format(time.RFC3339))
	}
	fmt.Fprintf(stdout, "  Formats: %v\n", keys(ov.FormatCounts))
	fmt.Fprintf(stdout, "  Levels: %v\n", severityKeys(ov.SeverityCounts))

	fmt.Fprintln(stdout, "\nFiles:")
	for _, f := range ov.Files {
		fmt.Fprintf(stdout, "  %s (%s) %d lines, %s-%s\n", f.RelPath, f.Format, f.LineCount, f.MinTimestamp.Format(time.RFC3339), f.MaxTimestamp.Format(time.RFC3339))
	}

	fmt.Fprintln(stdout, "\nCanonical Fields:")
	for _, fp := range rep.CanonicalFields {
		fmt.Fprintf(stdout, "  %s (%s) %s\n", fp.Name, fp.InferredType, fp.InferredMeaning)
	}

	fmt.Fprintln(stdout, "\nDynamic Fields:")
	for _, fp := range rep.DynamicFields {
		fmt.Fprintf(stdout, "  %s (%s) presence: %.2f%%, meaning: %s, semantic: %s, confidence: %s, inferred_by: %s\n", fp.Name, fp.InferredType, fp.PresenceRatio*100, fp.InferredMeaning, fp.SemanticType, fp.Confidence, fp.InferredBy)
		if len(fp.SampleValues) > 0 {
			fmt.Fprintf(stdout, "    samples: %v\n", fp.SampleValues)
		}
	}
	return nil
}

// runAsk handles the ask subcommand.
func runAsk(ctx context.Context, pos []string, cfg config.Config, stdin io.Reader, stdout, stderr io.Writer) error {
	if cfg.NoLLM {
		return errors.New("--no-llm cannot be used with 'ask'")
	}
	if len(pos) < 3 {
		return errors.New("ask requires a path and a question")
	}
	path := pos[1]
	question := strings.TrimSpace(strings.Join(pos[2:], " "))
	if question == "" {
		return errors.New("question cannot be empty")
	}
	st, err := store.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open store: %w", err)
	}
	defer st.Close()

	client := llm.NewClient(cfg)
	ag, err := agent.New(st, client, agent.AgentOptions{MaxTurns: cfg.MaxTurns})
	if err != nil {
		return fmt.Errorf("failed to create agent: %w", err)
	}

	res, err := ag.Ask(ctx, question)
	if err != nil {
		return fmt.Errorf("ask failed: %w", err)
	}

	if cfg.JSONOutput {
		b, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal JSON: %w", err)
		}
		fmt.Fprintln(stdout, string(b))
		return nil
	}

	fmt.Fprintln(stdout, res.Answer)
	return nil
}

// runChat handles the chat subcommand.
func runChat(ctx context.Context, pos []string, cfg config.Config, stdin io.Reader, stdout, stderr io.Writer) error {
	if cfg.NoLLM {
		return errors.New("--no-llm cannot be used with 'chat'")
	}
	if len(pos) < 2 {
		return errors.New("chat requires a path argument")
	}
	path := pos[1]
	st, err := store.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open store: %w", err)
	}
	defer st.Close()

	client := llm.NewClient(cfg)
	ag, err := agent.New(st, client, agent.AgentOptions{MaxTurns: cfg.MaxTurns})
	if err != nil {
		return fmt.Errorf("failed to create agent: %w", err)
	}

	ov := st.Overview()
	rep := schema.ProfileStore(st)

	fmt.Fprintln(stdout, "Dendro chat session")
	fmt.Fprintf(stdout, "  Files: %d, Lines: %d, Model: %s\n", ov.TotalFiles, ov.TotalLines, cfg.Model)
	fmt.Fprintln(stdout, "  Type /help for commands")

	reader := bufio.NewReader(stdin)
	for {
		fmt.Fprint(stdout, "dendro> ")
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("failed to read input: %w", err)
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "/") {
			switch strings.ToLower(line) {
			case "/help":
				fmt.Fprintln(stdout, "/overview, /files, /schema, /model, /reset, /help, /quit")
			case "/overview":
				fmt.Fprintf(stdout, "Overview:\n  Total files: %d\n  Total lines: %d\n", ov.TotalFiles, ov.TotalLines)
			case "/files":
				fmt.Fprintln(stdout, "Files:")
				for _, f := range ov.Files {
					fmt.Fprintf(stdout, "  %s (%s) %d lines, %s-%s\n", f.RelPath, f.Format, f.LineCount, f.MinTimestamp.Format(time.RFC3339), f.MaxTimestamp.Format(time.RFC3339))
				}
			case "/schema":
				fmt.Fprintln(stdout, "Canonical Fields:")
				for _, fp := range rep.CanonicalFields {
					fmt.Fprintf(stdout, "  %s (%s) %s\n", fp.Name, fp.InferredType, fp.InferredMeaning)
				}
				fmt.Fprintln(stdout, "Dynamic Fields:")
				for _, fp := range rep.DynamicFields {
					fmt.Fprintf(stdout, "  %s (%s) presence: %.2f%%, meaning: %s, semantic: %s, confidence: %s, inferred_by: %s\n", fp.Name, fp.InferredType, fp.PresenceRatio*100, fp.InferredMeaning, fp.SemanticType, fp.Confidence, fp.InferredBy)
				}
			case "/model":
				fmt.Fprintf(stdout, "BaseURL: %s, Model: %s\n", cfg.BaseURL, cfg.Model)
			case "/reset":
				ag.ResetHistory()
				fmt.Fprintln(stdout, "History reset.")
			case "/quit", "/exit":
				return nil
			default:
				fmt.Fprintf(stderr, "unknown command: %s\n", line)
			}
			continue
		}
		// Non-slash: ask question
		res, err := ag.Ask(ctx, line)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			continue
		}
		fmt.Fprintln(stdout, res.Answer)
	}
}

// keys returns a slice of map keys.
func keys(m map[string]int) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// severityKeys returns sorted keys of a map[parser.Severity]int.
func severityKeys(m map[parser.Severity]int) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, string(k))
	}
	sort.Strings(ks)
	return ks
}

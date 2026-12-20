package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/ersobong/dendro/internal/agent"
	"github.com/ersobong/dendro/internal/config"
	"github.com/ersobong/dendro/internal/llm"
	"github.com/ersobong/dendro/internal/schema"
	"github.com/ersobong/dendro/internal/store"
	"github.com/ersobong/dendro/internal/transcript"
	"github.com/ersobong/dendro/internal/tui"
)

func writeVersion(stdout io.Writer, jsonOut bool) error {
	bi := CurrentBuildInfo()
	if jsonOut {
		b, err := json.MarshalIndent(bi, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal version JSON: %w", err)
		}
		_, err = io.WriteString(stdout, string(b)+"\n")
		return err
	}
	_, err := io.WriteString(stdout, FormatVersion(bi)+"\n")
	return err
}

// Run executes the dendro CLI with the provided arguments and I/O streams.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	return runWithLoopbackCheck(ctx, args, stdin, stdout, stderr, isLoopbackURL)
}

func runWithLoopbackCheck(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, loopbackFn func(string) bool) error {
	flags, pos := splitFlagsAndArgs(args)

	var overrides config.FlagOverrides
	var showVersion bool
	var initOpts initOptions
	fs := flag.NewFlagSet("dendro", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	config.BindFlags(fs, &overrides)
	fs.BoolVar(&showVersion, "version", false, "Show version")
	fs.BoolVar(&initOpts.Local, "local", false, "Write configuration to ./.dendro.json instead of global config")
	fs.BoolVar(&initOpts.Yes, "yes", false, "Accept defaults and pick the first discovered model without prompting")
	fs.BoolVar(&initOpts.Force, "force", false, "Overwrite an existing configuration file without prompting")
	if err := fs.Parse(flags); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, usage())
			return nil
		}
		return fmt.Errorf("failed to parse flags: %w", err)
	}
	isInitCmd := !showVersion && len(pos) > 0 && strings.ToLower(pos[0]) == "init"
	if !isInitCmd && (initOpts.Local || initOpts.Yes || initOpts.Force) {
		return errors.New("--local, --yes, and --force can only be used with 'init'")
	}

	if showVersion {
		return writeVersion(stdout, overrides.JSONOutput)
	}

	if len(pos) > 0 {
		switch strings.ToLower(pos[0]) {
		case "help":
			fmt.Fprintln(stdout, usage())
			return nil
		case "version":
			return writeVersion(stdout, overrides.JSONOutput)
		case "init":
			return runInit(ctx, pos, overrides, initOpts, stdin, stdout, stderr, loopbackFn)
		}
	}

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
		return runInspect(ctx, pos, cfg, stdout, stderr)
	case "ask":
		return runAsk(ctx, pos, cfg, stdout)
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
		"config":         true,
		"base-url":       true,
		"model":          true,
		"api-key":        true,
		"timeout":        true,
		"max-turns":      true,
		"context-window": true,
	}
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if idx := strings.IndexByte(name, '='); idx >= 0 {
				name = name[:idx]
			}
			hasEq := strings.Contains(a, "=")
			if !hasEq && valueFlags[name] && i+1 < len(args) {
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
  init [--local] [--yes] [--force]   Discover LLM models and write a config file
  inspect <path> [--no-llm] [--json]   Inspect log dataset at <path>
  ask <path> <question> [--json]       Ask a question about logs at <path>
  chat <path> [--plain] [--stream|--no-stream]
                                       Interactive chat session (TUI or --plain REPL)
  version [--json]                     Show version and build metadata

Options:
  --config <path>      Path to JSON configuration file
  --local              Write ./.dendro.json instead of global config (init only)
  --yes                Non-interactive setup using defaults & first model (init only)
  --force              Overwrite existing configuration file (init only)
  --base-url <url>     Base URL for LLM API
  --model <model>      LLM model identifier
  --api-key <key>      API key for LLM API
  --timeout <duration> HTTP timeout for LLM requests (e.g. 45s, 2m)
  --max-turns <n>      Maximum tool-calling turns per query
  --context-window <tokens>  Maximum context window in tokens (0 = auto-detect)
  --no-llm             Disable LLM usage for deterministic-only inspection
  --json               Emit machine-readable JSON output
  --plain              Force plain-text REPL instead of TUI for chat
  --stream             Enable token-by-token streaming in interactive TUI chat (default true)
  --no-stream          Disable token-by-token streaming in interactive TUI chat
  -h, --help           Show this help message
  --version            Show version`
}

// runInspect handles the inspect subcommand.
func runInspect(ctx context.Context, pos []string, cfg config.Config, stdout, stderr io.Writer) error {
	if cfg.Plain {
		return errors.New("--plain can only be used with 'chat'")
	}
	if len(pos) < 2 {
		return errors.New("inspect requires a path argument")
	}
	if len(pos) > 2 {
		return fmt.Errorf("inspect accepts a single path argument, got %d", len(pos)-1)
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
		client := llm.NewClient(cfg)
		ctxTokens, _ := client.DetectContextWindow(ctx)
		budget := config.BudgetForContextWindow(ctxTokens)
		enriched, err := schema.EnrichWithLLMBudget(ctx, rep, st.Samples(), client, budget)
		rep = enriched
		if err != nil {
			fmt.Fprintf(stderr, "warning: LLM schema enrichment failed: %v\n", err)
		} else if rep.LLMError != "" {
			fmt.Fprintf(stderr, "warning: LLM schema enrichment partial: %s\n", rep.LLMError)
		}
	}

	if cfg.JSONOutput {
		out := struct {
			Overview store.OverviewReport `json:"overview"`
			Schema   schema.SchemaReport  `json:"schema"`
		}{Overview: ov, Schema: rep}
		b, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal JSON: %w", err)
		}
		fmt.Fprintln(stdout, string(b))
		return nil
	}

	printOverview(stdout, ov)
	fmt.Fprintln(stdout)
	printFiles(stdout, ov.Files)
	fmt.Fprintln(stdout)
	printSchema(stdout, rep)
	return nil
}

// runAsk handles the ask subcommand.
func runAsk(ctx context.Context, pos []string, cfg config.Config, stdout io.Writer) error {
	if cfg.Plain {
		return errors.New("--plain can only be used with 'chat'")
	}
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
	ctxTokens, _ := client.DetectContextWindow(ctx)
	budget := config.BudgetForContextWindow(ctxTokens)
	ag, err := agent.New(st, client, agent.AgentOptions{
		MaxTurns:      cfg.MaxTurns,
		ContextBudget: &budget,
	})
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

func isInteractiveTTY(stdin io.Reader, stdout io.Writer) bool {
	inFile, okIn := stdin.(*os.File)
	outFile, okOut := stdout.(*os.File)
	if !okIn || !okOut {
		return false
	}
	return term.IsTerminal(inFile.Fd()) && term.IsTerminal(outFile.Fd())
}

// runChat handles the chat subcommand.
func runChat(ctx context.Context, pos []string, cfg config.Config, stdin io.Reader, stdout, stderr io.Writer) error {
	if cfg.NoLLM {
		return errors.New("--no-llm cannot be used with 'chat'")
	}
	if cfg.JSONOutput {
		return errors.New("--json cannot be used with 'chat'")
	}
	if len(pos) < 2 {
		return errors.New("chat requires a path argument")
	}
	if len(pos) > 2 {
		return fmt.Errorf("chat accepts a single path argument, got %d", len(pos)-1)
	}
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	path := pos[1]
	st, err := store.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open store: %w", err)
	}
	defer st.Close()

	ov := st.Overview()
	rep := schema.ProfileStore(st)

	client := llm.NewClient(cfg)
	ctxTokens, _ := client.DetectContextWindow(ctx)
	budget := config.BudgetForContextWindow(ctxTokens)

	bi := CurrentBuildInfo()
	rec := transcript.NewRecorder(transcript.SessionMeta{
		Version:       bi.Version,
		Build:         bi.Build,
		Commit:        bi.Commit,
		TargetPath:    path,
		TotalFiles:    ov.TotalFiles,
		TotalLines:    ov.TotalLines,
		Formats:       keys(ov.FormatCounts),
		Model:         cfg.Model,
		ContextWindow: ctxTokens,
		StartedAt:     time.Now().UTC(),
	})

	if !cfg.Plain && isInteractiveTTY(stdin, stdout) {
		eventCh := make(chan agent.AgentEvent, 512)
		ag, err := agent.New(st, client, agent.AgentOptions{
			MaxTurns:      cfg.MaxTurns,
			Schema:        &rep,
			ContextBudget: &budget,
			Stream:        cfg.Stream,
			OnEvent: func(ev agent.AgentEvent) {
				select {
				case eventCh <- ev:
				case <-ctx.Done():
				}
			},
		})
		if err != nil {
			close(eventCh)
			return fmt.Errorf("failed to create agent: %w", err)
		}
		err = tui.Run(ctx, tui.Options{
			Agent:         ag,
			Overview:      ov,
			Schema:        rep,
			Recorder:      rec,
			ModelName:     cfg.Model,
			BaseURL:       cfg.BaseURL,
			ContextWindow: ctxTokens,
			BuildInfo:     FormatVersion(bi),
			TargetPath:    path,
			EventCh:       eventCh,
			Stream:        cfg.Stream,
		})
		close(eventCh)
		return err
	}

	ag, err := agent.New(st, client, agent.AgentOptions{
		MaxTurns:      cfg.MaxTurns,
		Schema:        &rep,
		ContextBudget: &budget,
	})
	if err != nil {
		return fmt.Errorf("failed to create agent: %w", err)
	}

	if bi.Branch != "" {
		fmt.Fprintf(stdout, "Dendro chat session (%s, build %s, branch %s, commit %s)\n", bi.Version, bi.Build, bi.Branch, bi.Commit)
	} else {
		fmt.Fprintf(stdout, "Dendro chat session (%s, build %s, commit %s)\n", bi.Version, bi.Build, bi.Commit)
	}
	fmt.Fprintf(stdout, "  Files: %d, Lines: %d, Model: %s\n", ov.TotalFiles, ov.TotalLines, cfg.Model)
	fmt.Fprintln(stdout, "  Type /help for commands")

	reader := bufio.NewReader(stdin)
	for {
		if ctx.Err() != nil {
			return nil
		}
		fmt.Fprint(stdout, "dendro> ")
		line, readErr := reader.ReadString('\n')
		if readErr != nil && readErr != io.EOF {
			return fmt.Errorf("failed to read input: %w", readErr)
		}
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			if strings.HasPrefix(trimmed, "/") {
				parts := strings.Fields(trimmed)
				cmd := strings.ToLower(parts[0])
				switch cmd {
				case "/help":
					fmt.Fprintln(stdout, "/overview, /files, /schema, /model, /version, /export [--clean] [path], /reset, /help, /quit")
				case "/overview":
					printOverview(stdout, ov)
				case "/files":
					printFiles(stdout, ov.Files)
				case "/schema":
					printSchema(stdout, rep)
				case "/model":
					fmt.Fprintf(stdout, "BaseURL: %s, Model: %s\n", cfg.BaseURL, cfg.Model)
				case "/export":
					rawArgs := strings.TrimSpace(trimmed[len(parts[0]):])
					exportPath, clean, parseErr := transcript.ParseExportArgs(rawArgs)
					if parseErr != nil {
						fmt.Fprintf(stderr, "error: export failed: %v\n", parseErr)
						break
					}
					outPath, expErr := rec.WriteMarkdownFile(exportPath, transcript.ExportOptions{
						IncludeTools: !clean,
						ExportedAt:   time.Now().UTC(),
					})
					if expErr != nil {
						fmt.Fprintf(stderr, "error: export failed: %v\n", expErr)
					} else {
						fmt.Fprintf(stdout, "Exported transcript to %s\n", outPath)
					}
				case "/reset":
					ag.ResetHistory()
					rec.Reset()
					fmt.Fprintln(stdout, "History reset.")
				case "/quit", "/exit":
					return nil
				case "/version":
					fmt.Fprintln(stdout, FormatVersion(bi))
				default:
					fmt.Fprintf(stderr, "unknown command: %s\n", trimmed)
				}
			} else {
				start := time.Now()
				res, askErr := ag.Ask(ctx, trimmed)
				if askErr != nil {
					fmt.Fprintf(stderr, "error: %v\n", askErr)
				} else {
					rec.AddTurn(trimmed, res.Answer, res.ToolTrace, time.Since(start))
					fmt.Fprintln(stdout, res.Answer)
				}
			}
		}
		if readErr == io.EOF {
			return nil
		}
	}
}

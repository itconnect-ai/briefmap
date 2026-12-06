package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/itconnect-ai/briefmap/internal/config"
	"github.com/itconnect-ai/briefmap/internal/format"
	"github.com/itconnect-ai/briefmap/internal/mcp"
	"github.com/itconnect-ai/briefmap/internal/store"
	"github.com/itconnect-ai/briefmap/internal/telemetry"
	"github.com/itconnect-ai/briefmap/internal/tokens"
	"github.com/itconnect-ai/briefmap/internal/watcher"
)

var Version = "0.3.0"

type commonFlags struct {
	dir        string
	formatMode string
	localIndex bool
	dbPath     string
	noSync     bool
	logUsage   bool
}

type multiStringFlag []string

func (m *multiStringFlag) String() string { return strings.Join(*m, ",") }
func (m *multiStringFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func registerCommonFlags(fs *flag.FlagSet, cf *commonFlags) {
	defaultDir := os.Getenv("BRIEFMAP_DIR")
	if defaultDir == "" {
		defaultDir = "."
	}
	defaultLog := os.Getenv("BRIEFMAP_LOG_USAGE") == "1"

	fs.StringVar(&cf.dir, "dir", defaultDir, "Workspace root directory (env: BRIEFMAP_DIR)")
	fs.StringVar(&cf.formatMode, "format", "agent", "Output format: agent or json")
	fs.BoolVar(&cf.localIndex, "local-index", false, "Store index inside <dir>/.briefmap/ instead of OS cache")
	fs.StringVar(&cf.dbPath, "db", "", "Explicit SQLite index path")
	fs.BoolVar(&cf.noSync, "no-sync", false, "Skip automatic incremental sync before querying")
	fs.BoolVar(&cf.logUsage, "log-usage", defaultLog, "Append token savings telemetry to usage.jsonl")
}

// reorderArgs allows flags to appear either before or after positional arguments.
func reorderArgs(fs *flag.FlagSet, args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			if !strings.Contains(a, "=") {
				name := strings.TrimLeft(a, "-")
				if fl := fs.Lookup(name); fl != nil {
					if bf, ok := fl.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
						if i+1 < len(args) {
							i++
							flags = append(flags, args[i])
						}
					}
				}
			}
		} else {
			pos = append(pos, a)
		}
	}
	return append(flags, pos...)
}

func main() {
	if len(os.Args) < 2 {
		printHelp()
		os.Exit(0)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "index":
		err = cmdIndex(args)
	case "init":
		err = cmdInit(args)
	case "embed":
		err = cmdEmbed(args)
	case "audit", "stats":
		err = cmdAudit(args)
	case "map":
		err = cmdMap(args)
	case "search", "find":
		err = cmdSearch(args)
	case "outline", "toc":
		err = cmdOutline(args)
	case "read", "cat":
		err = cmdRead(args)
	case "patch":
		err = cmdPatch(args)
	case "links", "impact":
		err = cmdLinks(args)
	case "changes", "recent":
		err = cmdChanges(args)
	case "watch":
		err = cmdWatch(args)
	case "daemon":
		err = cmdDaemon(args)
	case "mcp":
		err = cmdMCP(args)
	case "usage":
		err = cmdUsage(args)
	case "version", "-v", "--version":
		fmt.Printf("briefmap v%s\n", Version)
	case "help", "-h", "--help":
		printHelp()
	default:
		fmt.Fprintf(os.Stderr, "Unknown command %q\n\n", cmd)
		printHelp()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printHelp() {
	fmt.Print(`briefmap — Brief map before reading: deterministic document graph, watcher & MCP CLI for AI agents

Usage:
  briefmap <command> [arguments] [flags]

Exploration Commands:
  index                 Build or incrementally update the workspace index
  init                  Create an optional commented .briefmap.toml starter config
  audit                 Diagnose token bloat, archive/duplicate waste, and link health
  map                   Show compact workspace folder map, hub docs, and recent files
  search <query>        Hybrid bilingual search (Dual FTS5 + facets + opt-in --semantic)
  outline <doc>         Show frontmatter, META_DRIFT, compact tree, newer refs, backlinks
  read <doc[#slug]>     Read a token-capped slice (--tail, --tail-lines, --around, --cursor)
  patch <doc[#slug]>    Safely replace or append to a section with --expected-hash check
  links <doc>           Inspect outgoing links, active backlinks, implicit MENTIONS, 2-hop
  changes               Show revision diffs (--since <rev>), git changed sections, recent
  embed                 Opt-in Layer-2 incremental section embeddings (Ollama / OpenAI API)
  usage                 Summarize honest per-command token savings telemetry

Real-Time & Agent Server Commands:
  watch                 Run foreground file watcher for instant section-level revision tracking
  daemon <action>       Manage background watcher daemon: start | stop | status
  mcp                   Start native MCP server (stdio default, or --http 127.0.0.1:7742)
  version               Print version

Common Flags:
  --dir <path>          Workspace root directory (default: ".", or $BRIEFMAP_DIR)
  --format agent|json   Output format (default: agent)
  --local-index         Store index in <dir>/.briefmap/ instead of OS cache
  --no-sync             Skip auto incremental sync before querying
  --log-usage           Log returned vs baseline tokens to usage.jsonl (or BRIEFMAP_LOG_USAGE=1)

Examples:
  briefmap search "auth policy" --dir ./docs --where status=active --sort recent
  briefmap outline logs/updates.md --dir ./docs --tail 10
  briefmap read logs/updates.md#records --dir ./docs --tail --max-tokens 600
  briefmap daemon start --dir ./docs
  briefmap mcp --dir ./docs
`)
}

func openAndSync(cf commonFlags, forceSync bool) (*store.Store, *store.SyncStats, error) {
	st, err := store.Open(cf.dir, store.OpenOptions{
		LocalIndex: cf.localIndex,
		ExplicitDB: cf.dbPath,
	})
	if err != nil {
		return nil, nil, err
	}
	if cf.noSync && !forceSync {
		return st, nil, nil
	}
	stats, err := st.Sync(forceSync)
	if err != nil {
		_ = st.Close()
		return nil, nil, err
	}
	return st, stats, nil
}

func maybeLogUsage(st *store.Store, cf commonFlags, cmd, target, rendered string, baselineTok int, start time.Time) {
	if !cf.logUsage {
		return
	}
	_ = telemetry.Append(st.UsageLogPath(), telemetry.Entry{
		Command:        cmd,
		Target:         target,
		ReturnedTokens: tokens.Estimate(rendered),
		BaselineTokens: baselineTok,
		DurationMs:     time.Since(start).Milliseconds(),
	})
}

func cmdIndex(args []string) error {
	fs := flag.NewFlagSet("index", flag.ContinueOnError)
	var cf commonFlags
	var force bool
	registerCommonFlags(fs, &cf)
	fs.BoolVar(&force, "force", false, "Force full re-parse of all documents")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	st, stats, err := openAndSync(cf, force)
	if err != nil {
		return err
	}
	defer st.Close()
	fmt.Print(format.RenderSync(stats, st.DBPath, cf.formatMode))
	return nil
}

func cmdAudit(args []string) error {
	start := time.Now()
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	var cf commonFlags
	var top int
	registerCommonFlags(fs, &cf)
	fs.IntVar(&top, "top", 10, "Number of top folders/docs/sections to display")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	st, _, err := openAndSync(cf, false)
	if err != nil {
		return err
	}
	defer st.Close()
	rep, err := st.Audit(top)
	if err != nil {
		return err
	}
	out := format.RenderAudit(rep, cf.formatMode)
	fmt.Print(out)
	maybeLogUsage(st, cf, "audit", "", out, 0, start)
	return nil
}

func cmdMap(args []string) error {
	start := time.Now()
	fs := flag.NewFlagSet("map", flag.ContinueOnError)
	var cf commonFlags
	var folders, hubs, recent int
	registerCommonFlags(fs, &cf)
	fs.IntVar(&folders, "folders", 12, "Max top-level folders")
	fs.IntVar(&hubs, "hubs", 10, "Max hub/index docs")
	fs.IntVar(&recent, "recent", 8, "Max recently updated docs")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	st, _, err := openAndSync(cf, false)
	if err != nil {
		return err
	}
	defer st.Close()
	rep, err := st.Map(folders, hubs, recent)
	if err != nil {
		return err
	}
	out := format.RenderMap(rep, cf.formatMode)
	fmt.Print(out)
	maybeLogUsage(st, cf, "map", "", out, 0, start)
	return nil
}

func cmdSearch(args []string) error {
	start := time.Now()
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	var cf commonFlags
	var whereFlags multiStringFlag
	var tag, dirPrefix, sortBy, afterDate, beforeDate, semModel, semProvider, semEndpoint string
	var includeArchive, includeDups, useSemantic bool
	var limit, budget, sinceDays int
	registerCommonFlags(fs, &cf)
	fs.Var(&whereFlags, "where", "Frontmatter filter key=value (repeatable)")
	fs.StringVar(&tag, "tag", "", "Filter by tag")
	fs.StringVar(&dirPrefix, "dir-prefix", "", "Filter by relative directory prefix")
	fs.StringVar(&sortBy, "sort", "relevance", "Sort order: relevance or recent")
	fs.IntVar(&sinceDays, "since-days", 0, "Only include documents modified within last N days")
	fs.StringVar(&afterDate, "after", "", "Only include documents modified on/after YYYY-MM-DD")
	fs.StringVar(&beforeDate, "before", "", "Only include documents modified on/before YYYY-MM-DD")
	fs.BoolVar(&useSemantic, "semantic", false, "Enable Layer-2 semantic cosine RRF fusion (requires `briefmap embed`)")
	fs.StringVar(&semProvider, "provider", "", "Override semantic provider (ollama or openai)")
	fs.StringVar(&semEndpoint, "endpoint", "", "Override semantic endpoint URL")
	fs.StringVar(&semModel, "model", "", "Override semantic embedding model")
	fs.BoolVar(&includeArchive, "include-archive", false, "Include archived/backup documents")
	fs.BoolVar(&includeDups, "include-dups", false, "Include exact duplicate copies")
	fs.IntVar(&limit, "limit", 10, "Max hits to return")
	fs.IntVar(&budget, "budget", 600, "Max estimated tokens for search output")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}

	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	whereMap := map[string]string{}
	for _, wf := range whereFlags {
		if k, v, ok := strings.Cut(wf, "="); ok {
			whereMap[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if query == "" && len(whereMap) == 0 && tag == "" && dirPrefix == "" && sinceDays <= 0 && afterDate == "" && beforeDate == "" {
		return fmt.Errorf("provide a search query or at least one filter (--where, --tag, --dir-prefix, --since-days, --after, --before)")
	}

	st, _, err := openAndSync(cf, false)
	if err != nil {
		return err
	}
	defer st.Close()

	res, err := st.Search(store.SearchOptions{
		Query:            query,
		Where:            whereMap,
		Tag:              tag,
		DirPrefix:        dirPrefix,
		IncludeArchive:   includeArchive,
		IncludeDups:      includeDups,
		Sort:             sortBy,
		SinceDays:        sinceDays,
		AfterDate:        afterDate,
		BeforeDate:       beforeDate,
		Semantic:         useSemantic,
		SemanticProvider: semProvider,
		SemanticEndpoint: semEndpoint,
		SemanticModel:    semModel,
		Limit:            limit,
		BudgetTokens:     budget,
	})
	if err != nil {
		return err
	}
	out := format.RenderSearch(res, cf.formatMode)
	fmt.Print(out)
	maybeLogUsage(st, cf, "search", query, out, res.BaselineTokens, start)
	return nil
}

func cmdOutline(args []string) error {
	start := time.Now()
	fs := flag.NewFlagSet("outline", flag.ContinueOnError)
	var cf commonFlags
	var tailN, limitN int
	var showAll bool
	registerCommonFlags(fs, &cf)
	fs.IntVar(&tailN, "tail", 0, "Show only the last N sections (ideal for chronological logs)")
	fs.IntVar(&limitN, "limit", 0, "Show only the first N sections")
	fs.BoolVar(&showAll, "all", false, "Show all sections without compact middle elision")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: briefmap outline <doc> [--tail N] [--all]")
	}
	target := strings.Join(fs.Args(), " ")
	st, _, err := openAndSync(cf, false)
	if err != nil {
		return err
	}
	defer st.Close()
	rep, err := st.OutlineWithOptions(target, store.OutlineOptions{Tail: tailN, Limit: limitN, All: showAll})
	if err != nil {
		return err
	}
	out := format.RenderOutline(rep, cf.formatMode)
	fmt.Print(out)
	maybeLogUsage(st, cf, "outline", rep.RelPath, out, rep.EstTokens, start)
	return nil
}

func cmdRead(args []string) error {
	start := time.Now()
	fs := flag.NewFlagSet("read", flag.ContinueOnError)
	var cf commonFlags
	var maxTok, cursor, aroundLine, tailLines int
	var tail, shallow bool
	var linesSpec string
	registerCommonFlags(fs, &cf)
	fs.IntVar(&maxTok, "max-tokens", 800, "Maximum tokens to return")
	fs.IntVar(&cursor, "cursor", 0, "Resume from 1-based line number")
	fs.BoolVar(&tail, "tail", false, "Read from the bottom/end of the section or file (ideal for logs)")
	fs.IntVar(&tailLines, "tail-lines", 0, "Read up to last N lines (implies --tail, bounded by --max-tokens)")
	fs.IntVar(&aroundLine, "around", 0, "Jump directly to 1-based line number (e.g. hit:L584) and read surrounding context")
	fs.BoolVar(&shallow, "shallow", false, "Read only section direct body without child subsections")
	fs.StringVar(&linesSpec, "lines", "", "Explicit line slice start:end (e.g. 20:80)")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: briefmap read <doc[#slug]> [--max-tokens 800] [--tail] [--around N] [--cursor N]")
	}
	target := strings.Join(fs.Args(), " ")

	var startLine, endLine int
	if linesSpec != "" {
		a, b, ok := strings.Cut(linesSpec, ":")
		if !ok {
			a, b, ok = strings.Cut(linesSpec, "-")
		}
		if !ok {
			return fmt.Errorf("invalid --lines %q (expected start:end)", linesSpec)
		}
		var err1, err2 error
		startLine, err1 = strconv.Atoi(strings.TrimSpace(a))
		endLine, err2 = strconv.Atoi(strings.TrimSpace(b))
		if err1 != nil || err2 != nil || startLine <= 0 || endLine < startLine {
			return fmt.Errorf("invalid --lines %q", linesSpec)
		}
	}

	st, _, err := openAndSync(cf, false)
	if err != nil {
		return err
	}
	defer st.Close()
	res, err := st.Read(target, store.ReadOptions{
		MaxTokens:  maxTok,
		Cursor:     cursor,
		Tail:       tail,
		TailLines:  tailLines,
		AroundLine: aroundLine,
		Shallow:    shallow,
		StartLine:  startLine,
		EndLine:    endLine,
	})
	if err != nil {
		return err
	}
	out := format.RenderRead(res, cf.formatMode)
	fmt.Print(out)
	maybeLogUsage(st, cf, "read", target, out, res.DocTotalTokens, start)
	return nil
}

func cmdPatch(args []string) error {
	start := time.Now()
	fs := flag.NewFlagSet("patch", flag.ContinueOnError)
	var cf commonFlags
	var expectedHash, mode, content, contentFile string
	var appendFlag, shallow, force bool
	registerCommonFlags(fs, &cf)
	fs.StringVar(&expectedHash, "expected-hash", "", "section_hash from briefmap read (required unless --force)")
	fs.StringVar(&mode, "mode", "replace", "Patch mode: replace or append")
	fs.BoolVar(&appendFlag, "append", false, "Shorthand for --mode append")
	fs.BoolVar(&shallow, "shallow", false, "Only patch direct section body before child subsections")
	fs.BoolVar(&force, "force", false, "Skip expected-hash verification")
	fs.StringVar(&content, "content", "", "Content text (if omitted, reads from --file or stdin)")
	fs.StringVar(&contentFile, "file", "", "Read patch content from a file")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: briefmap patch <doc[#slug]> --expected-hash <hash> [--append] --content <text>")
	}
	target := strings.Join(fs.Args(), " ")
	if appendFlag {
		mode = "append"
	}

	if content == "" && contentFile != "" {
		b, err := os.ReadFile(contentFile)
		if err != nil {
			return fmt.Errorf("read --file: %w", err)
		}
		content = string(b)
	} else if content == "" {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return fmt.Errorf("read stdin: %w", err)
		}
		content = string(b)
	}

	st, _, err := openAndSync(cf, false)
	if err != nil {
		return err
	}
	defer st.Close()
	res, err := st.Patch(store.PatchOptions{
		Target:       target,
		ExpectedHash: expectedHash,
		Mode:         mode,
		Shallow:      shallow,
		Content:      content,
		Force:        force,
	})
	if err != nil {
		return err
	}
	out := format.RenderPatch(res, cf.formatMode)
	fmt.Print(out)
	maybeLogUsage(st, cf, "patch", target, out, res.OldTokens, start)
	return nil
}

func cmdLinks(args []string) error {
	start := time.Now()
	fs := flag.NewFlagSet("links", flag.ContinueOnError)
	var cf commonFlags
	var hops, limit int
	var includeArchive bool
	registerCommonFlags(fs, &cf)
	fs.IntVar(&hops, "hops", 1, "Graph traversal depth (1 or 2)")
	fs.IntVar(&limit, "limit", 15, "Max links per section (0 = unlimited)")
	fs.BoolVar(&includeArchive, "include-archive", false, "Include backlinks from archived/backup documents")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: briefmap links <doc> [--hops 1|2]")
	}
	target := strings.Join(fs.Args(), " ")
	st, _, err := openAndSync(cf, false)
	if err != nil {
		return err
	}
	defer st.Close()
	rep, err := st.Links(target, hops, includeArchive, limit)
	if err != nil {
		return err
	}
	out := format.RenderLinks(rep, cf.formatMode)
	fmt.Print(out)
	maybeLogUsage(st, cf, "links", rep.RelPath, out, rep.EstTokens, start)
	return nil
}

func cmdChanges(args []string) error {
	start := time.Now()
	fs := flag.NewFlagSet("changes", flag.ContinueOnError)
	var cf commonFlags
	var sinceRev int64
	var sinceHours, limit int
	var includeArchive bool
	registerCommonFlags(fs, &cf)
	fs.Int64Var(&sinceRev, "since", 0, "Show revisions strictly after this revision number")
	fs.IntVar(&sinceHours, "since-hours", 24, "Show files modified within the last N hours (when --since is 0)")
	fs.IntVar(&limit, "limit", 15, "Max items to return")
	fs.BoolVar(&includeArchive, "include-archive", false, "Include archived files")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	st, _, err := openAndSync(cf, false)
	if err != nil {
		return err
	}
	defer st.Close()
	rep, err := st.Changes(sinceRev, sinceHours, limit, includeArchive)
	if err != nil {
		return err
	}
	out := format.RenderChanges(rep, cf.formatMode)
	fmt.Print(out)
	baseline := 0
	for _, it := range rep.Items {
		baseline += it.EstTokens
	}
	maybeLogUsage(st, cf, "changes", rep.SinceLabel, out, baseline, start)
	return nil
}

func cmdWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	var cf commonFlags
	var debounceMs int
	var writeState bool
	registerCommonFlags(fs, &cf)
	fs.IntVar(&debounceMs, "debounce-ms", 250, "Debounce window in milliseconds")
	fs.BoolVar(&writeState, "write-state", true, "Write daemon.json state file while watching")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	st, err := store.Open(cf.dir, store.OpenOptions{LocalIndex: cf.localIndex, ExplicitDB: cf.dbPath})
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return watcher.Run(ctx, st, watcher.Options{
		Debounce:   time.Duration(debounceMs) * time.Millisecond,
		WriteState: writeState,
		OnReady: func(dirs int, rev int64) {
			fmt.Fprintf(os.Stderr, "[briefmap watch] watching %s (%d dirs, rev:%d)\n", st.RootDir, dirs, rev)
		},
		OnSync: func(stats *store.SyncStats, serr error) {
			if serr != nil {
				fmt.Fprintf(os.Stderr, "[briefmap watch] error: %v\n", serr)
				return
			}
			if stats.Added > 0 || stats.Modified > 0 || stats.Deleted > 0 {
				fmt.Fprintf(os.Stderr, "[briefmap watch] rev:%d (+%d ~%d -%d) in %dms\n",
					stats.Rev, stats.Added, stats.Modified, stats.Deleted, stats.DurationMs)
			}
		},
	})
}

func cmdDaemon(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: briefmap daemon <start|stop|status> [--dir <path>]")
	}
	action := args[0]
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	var cf commonFlags
	registerCommonFlags(fs, &cf)
	if err := fs.Parse(reorderArgs(fs, args[1:])); err != nil {
		return err
	}
	st, err := store.Open(cf.dir, store.OpenOptions{LocalIndex: cf.localIndex, ExplicitDB: cf.dbPath})
	if err != nil {
		return err
	}
	defer st.Close()

	switch action {
	case "start":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		var extra []string
		if cf.localIndex {
			extra = append(extra, "--local-index")
		}
		if cf.dbPath != "" {
			extra = append(extra, "--db", cf.dbPath)
		}
		state, started, err := watcher.StartDetached(exe, st, extra)
		if err != nil {
			return err
		}
		if cf.formatMode == "json" {
			b, _ := json.MarshalIndent(state, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		if started {
			fmt.Printf("DAEMON STARTED: pid=%d | root=%s | rev=%d | dirs=%d\nLOG: %s\n",
				state.PID, state.RootDir, state.Rev, state.WatchedDirs, watcher.LogPath(st))
		} else {
			fmt.Printf("DAEMON ALREADY RUNNING: pid=%d | root=%s | rev=%d | dirs=%d\n",
				state.PID, state.RootDir, state.Rev, state.WatchedDirs)
		}
		return nil

	case "stop":
		state, stopped, err := watcher.Stop(st)
		if err != nil {
			return err
		}
		if cf.formatMode == "json" {
			b, _ := json.MarshalIndent(map[string]any{"stopped": stopped, "state": state}, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		if stopped {
			fmt.Printf("DAEMON STOPPED: pid=%d | root=%s\n", state.PID, st.RootDir)
		} else {
			fmt.Printf("DAEMON NOT RUNNING: root=%s\n", st.RootDir)
		}
		return nil

	case "status":
		state, alive := watcher.ReadState(st)
		if cf.formatMode == "json" {
			b, _ := json.MarshalIndent(map[string]any{"running": alive, "state": state, "current_rev": st.CurrentRev()}, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		if alive && state != nil {
			fmt.Printf("DAEMON RUNNING: pid=%d | root=%s | rev=%d | dirs=%d | last_sync=%s\nLOG: %s\n",
				state.PID, state.RootDir, state.Rev, state.WatchedDirs, state.LastSyncAt, watcher.LogPath(st))
		} else {
			fmt.Printf("DAEMON STOPPED: root=%s | current_rev=%d\n", st.RootDir, st.CurrentRev())
		}
		return nil

	default:
		return fmt.Errorf("unknown daemon action %q (expected start, stop, or status)", action)
	}
}

func cmdMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	var cf commonFlags
	var httpAddr, authToken string
	var noWatch bool
	registerCommonFlags(fs, &cf)
	fs.StringVar(&httpAddr, "http", "", "Serve Streamable HTTP MCP on address (e.g. 127.0.0.1:7742) instead of stdio")
	fs.StringVar(&authToken, "token", "", "Optional Bearer auth token for --http mode")
	fs.BoolVar(&noWatch, "no-watch", false, "Disable embedded background file watcher")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}

	st, err := store.Open(cf.dir, store.OpenOptions{LocalIndex: cf.localIndex, ExplicitDB: cf.dbPath})
	if err != nil {
		return err
	}
	defer st.Close()

	// Ensure initial index is up-to-date before accepting MCP calls
	if _, err := st.Sync(false); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Start embedded real-time watcher unless disabled or external daemon already active
	if !noWatch {
		if _, alive := watcher.ReadState(st); !alive {
			go func() {
				_ = watcher.Run(ctx, st, watcher.Options{
					Debounce:   250 * time.Millisecond,
					WriteState: false,
				})
			}()
		}
	}

	srv := &mcp.Server{
		Store:     st,
		Version:   Version,
		LogUsage:  cf.logUsage,
		AutoSync:  noWatch, // If watcher is running, avoid redundant walk per call; still synced on edits
		AuthToken: authToken,
	}

	if httpAddr != "" {
		fmt.Fprintf(os.Stderr, "[briefmap mcp] listening on http://%s/mcp (root=%s, rev=%d)\n", httpAddr, st.RootDir, st.CurrentRev())
		return srv.ServeHTTP(ctx, httpAddr)
	}
	return srv.ServeStdio(ctx, os.Stdin, os.Stdout)
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	var cf commonFlags
	var force bool
	registerCommonFlags(fs, &cf)
	fs.BoolVar(&force, "force", false, "Overwrite existing .briefmap.toml")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	rootAbs, _, err := store.ResolvePaths(cf.dir, store.OpenOptions{LocalIndex: cf.localIndex, ExplicitDB: cf.dbPath})
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(rootAbs, config.FileName)
	if !force {
		if _, err := os.Stat(cfgPath); err == nil {
			return fmt.Errorf("%s already exists (pass --force to overwrite)", cfgPath)
		}
	}
	if err := os.WriteFile(cfgPath, []byte(config.StarterTOML()), 0o644); err != nil {
		return err
	}
	fmt.Printf("CREATED: %s\n", cfgPath)
	return nil
}

func cmdEmbed(args []string) error {
	fs := flag.NewFlagSet("embed", flag.ContinueOnError)
	var cf commonFlags
	var provider, endpoint, model, apiKeyEnv string
	var batchSize, limit int
	var force bool
	registerCommonFlags(fs, &cf)
	fs.StringVar(&provider, "provider", "", "Embedding provider: ollama (default) or openai")
	fs.StringVar(&endpoint, "endpoint", "", "Embedding server URL (e.g. http://127.0.0.1:11434)")
	fs.StringVar(&model, "model", "", "Embedding model (e.g. bge-m3, nomic-embed-text, text-embedding-3-small)")
	fs.StringVar(&apiKeyEnv, "api-key-env", "", "Environment variable name holding Bearer token (openai mode)")
	fs.IntVar(&batchSize, "batch", 32, "Sections per embedding API batch")
	fs.IntVar(&limit, "limit", 0, "Optional cap on sections to embed in this run (0 = all pending)")
	fs.BoolVar(&force, "force", false, "Re-embed all active sections regardless of cached section_hash")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	st, _, err := openAndSync(cf, false)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	stats, err := st.Embed(ctx, store.EmbedOptions{
		Provider:  provider,
		Endpoint:  endpoint,
		Model:     model,
		APIKeyEnv: apiKeyEnv,
		BatchSize: batchSize,
		Limit:     limit,
		Force:     force,
		OnProgress: func(done, total int) {
			if cf.formatMode != "json" {
				fmt.Fprintf(os.Stderr, "\r[briefmap embed] %d / %d sections...", done, total)
			}
		},
	})
	if cf.formatMode != "json" && stats != nil && stats.Embedded > 0 {
		fmt.Fprintln(os.Stderr)
	}
	if err != nil {
		return err
	}
	fmt.Print(format.RenderEmbed(stats, cf.formatMode))
	return nil
}

func cmdUsage(args []string) error {
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	var cf commonFlags
	registerCommonFlags(fs, &cf)
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	st, err := store.Open(cf.dir, store.OpenOptions{
		LocalIndex: cf.localIndex,
		ExplicitDB: cf.dbPath,
	})
	if err != nil {
		return err
	}
	defer st.Close()
	sum, err := telemetry.Summarize(st.UsageLogPath())
	if err != nil {
		return err
	}
	fmt.Print(format.RenderUsage(sum, cf.formatMode))
	return nil
}

package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/itconnect-ai/briefmap/internal/format"
	"github.com/itconnect-ai/briefmap/internal/store"
	"github.com/itconnect-ai/briefmap/internal/telemetry"
	"github.com/itconnect-ai/briefmap/internal/tokens"
)

const Version = "0.1.0"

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
	case "links", "impact":
		err = cmdLinks(args)
	case "changes", "recent":
		err = cmdChanges(args)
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
	fmt.Print(`briefmap — Brief map before reading: deterministic document graph & progressive-disclosure CLI for AI agents

Usage:
  briefmap <command> [arguments] [flags]

Commands:
  index                 Build or incrementally update the workspace index
  audit                 Diagnose token bloat, archive/duplicate waste, and link health
  map                   Show compact workspace folder map, hub docs, and recent files
  search <query>        Hybrid bilingual search (Dual FTS5 + metadata facets + graph rank)
  outline <doc>         Show frontmatter, heading tree with per-section token sizes, and backlinks
  read <doc[#slug]>     Read a token-capped section or line slice with cursor pagination
  links <doc>           Inspect outgoing links, backlinks (edit impact), and 2-hop neighbors
  changes               Show revision deltas (--since <rev>) or recent edits (--since-hours <N>)
  usage                 Summarize logged token savings telemetry
  version               Print version

Common Flags:
  --dir <path>          Workspace root directory (default: ".", or $BRIEFMAP_DIR)
  --format agent|json   Output format (default: agent)
  --local-index         Store index in <dir>/.briefmap/ instead of OS cache
  --no-sync             Skip auto incremental sync before querying
  --log-usage           Log returned vs baseline tokens to usage.jsonl (or BRIEFMAP_LOG_USAGE=1)

Example Progressive Disclosure Flow:
  briefmap map --dir ./docs
  briefmap search "auth flow" --dir ./docs --where status=active
  briefmap outline specs/auth.md --dir ./docs
  briefmap read specs/auth.md#token-refresh --dir ./docs --max-tokens 600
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
	maybeLogUsage(st, cf, "audit", "", out, rep.ActiveTokens, start)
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
	maybeLogUsage(st, cf, "map", "", out, rep.ActiveTokens, start)
	return nil
}

func cmdSearch(args []string) error {
	start := time.Now()
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	var cf commonFlags
	var whereFlags multiStringFlag
	var tag, dirPrefix string
	var includeArchive, includeDups bool
	var limit, budget int
	registerCommonFlags(fs, &cf)
	fs.Var(&whereFlags, "where", "Frontmatter filter key=value (repeatable)")
	fs.StringVar(&tag, "tag", "", "Filter by tag")
	fs.StringVar(&dirPrefix, "dir-prefix", "", "Filter by relative directory prefix")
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
	if query == "" && len(whereMap) == 0 && tag == "" && dirPrefix == "" {
		return fmt.Errorf("provide a search query or at least one filter (--where, --tag, --dir-prefix)")
	}

	st, _, err := openAndSync(cf, false)
	if err != nil {
		return err
	}
	defer st.Close()

	res, err := st.Search(store.SearchOptions{
		Query:          query,
		Where:          whereMap,
		Tag:            tag,
		DirPrefix:      dirPrefix,
		IncludeArchive: includeArchive,
		IncludeDups:    includeDups,
		Limit:          limit,
		BudgetTokens:   budget,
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
	registerCommonFlags(fs, &cf)
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: briefmap outline <doc>")
	}
	target := strings.Join(fs.Args(), " ")
	st, _, err := openAndSync(cf, false)
	if err != nil {
		return err
	}
	defer st.Close()
	rep, err := st.Outline(target)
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
	var maxTok, cursor int
	var shallow bool
	var linesSpec string
	registerCommonFlags(fs, &cf)
	fs.IntVar(&maxTok, "max-tokens", 800, "Maximum tokens to return")
	fs.IntVar(&cursor, "cursor", 0, "Resume from 1-based line number")
	fs.BoolVar(&shallow, "shallow", false, "Read only section direct body without child subsections")
	fs.StringVar(&linesSpec, "lines", "", "Explicit line slice start:end (e.g. 20:80)")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: briefmap read <doc[#slug]> [--max-tokens 800] [--cursor N]")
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
		MaxTokens: maxTok,
		Cursor:    cursor,
		Shallow:   shallow,
		StartLine: startLine,
		EndLine:   endLine,
	})
	if err != nil {
		return err
	}
	out := format.RenderRead(res, cf.formatMode)
	fmt.Print(out)
	maybeLogUsage(st, cf, "read", target, out, res.DocTotalTokens, start)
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
	fs.IntVar(&limit, "limit", 30, "Max items to return")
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

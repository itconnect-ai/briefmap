package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/itconnect-ai/briefmap/internal/format"
	"github.com/itconnect-ai/briefmap/internal/store"
	"github.com/itconnect-ai/briefmap/internal/tokens"
)

type taskRow struct {
	name        string
	naiveTok    int
	briefmapTok int
	savingsPct  float64
	latencyMs   int64
	detail      string
}

func main() {
	var dir, query string
	flag.StringVar(&dir, "dir", ".", "Workspace directory to benchmark")
	flag.StringVar(&query, "query", "architecture", "Sample search query for Task 2")
	flag.Parse()

	st, err := store.Open(dir, store.OpenOptions{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "open failed: %v\n", err)
		os.Exit(1)
	}
	defer st.Close()

	syncStats, err := st.Sync(false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sync failed: %v\n", err)
		os.Exit(1)
	}
	audit, err := st.Audit(5)
	if err != nil {
		fmt.Fprintf(os.Stderr, "audit failed: %v\n", err)
		os.Exit(1)
	}

	var rows []taskRow

	// Task 1: Session orientation (map + 48h changes vs reading 8 recent files)
	t0 := time.Now()
	mp, _ := st.Map(10, 8, 8)
	chg, _ := st.Changes(0, 48, 8, false)
	out1 := format.RenderMap(mp, "agent") + "\n" + format.RenderChanges(chg, "agent")
	naive1 := 0
	for _, it := range chg.Items {
		naive1 += it.EstTokens
	}
	if naive1 == 0 {
		for _, r := range mp.RecentDocs {
			naive1 += r.EstTokens
		}
	}
	rows = append(rows, makeRow("1. Session Orientation (map + 48h changes)", naive1, tokens.Estimate(out1), time.Since(t0), fmt.Sprintf("%d recent docs", len(chg.Items))))

	// Task 2: Progressive Disclosure lookup (search -> outline -> capped read vs reading top 5 matched docs)
	t0 = time.Now()
	sr, _ := st.Search(store.SearchOptions{Query: query, Limit: 5, BudgetTokens: 600})
	out2 := format.RenderSearch(sr, "agent")
	detail2 := "no hits"
	if len(sr.Hits) > 0 {
		h := sr.Hits[0]
		ol, _ := st.Outline(h.RelPath)
		target := h.RelPath
		if h.Slug != "" {
			target += "#" + h.Slug
		}
		rd, _ := st.Read(target, store.ReadOptions{MaxTokens: 600})
		out2 += "\n" + format.RenderOutline(ol, "agent") + "\n" + format.RenderRead(rd, "agent")
		detail2 = fmt.Sprintf("top hit: %s", target)
	}
	rows = append(rows, makeRow(fmt.Sprintf("2. Targeted Lookup (%q: search->outline->read)", query), sr.BaselineTokens, tokens.Estimate(out2), time.Since(t0), detail2))

	// Task 3: Giant active document section inspection (outline + capped read vs reading whole giant doc)
	if len(audit.TopGiantSections) > 0 {
		gs := audit.TopGiantSections[0]
		t0 = time.Now()
		ol, _ := st.Outline(gs.RelPath)
		rd, _ := st.Read(gs.RelPath+"#"+gs.Slug, store.ReadOptions{MaxTokens: 600})
		out3 := format.RenderOutline(ol, "agent") + "\n" + format.RenderRead(rd, "agent")
		rows = append(rows, makeRow("3. Giant Log Inspection (outline + 600-tok slice)", ol.EstTokens, tokens.Estimate(out3), time.Since(t0), fmt.Sprintf("%s#%s", gs.RelPath, gs.Slug)))
	}

	// Task 4: Pre-edit impact analysis on #1 hub doc (links + outline vs reading hub + top 5 backlink docs)
	if len(mp.HubDocs) > 0 {
		hub := mp.HubDocs[0]
		t0 = time.Now()
		lk, _ := st.Links(hub.RelPath, 1, false, 15)
		ol, _ := st.Outline(hub.RelPath)
		out4 := format.RenderLinks(lk, "agent") + "\n" + format.RenderOutline(ol, "agent")
		naive4 := hub.EstTokens
		for i, bl := range lk.Backlinks {
			if i >= 5 {
				break
			}
			naive4 += bl.EstTokens
		}
		rows = append(rows, makeRow("4. Pre-Edit Impact Check (hub links + outline)", naive4, tokens.Estimate(out4), time.Since(t0), fmt.Sprintf("%s (%d active bl)", hub.RelPath, len(lk.Backlinks))))
	}

	// Task 5: Structured facet triage (--where status=active top 10 vs reading 10 full docs)
	t0 = time.Now()
	fr, _ := st.Search(store.SearchOptions{Where: map[string]string{"status": "active"}, Limit: 10, BudgetTokens: 600})
	out5 := format.RenderSearch(fr, "agent")
	rows = append(rows, makeRow("5. Facet Triage (status=active top 10)", fr.BaselineTokens, tokens.Estimate(out5), time.Since(t0), fmt.Sprintf("%d active docs scanned", len(fr.Hits))))

	fmt.Printf("BENCHMARK WORKSPACE: %s\n", audit.RootDir)
	fmt.Printf("CORPUS: %d docs (~%d tok total | %d active docs, ~%d tok | archive hidden: %.1f%%)\n",
		audit.TotalDocs, audit.TotalTokens, audit.ActiveDocs, audit.ActiveTokens, audit.ArchivePctTokens)
	fmt.Printf("INCREMENTAL SYNC: %dms (rev:%d)\n\n", syncStats.DurationMs, syncStats.Rev)

	fmt.Printf("%-50s | %10s | %10s | %9s | %7s\n", "Task", "Naive Tok", "briefmap", "Reduction", "Latency")
	fmt.Printf("%s\n", "---------------------------------------------------+------------+------------+-----------+--------")
	totNaive, totBM := 0, 0
	for _, r := range rows {
		totNaive += r.naiveTok
		totBM += r.briefmapTok
		fmt.Printf("%-50s | %10d | %10d | %8.1f%% | %5dms\n", r.name, r.naiveTok, r.briefmapTok, r.savingsPct, r.latencyMs)
	}
	totPct := 0.0
	if totNaive > 0 {
		totPct = float64(totNaive-totBM) * 100.0 / float64(totNaive)
	}
	fmt.Printf("%s\n", "---------------------------------------------------+------------+------------+-----------+--------")
	fmt.Printf("%-50s | %10d | %10d | %8.1f%% |\n", "TOTAL (5 realistic multi-agent tasks)", totNaive, totBM, totPct)
}

func makeRow(name string, naiveTok, bmTok int, dur time.Duration, detail string) taskRow {
	pct := 0.0
	if naiveTok > 0 {
		pct = float64(naiveTok-bmTok) * 100.0 / float64(naiveTok)
	}
	return taskRow{
		name:        name,
		naiveTok:    naiveTok,
		briefmapTok: bmTok,
		savingsPct:  pct,
		latencyMs:   dur.Milliseconds(),
		detail:      detail,
	}
}

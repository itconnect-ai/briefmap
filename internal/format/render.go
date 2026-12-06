package format

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/itconnect-ai/briefmap/internal/store"
	"github.com/itconnect-ai/briefmap/internal/telemetry"
	"github.com/itconnect-ai/briefmap/internal/tokens"
)

func toJSON(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf(`{"error": %q}`, err.Error())
	}
	return string(b) + "\n"
}

func fmtInt(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var out []byte
	rem := len(s) % 3
	if rem > 0 {
		out = append(out, s[:rem]...)
	}
	for i := rem; i < len(s); i += 3 {
		if len(out) > 0 {
			out = append(out, ',')
		}
		out = append(out, s[i:i+3]...)
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

func RenderSync(st *store.SyncStats, dbPath, mode string) string {
	if mode == "json" {
		return toJSON(struct {
			*store.SyncStats
			DBPath string `json:"db_path"`
		}{st, dbPath})
	}
	return fmt.Sprintf("INDEXED rev:%d | scanned:%d added:%d mod:%d del:%d unchanged:%d skipped:%d | %dms\nDB: %s\n",
		st.Rev, st.Scanned, st.Added, st.Modified, st.Deleted, st.Unchanged, st.Skipped, st.DurationMs, dbPath)
}

func RenderAudit(rep *store.AuditReport, mode string) string {
	if mode == "json" {
		return toJSON(rep)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "AUDIT: %s (rev:%d)\n", rep.RootDir, rep.Rev)
	fmt.Fprintf(&b, "CORPUS: %s docs | ~%s tok total\n", fmtInt(rep.TotalDocs), fmtInt(rep.TotalTokens))
	fmt.Fprintf(&b, "  active : %s docs | ~%s tok\n", fmtInt(rep.ActiveDocs), fmtInt(rep.ActiveTokens))
	fmt.Fprintf(&b, "  archive: %s docs | ~%s tok (%.1f%% of tokens — hidden by default)\n",
		fmtInt(rep.ArchiveDocs), fmtInt(rep.ArchiveTokens), rep.ArchivePctTokens)
	fmt.Fprintf(&b, "HYGIENE: dup_copies=%d (~%s tok) | ambiguous_stems=%d | zero_heading=%d | oversized_sections(>2k tok)=%d\n",
		rep.DuplicateDocs, fmtInt(rep.DuplicateTokens), rep.AmbiguousStems, rep.ZeroHeadingDocs, rep.OversizedSections)
	embStr := ""
	if rep.EmbeddedSections > 0 {
		embStr = fmt.Sprintf(" | embeddings=%s (%s)", fmtInt(rep.EmbeddedSections), rep.EmbeddingModel)
	}
	fmt.Fprintf(&b, "GRAPH  : frontmatter=%d (%.1f%%) | links=%s (resolved %.1f%%) | mentions=%s | tags=%s | recent_24h=%d | recent_7d=%d%s\n",
		rep.FrontmatterDocs, rep.FrontmatterPct, fmtInt(rep.TotalLinks), rep.LinkResolvePct, fmtInt(rep.ImplicitMentions), fmtInt(rep.TotalTags), rep.Recent24hDocs, rep.Recent7dDocs, embStr)

	if len(rep.TopStatuses) > 0 {
		parts := make([]string, 0, len(rep.TopStatuses))
		for _, kv := range rep.TopStatuses {
			parts = append(parts, fmt.Sprintf("%s(%d)", kv.Value, kv.Count))
		}
		fmt.Fprintf(&b, "STATUS : %s\n", strings.Join(parts, ", "))
	}
	if len(rep.TopTypes) > 0 {
		parts := make([]string, 0, len(rep.TopTypes))
		for _, kv := range rep.TopTypes {
			parts = append(parts, fmt.Sprintf("%s(%d)", kv.Value, kv.Count))
		}
		fmt.Fprintf(&b, "TYPES  : %s\n", strings.Join(parts, ", "))
	}

	if len(rep.TopFolders) > 0 {
		b.WriteString("\nTOP FOLDERS (active canonical):\n")
		for _, f := range rep.TopFolders {
			fmt.Fprintf(&b, "  %-28s %4d docs | %9s tok | archive:%3d | 7d:%3d\n",
				f.Folder, f.ActiveDocs, fmtInt(f.ActiveTokens), f.ArchiveDocs, f.Recent7d)
		}
	}
	if len(rep.TopGiantDocs) > 0 {
		b.WriteString("\nLARGEST DOCS:\n")
		for _, g := range rep.TopGiantDocs {
			fmt.Fprintf(&b, "  %8s tok | %4dL | %3d sec | [%s] %s\n",
				fmtInt(g.EstTokens), g.LineCount, g.Sections, g.Tier, g.RelPath)
		}
	}
	if len(rep.TopGiantSections) > 0 {
		b.WriteString("\nLARGEST ACTIVE SECTIONS (risk of context bloat without --max-tokens):\n")
		for _, g := range rep.TopGiantSections {
			fmt.Fprintf(&b, "  %7s tok [L%d-%d] %s#%s (%s)\n",
				fmtInt(g.OwnTokens), g.StartLine, g.EndLine, g.RelPath, g.Slug, g.Heading)
		}
	}
	return b.String()
}

func RenderMap(rep *store.MapReport, mode string) string {
	if mode == "json" {
		return toJSON(rep)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "MAP: %s (rev:%d | active:%s docs, ~%s tok | archive:%s hidden)\n",
		rep.RootDir, rep.Rev, fmtInt(rep.ActiveDocs), fmtInt(rep.ActiveTokens), fmtInt(rep.ArchiveDocs))

	if len(rep.Folders) > 0 {
		b.WriteString("\nFOLDERS:\n")
		for _, f := range rep.Folders {
			fmt.Fprintf(&b, "  %s/ (%d docs, ~%s tok, 7d:%d)\n", f.Folder, f.ActiveDocs, fmtInt(f.ActiveTokens), f.Recent7d)
		}
	}
	if len(rep.HubDocs) > 0 {
		b.WriteString("\nHUB / INDEX DOCS:\n")
		for _, h := range rep.HubDocs {
			st := ""
			if h.Status != "" {
				st = " [" + h.Status + "]"
			}
			fmt.Fprintf(&b, "  %s (~%s tok, bl:%d)%s\n", h.RelPath, fmtInt(h.EstTokens), h.Backlinks, st)
		}
	}
	if len(rep.RecentDocs) > 0 {
		b.WriteString("\nRECENTLY UPDATED:\n")
		for _, r := range rep.RecentDocs {
			fmt.Fprintf(&b, "  [%s] %s (~%s tok)\n", r.Modified, r.RelPath, fmtInt(r.EstTokens))
		}
	}
	return b.String()
}

func RenderSearch(res *store.SearchResult, mode string) string {
	if mode == "json" {
		return toJSON(res)
	}
	var b strings.Builder
	semTag := ""
	if res.SemanticNote != "" {
		semTag = " | " + res.SemanticNote
	}
	fmt.Fprintf(&b, "SEARCH %q (rev:%d | hits:%d/%d | ~%d/%d tok budget | baseline_full:%s tok%s)\n",
		res.Query, res.Rev, len(res.Hits), res.TotalMatches, res.ReturnedTokens, res.BudgetTokens, fmtInt(res.BaselineTokens), semTag)
	if len(res.Hits) == 0 {
		b.WriteString("  (no matching active documents; try --include-archive or broader terms)\n")
		return b.String()
	}
	for i, h := range res.Hits {
		ref := h.RelPath
		if h.Slug != "" {
			ref += "#" + h.Slug
		}
		meta := ""
		if h.Status != "" {
			meta += " status=" + tokens.TruncateRunes(h.Status, 28)
		}
		if h.DocType != "" {
			meta += " type=" + h.DocType
		}
		if h.Tier == "archive" {
			meta += " [archive]"
		}
		modStr := ""
		if h.Modified != "" {
			modStr = " | mod:" + h.Modified
		}
		if h.SectionDate != "" && h.SectionDate != h.Modified {
			modStr += " | sec_date:" + h.SectionDate
		}
		hitStr := ""
		if h.MatchLine > 0 && h.SubtreeTokens > 1000 && h.MatchLine > h.StartLine {
			hitStr = fmt.Sprintf(" | hit:L%d", h.MatchLine)
		}
		fmt.Fprintf(&b, "%d. %s [L%d-%d%s%s | sec:%dtok / doc:%dtok | bl:%d | s:%.2f]%s\n",
			i+1, ref, h.StartLine, h.EndLine, hitStr, modStr, h.SubtreeTokens, h.DocTokens, h.Backlinks, h.Score, meta)
		if h.Heading != "" && h.Heading != h.Title {
			fmt.Fprintf(&b, "   H: %s\n", h.Heading)
		}
		if h.Snippet != "" {
			fmt.Fprintf(&b, "   > %s\n", h.Snippet)
		}
	}
	return b.String()
}

func RenderOutline(rep *store.OutlineReport, mode string) string {
	if mode == "json" {
		return toJSON(rep)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "DOC: %s (rev:%d | %s | %dL | ~%s tok | tier:%s)\n",
		rep.RelPath, rep.Rev, rep.Modified, rep.LineCount, fmtInt(rep.EstTokens), rep.Tier)
	if rep.Title != "" {
		fmt.Fprintf(&b, "TITLE: %s\n", rep.Title)
	}
	if rep.MetaDrift != "" {
		fmt.Fprintf(&b, "META_DRIFT: %s\n", rep.MetaDrift)
	}
	if len(rep.Meta) > 0 {
		priorityKeys := []string{"status", "type", "kind", "owner", "updated", "created", "source", "related", "supersedes"}
		var parts []string
		used := map[string]bool{}
		for _, k := range priorityKeys {
			if v, ok := rep.Meta[k]; ok {
				parts = append(parts, k+"="+tokens.TruncateRunes(v, 90))
				used[k] = true
			}
		}
		// Include up to 3 additional keys sorted
		var rest []string
		for k := range rep.Meta {
			if !used[k] && k != "title" && k != "tags" && k != "summary" && k != "description" {
				rest = append(rest, k)
			}
		}
		sort.Strings(rest)
		for i, k := range rest {
			if i >= 3 {
				break
			}
			parts = append(parts, k+"="+tokens.TruncateRunes(rep.Meta[k], 60))
		}
		if len(parts) > 0 {
			fmt.Fprintf(&b, "META: %s\n", strings.Join(parts, " | "))
		}
	}
	if len(rep.Tags) > 0 {
		fmt.Fprintf(&b, "TAGS: #%s\n", strings.Join(rep.Tags, " #"))
	}
	if rep.Summary != "" {
		fmt.Fprintf(&b, "SUMMARY: %s\n", rep.Summary)
	}

	if rep.TotalSections > len(rep.Sections) {
		fmt.Fprintf(&b, "OUTLINE (%s %d of %d sections — pass --tail N or --all):\n", rep.SectionsMode, len(rep.Sections), rep.TotalSections)
	} else {
		b.WriteString("OUTLINE:\n")
	}
	for idx, s := range rep.Sections {
		if rep.OmittedCount > 0 && idx == rep.OmittedAt {
			fmt.Fprintf(&b, "  ... (%d middle sections omitted — pass --all or --tail N) ...\n", rep.OmittedCount)
		}
		indent := ""
		prefix := "·"
		if s.Level > 0 {
			indent = strings.Repeat("  ", s.Level-1)
			prefix = strings.Repeat("#", s.Level)
		}
		tokInfo := fmt.Sprintf("%d tok", s.SubtreeTokens)
		if s.OwnTokens != s.SubtreeTokens {
			tokInfo = fmt.Sprintf("own:%d / sub:%d tok", s.OwnTokens, s.SubtreeTokens)
		}
		extraMeta := ""
		if s.LatestDate != "" {
			extraMeta += " | date:" + s.LatestDate
		}
		if s.EntryCount >= 10 && s.OwnTokens >= 1500 {
			extraMeta += fmt.Sprintf(" | ~%d entries (use --tail)", s.EntryCount)
		}
		fmt.Fprintf(&b, "  %s%s %s  [#%s | L%d-%d | %s%s]\n",
			indent, prefix, s.Heading, s.Slug, s.StartLine, s.EndLine, tokInfo, extraMeta)
		if len(s.OutLinks) > 0 {
			shown := s.OutLinks
			extra := ""
			if len(shown) > 3 {
				extra = fmt.Sprintf(" (+%d more)", len(shown)-3)
				shown = shown[:3]
			}
			fmt.Fprintf(&b, "  %s  -> %s%s\n", indent, strings.Join(shown, ", "), extra)
		}
	}

	if len(rep.NewerRefs) > 0 {
		b.WriteString("NEWER_REFS (check if policy changed):\n")
		for _, nr := range rep.NewerRefs {
			sig := ""
			if nr.Signal != "" {
				sig = " [" + nr.Signal + "]"
			}
			ctx := ""
			if nr.Context != "" {
				ctx = fmt.Sprintf(" — %q", tokens.TruncateRunes(nr.Context, 72))
			}
			fmt.Fprintf(&b, "  ! %s (%s)%s%s\n", nr.RelPath, nr.Modified, sig, ctx)
		}
	}

	if len(rep.Backlinks) > 0 {
		fmt.Fprintf(&b, "BACKLINKS (%d):\n", len(rep.Backlinks))
		limit := len(rep.Backlinks)
		if limit > 8 {
			limit = 8
		}
		for _, bl := range rep.Backlinks[:limit] {
			ref := bl.RelPath
			if bl.SectionSlug != "" {
				ref += "#" + bl.SectionSlug
			}
			fmt.Fprintf(&b, "  <- %s (~%s tok)\n", ref, fmtInt(bl.EstTokens))
		}
		if len(rep.Backlinks) > limit {
			fmt.Fprintf(&b, "  ... +%d more (run `briefmap links %q`)\n", len(rep.Backlinks)-limit, rep.RelPath)
		}
	}
	if len(rep.DuplicateCopy) > 0 {
		fmt.Fprintf(&b, "DUPLICATES: %s\n", strings.Join(rep.DuplicateCopy, ", "))
	}
	return b.String()
}

func RenderRead(res *store.ReadResult, mode string) string {
	if mode == "json" {
		return toJSON(res)
	}
	var b strings.Builder
	ref := res.RelPath
	if res.Slug != "" {
		ref += "#" + res.Slug
	}
	pct := 0.0
	if res.DocTotalTokens > 0 {
		pct = float64(res.TokensSaved) * 100 / float64(res.DocTotalTokens)
	}
	modeTag := ""
	if res.AroundLine > 0 {
		modeTag = fmt.Sprintf(" | around:L%d", res.AroundLine)
	} else if res.Tail {
		modeTag = " | tail"
	}
	fmt.Fprintf(&b, "READ: %s [L%d-%d of L%d%s | rev:%d | hash:%s | returned:%d tok / doc:%d tok (saved %.1f%%)]\n",
		ref, res.StartLine, res.EndLine, res.RangeEndLine, modeTag, res.Rev, res.SectionHash,
		res.TokensReturned, res.DocTotalTokens, pct)
	b.WriteString("---\n")
	b.WriteString(res.Content)
	if !strings.HasSuffix(res.Content, "\n") {
		b.WriteByte('\n')
	}
	b.WriteString("---\n")
	if res.Truncated {
		if res.AroundLine > 0 {
			var hints []string
			if res.PrevCursor > 0 {
				hints = append(hints, fmt.Sprintf("earlier: --tail --cursor %d", res.PrevCursor))
			}
			if res.NextCursor > 0 {
				hints = append(hints, fmt.Sprintf("later: --cursor %d", res.NextCursor))
			}
			fmt.Fprintf(&b, "WINDOW (around L%d): ~%s other tok in doc (%s)\n", res.AroundLine, fmtInt(res.TokensRemaining), strings.Join(hints, " | "))
		} else if res.Tail && res.PrevCursor > 0 {
			fmt.Fprintf(&b, "TRUNCATED (tail): ~%s earlier tok above. Walk backward: briefmap read %q --tail --cursor %d\n",
				fmtInt(res.TokensRemaining), ref, res.PrevCursor)
		} else if res.NextCursor > 0 {
			tailHint := ""
			if res.TokensRemaining > 1000 {
				tailHint = " (or add --tail for latest entries)"
			}
			fmt.Fprintf(&b, "TRUNCATED: ~%s tok remaining. Continue: briefmap read %q --cursor %d%s\n",
				fmtInt(res.TokensRemaining), ref, res.NextCursor, tailHint)
		}
	}
	return b.String()
}

func RenderLinks(rep *store.LinksReport, mode string) string {
	if mode == "json" {
		return toJSON(rep)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "LINKS: %s (rev:%d | ~%s tok | tier:%s)\n", rep.RelPath, rep.Rev, fmtInt(rep.EstTokens), rep.Tier)
	totOut := rep.TotalOutgoing
	if totOut == 0 {
		totOut = len(rep.Outgoing)
	}
	fmt.Fprintf(&b, "OUTGOING (%d resolved, %d unresolved):\n", totOut, len(rep.Unresolved))
	for _, l := range rep.Outgoing {
		anch := ""
		if l.Anchor != "" {
			anch = "#" + l.Anchor
		}
		fmt.Fprintf(&b, "  -> %s%s [%s | ~%s tok | %s]\n", l.RelPath, anch, l.Kind, fmtInt(l.EstTokens), l.Tier)
	}
	if totOut > len(rep.Outgoing) {
		fmt.Fprintf(&b, "  ... +%d more outgoing (pass --limit 0 for all)\n", totOut-len(rep.Outgoing))
	}
	for _, u := range rep.Unresolved {
		fmt.Fprintf(&b, "  -> [UNRESOLVED] %s (%s)\n", u.RelPath, u.Kind)
	}
	totBL := rep.TotalBacklinks
	if totBL == 0 {
		totBL = len(rep.Backlinks)
	}
	fmt.Fprintf(&b, "BACKLINKS (%d — editing impact):\n", totBL)
	for _, bl := range rep.Backlinks {
		ref := bl.RelPath
		if bl.SectionSlug != "" {
			ref += "#" + bl.SectionSlug
		}
		fmt.Fprintf(&b, "  <- %s [%s | ~%s tok | %s]\n", ref, bl.Kind, fmtInt(bl.EstTokens), bl.Tier)
	}
	if totBL > len(rep.Backlinks) {
		fmt.Fprintf(&b, "  ... +%d more backlinks (pass --limit 0 for all)\n", totBL-len(rep.Backlinks))
	}
	if len(rep.MentionsOut) > 0 {
		fmt.Fprintf(&b, "IMPLICIT MENTIONS OUT (%d — unlinked entities mentioned here):\n", len(rep.MentionsOut))
		for _, m := range rep.MentionsOut {
			fmt.Fprintf(&b, "  ..> %s [term:%q | ~%s tok]\n", m.RelPath, m.Heading, fmtInt(m.EstTokens))
		}
	}
	if len(rep.MentionedBy) > 0 {
		fmt.Fprintf(&b, "IMPLICITLY MENTIONED BY (%d — unlinked docs mentioning this title/alias):\n", len(rep.MentionedBy))
		for _, m := range rep.MentionedBy {
			ref := m.RelPath
			if m.SectionSlug != "" {
				ref += "#" + m.SectionSlug
			}
			fmt.Fprintf(&b, "  <.. %s [term:%q | ~%s tok]\n", ref, m.Heading, fmtInt(m.EstTokens))
		}
	}
	if len(rep.TwoHopNeighbors) > 0 {
		fmt.Fprintf(&b, "2-HOP RELATED (%d):\n", len(rep.TwoHopNeighbors))
		for _, n := range rep.TwoHopNeighbors {
			fmt.Fprintf(&b, "  ~> %s (~%s tok)\n", n.RelPath, fmtInt(n.EstTokens))
		}
	}
	if len(rep.Duplicates) > 0 {
		fmt.Fprintf(&b, "EXACT DUPLICATES (%d): %s\n", len(rep.Duplicates), strings.Join(rep.Duplicates, ", "))
	}
	return b.String()
}

func RenderChanges(rep *store.ChangesReport, mode string) string {
	if mode == "json" {
		return toJSON(rep)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CHANGES (%s: %s -> rev:%d | %d items)\n", rep.Mode, rep.SinceLabel, rep.CurrentRev, rep.Count)
	if len(rep.Items) == 0 {
		b.WriteString("  (no changes)\n")
		return b.String()
	}
	for _, it := range rep.Items {
		sym := "~"
		switch it.Action {
		case "added":
			sym = "+"
		case "deleted":
			sym = "-"
		case "recent":
			sym = "*"
		}
		delta := ""
		if it.DeltaTokens != 0 {
			sign := "+"
			if it.DeltaTokens < 0 {
				sign = ""
			}
			delta = fmt.Sprintf(", %s%d tok", sign, it.DeltaTokens)
		}
		hdg := ""
		if len(it.ChangedHeadings) > 0 {
			srcPrefix := ""
			if it.ChangeSource == "git" || it.ChangeSource == "revision" {
				srcPrefix = it.ChangeSource + ":"
			} else if it.TotalSections > 4 {
				srcPrefix = fmt.Sprintf("%dsec:", it.TotalSections)
			}
			shortH := make([]string, 0, len(it.ChangedHeadings))
			for _, h := range it.ChangedHeadings {
				shortH = append(shortH, tokens.TruncateRunes(h, 48))
			}
			hdg = " [" + srcPrefix + strings.Join(shortH, ", ") + "]"
		}
		tailTip := ""
		if it.EstTokens > 4000 && it.LatestSlug != "" {
			tailTip = fmt.Sprintf(" (latest:#%s)", it.LatestSlug)
		}
		fmt.Fprintf(&b, "  %s [%s] %s (~%s tok%s)%s%s\n", sym, it.Modified, it.RelPath, fmtInt(it.EstTokens), delta, hdg, tailTip)
	}
	return b.String()
}

func RenderEmbed(st *store.EmbedStats, mode string) string {
	if mode == "json" {
		return toJSON(st)
	}
	return fmt.Sprintf("EMBEDDED (%s %s): active_sections=%d | embedded=%d | skipped=%d | dim=%d | %dms\n",
		st.Provider, st.Model, st.TotalActiveSections, st.Embedded, st.Skipped, st.Dim, st.DurationMs)
}

func RenderPatch(res *store.PatchResult, mode string) string {
	if mode == "json" {
		return toJSON(res)
	}
	ref := res.RelPath
	if res.Slug != "" {
		ref += "#" + res.Slug
	}
	sign := "+"
	if res.DeltaTokens < 0 {
		sign = ""
	}
	return fmt.Sprintf("PATCHED (%s): %s [L%d-%d | rev:%d | hash:%s -> %s | %d -> %d tok (%s%d)]\n",
		res.Mode, ref, res.StartLine, res.EndLine, res.Rev, res.OldHash, res.NewHash,
		res.OldTokens, res.NewTokens, sign, res.DeltaTokens)
}

func RenderUsage(sum *telemetry.Summary, mode string) string {
	if mode == "json" {
		return toJSON(sum)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "USAGE TELEMETRY: %s\n", sum.LogPath)
	docCalls := sum.TotalCalls - sum.OverviewCalls
	fmt.Fprintf(&b, "DOC QUERIES (%d calls): returned=%s tok | baseline=%s tok | saved=%s tok (%.1f%%)\n",
		docCalls, fmtInt(sum.TotalReturnedTokens), fmtInt(sum.TotalBaselineTokens), fmtInt(sum.TotalSavedTokens), sum.OverallSavingsPct)
	if sum.OverviewCalls > 0 {
		fmt.Fprintf(&b, "OVERVIEW    (%d calls: map/audit): returned=%s tok (excluded from baseline savings)\n",
			sum.OverviewCalls, fmtInt(sum.OverviewReturned))
	}
	if len(sum.CommandBreakdown) > 0 {
		b.WriteString("\nBY COMMAND:\n")
		var keys []string
		for k := range sum.CommandBreakdown {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			cs := sum.CommandBreakdown[k]
			if cs.BaselineTokens > 0 {
				fmt.Fprintf(&b, "  %-12s %3d calls | ret:%8s tok (avg %4d) | base:%10s tok | saved:%5.1f%%\n",
					k, cs.Calls, fmtInt(cs.ReturnedTokens), cs.AvgReturned, fmtInt(cs.BaselineTokens), cs.SavingsPct)
			} else {
				fmt.Fprintf(&b, "  %-12s %3d calls | ret:%8s tok (avg %4d) | overview\n",
					k, cs.Calls, fmtInt(cs.ReturnedTokens), cs.AvgReturned)
			}
		}
	}
	return b.String()
}

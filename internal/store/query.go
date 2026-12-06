package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/itconnect-ai/briefmap/internal/tokens"
)

// AuditReport summarizes workspace token economics, hygiene waste, and graph health.
type AuditReport struct {
	RootDir           string          `json:"root_dir"`
	DBPath            string          `json:"db_path"`
	Rev               int64           `json:"rev"`
	TotalDocs         int             `json:"total_docs"`
	TotalTokens       int             `json:"total_tokens"`
	ActiveDocs        int             `json:"active_docs"`
	ActiveTokens      int             `json:"active_tokens"`
	ArchiveDocs       int             `json:"archive_docs"`
	ArchiveTokens     int             `json:"archive_tokens"`
	ArchivePctTokens  float64         `json:"archive_pct_tokens"`
	DuplicateDocs     int             `json:"duplicate_docs"`
	DuplicateTokens   int             `json:"duplicate_tokens"`
	AmbiguousStems    int             `json:"ambiguous_stems"`
	ZeroHeadingDocs   int             `json:"zero_heading_docs"`
	FrontmatterDocs   int             `json:"frontmatter_docs"`
	FrontmatterPct    float64         `json:"frontmatter_pct"`
	TotalLinks        int             `json:"total_links"`
	ResolvedLinks     int             `json:"resolved_links"`
	LinkResolvePct    float64         `json:"link_resolve_pct"`
	ImplicitMentions  int             `json:"implicit_mentions"`
	EmbeddedSections  int             `json:"embedded_sections,omitempty"`
	EmbeddingModel    string          `json:"embedding_model,omitempty"`
	TotalTags         int             `json:"total_tags"`
	Recent24hDocs     int             `json:"recent_24h_docs"`
	Recent7dDocs      int             `json:"recent_7d_docs"`
	OversizedSections int             `json:"oversized_sections"` // >2000 tokens
	TopFolders        []FolderStat    `json:"top_folders"`
	TopGiantDocs      []GiantDocStat  `json:"top_giant_docs"`
	TopGiantSections  []GiantSecStat  `json:"top_giant_sections"`
	TopStatuses       []KeyCount      `json:"top_statuses"`
	TopTypes          []KeyCount      `json:"top_types"`
}

type FolderStat struct {
	Folder       string `json:"folder"`
	ActiveDocs   int    `json:"active_docs"`
	ActiveTokens int    `json:"active_tokens"`
	ArchiveDocs  int    `json:"archive_docs"`
	Recent7d     int    `json:"recent_7d"`
}

type GiantDocStat struct {
	RelPath   string `json:"rel_path"`
	Tier      string `json:"tier"`
	EstTokens int    `json:"est_tokens"`
	LineCount int    `json:"line_count"`
	Sections  int    `json:"sections"`
}

type GiantSecStat struct {
	RelPath       string `json:"rel_path"`
	Slug          string `json:"slug"`
	Heading       string `json:"heading"`
	StartLine     int    `json:"start_line"`
	EndLine       int    `json:"end_line"`
	OwnTokens     int    `json:"own_tokens"`
	SubtreeTokens int    `json:"subtree_tokens"`
}

type KeyCount struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// MapReport gives a compact high-level workspace orientation for an agent.
type MapReport struct {
	RootDir      string       `json:"root_dir"`
	Rev          int64        `json:"rev"`
	ActiveDocs   int          `json:"active_docs"`
	ActiveTokens int          `json:"active_tokens"`
	ArchiveDocs  int          `json:"archive_docs"`
	Folders      []FolderStat `json:"folders"`
	HubDocs      []HubDocInfo `json:"hub_docs"`
	RecentDocs   []RecentDoc  `json:"recent_docs"`
}

type HubDocInfo struct {
	RelPath   string `json:"rel_path"`
	Title     string `json:"title"`
	EstTokens int    `json:"est_tokens"`
	Backlinks int    `json:"backlinks"`
	Status    string `json:"status,omitempty"`
}

type RecentDoc struct {
	RelPath   string `json:"rel_path"`
	Title     string `json:"title"`
	EstTokens int    `json:"est_tokens"`
	Modified  string `json:"modified"`
}

// SearchOptions controls hybrid lexical + metadata + graph + opt-in semantic search.
type SearchOptions struct {
	Query            string
	Where            map[string]string
	Tag              string
	DirPrefix        string
	IncludeArchive   bool
	IncludeDups      bool
	Sort             string // "relevance" (default) or "recent"
	SinceDays        int    // filter documents modified within last N days
	AfterDate        string // YYYY-MM-DD inclusive lower bound on modified date
	BeforeDate       string // YYYY-MM-DD inclusive upper bound on modified date
	Semantic         bool   // Opt-in Layer-2 vector cosine RRF fusion
	SemanticProvider string
	SemanticEndpoint string
	SemanticModel    string
	Limit            int
	BudgetTokens     int
}

type SearchHit struct {
	DocID         int64   `json:"doc_id"`
	RelPath       string  `json:"rel_path"`
	Title         string  `json:"title"`
	Slug          string  `json:"slug"`
	Heading       string  `json:"heading"`
	StartLine     int     `json:"start_line"`
	EndLine       int     `json:"end_line"`
	MatchLine     int     `json:"match_line,omitempty"`
	OwnTokens     int     `json:"own_tokens"`
	SubtreeTokens int     `json:"subtree_tokens"`
	DocTokens     int     `json:"doc_tokens"`
	Tier          string  `json:"tier"`
	Modified      string  `json:"modified"`
	SectionDate   string  `json:"section_date,omitempty"`
	MtimeNS       int64   `json:"-"`
	Status        string  `json:"status,omitempty"`
	DocType       string  `json:"type,omitempty"`
	Backlinks     int     `json:"backlinks"`
	Score         float64 `json:"score"`
	Snippet       string  `json:"snippet"`
}

type SearchResult struct {
	Query          string      `json:"query"`
	Rev            int64       `json:"rev"`
	TotalMatches   int         `json:"total_matches"`
	BudgetTokens   int         `json:"budget_tokens"`
	ReturnedTokens int         `json:"returned_tokens"`
	BaselineTokens int         `json:"baseline_tokens"` // Sum of unique matched full doc tokens
	SemanticNote   string      `json:"semantic_note,omitempty"`
	Hits           []SearchHit `json:"hits"`
}

// OutlineOptions controls section windowing on large documents.
type OutlineOptions struct {
	Tail  int  // Show only the last N sections (ideal for chronological logs)
	Limit int  // Show only the first N sections
	All   bool // Disable automatic compact head+tail summarization on >25-section docs
}

// NewerRef warns when a newer active document links to this older/draft document.
type NewerRef struct {
	RelPath  string `json:"rel_path"`
	Modified string `json:"modified"`
	Status   string `json:"status,omitempty"`
	Signal   string `json:"signal,omitempty"`  // e.g. "중단", "대체", "변경", "superseded"
	Context  string `json:"context,omitempty"` // Line snippet where the link appeared
}

// OutlineReport exposes a document's structure and per-section token sizes.
type OutlineReport struct {
	RelPath       string            `json:"rel_path"`
	Title         string            `json:"title"`
	Rev           int64             `json:"rev"`
	Tier          string            `json:"tier"`
	Modified      string            `json:"modified"`
	MetaDrift     string            `json:"meta_drift,omitempty"`
	LineCount     int               `json:"line_count"`
	EstTokens     int               `json:"est_tokens"`
	Summary       string            `json:"summary,omitempty"`
	Meta          map[string]string `json:"meta,omitempty"`
	Tags          []string          `json:"tags,omitempty"`
	TotalSections int               `json:"total_sections"`
	SectionsMode  string            `json:"sections_mode,omitempty"` // "all", "compact", "tail", "head"
	OmittedAt     int               `json:"omitted_at,omitempty"`
	OmittedCount  int               `json:"omitted_count,omitempty"`
	Sections      []OutlineSection  `json:"sections"`
	NewerRefs     []NewerRef        `json:"newer_refs,omitempty"`
	Backlinks     []LinkRef         `json:"backlinks,omitempty"`
	DuplicateCopy []string          `json:"duplicate_copies,omitempty"`
}

type OutlineSection struct {
	Ord           int      `json:"ord"`
	Slug          string   `json:"slug"`
	Heading       string   `json:"heading"`
	Level         int      `json:"level"`
	StartLine     int      `json:"start_line"`
	EndLine       int      `json:"end_line"`
	OwnTokens     int      `json:"own_tokens"`
	SubtreeTokens int      `json:"subtree_tokens"`
	SectionHash   string   `json:"section_hash"`
	LatestDate    string   `json:"latest_date,omitempty"`
	EntryCount    int      `json:"entry_count,omitempty"`
	OutLinks      []string `json:"out_links,omitempty"`
}

type LinkRef struct {
	RelPath     string `json:"rel_path"`
	SectionSlug string `json:"section_slug,omitempty"`
	Heading     string `json:"heading,omitempty"`
	Kind        string `json:"kind"`
	Anchor      string `json:"anchor,omitempty"`
	EstTokens   int    `json:"est_tokens,omitempty"`
	Tier        string `json:"tier,omitempty"`
	Resolved    bool   `json:"resolved"`
}

// ReadOptions controls token-capped section/slice reading.
type ReadOptions struct {
	MaxTokens  int
	Cursor     int  // 1-based line number to resume from (forward in head mode, backward end-line in tail mode)
	Tail       bool
	TailLines  int  // When > 0, read up to last N lines (implies Tail=true, still capped by MaxTokens)
	AroundLine int  // When > 0, jump directly to 1-based line number and expand symmetrically within MaxTokens
	Shallow    bool
	StartLine  int // explicit --lines start
	EndLine    int // explicit --lines end
}

type ReadResult struct {
	RelPath         string `json:"rel_path"`
	Rev             int64  `json:"rev"`
	Slug            string `json:"slug,omitempty"`
	Heading         string `json:"heading,omitempty"`
	Tail            bool   `json:"tail,omitempty"`
	AroundLine      int    `json:"around_line,omitempty"`
	StartLine       int    `json:"start_line"`
	EndLine         int    `json:"end_line"`
	RangeStartLine  int    `json:"range_start_line"`
	RangeEndLine    int    `json:"range_end_line"`
	SectionHash     string `json:"section_hash"`
	TokensReturned  int    `json:"tokens_returned"`
	DocTotalTokens  int    `json:"doc_total_tokens"`
	TokensRemaining int    `json:"tokens_remaining"`
	TokensSaved     int    `json:"tokens_saved"`
	Truncated       bool   `json:"truncated"`
	NextCursor      int    `json:"next_cursor,omitempty"`
	PrevCursor      int    `json:"prev_cursor,omitempty"`
	Content         string `json:"content"`
}

// LinksReport shows outgoing links, incoming backlinks, implicit mentions, duplicates, and optional 2-hop neighbors.
type LinksReport struct {
	RelPath         string    `json:"rel_path"`
	Rev             int64     `json:"rev"`
	EstTokens       int       `json:"est_tokens"`
	Tier            string    `json:"tier"`
	TotalOutgoing   int       `json:"total_outgoing"`
	TotalBacklinks  int       `json:"total_backlinks"`
	Outgoing        []LinkRef `json:"outgoing"`
	Unresolved      []LinkRef `json:"unresolved,omitempty"`
	Backlinks       []LinkRef `json:"backlinks"`
	MentionsOut     []LinkRef `json:"mentions_out,omitempty"`
	MentionedBy     []LinkRef `json:"mentioned_by,omitempty"`
	TwoHopNeighbors []LinkRef `json:"two_hop_neighbors,omitempty"`
	Duplicates      []string  `json:"duplicates,omitempty"`
}

// ChangesReport summarizes incremental revisions or recently modified files.
type ChangesReport struct {
	CurrentRev int64         `json:"current_rev"`
	Mode       string        `json:"mode"` // "revision" or "mtime"
	SinceLabel string        `json:"since"`
	Count      int           `json:"count"`
	Items      []ChangeEntry `json:"items"`
}

type ChangeEntry struct {
	RelPath         string   `json:"rel_path"`
	Action          string   `json:"action"` // added, modified, deleted, recent
	EstTokens       int      `json:"est_tokens"`
	DeltaTokens     int      `json:"delta_tokens,omitempty"`
	Modified        string   `json:"modified"`
	Tier            string   `json:"tier,omitempty"`
	TotalSections   int      `json:"total_sections,omitempty"`
	LatestSlug      string   `json:"latest_slug,omitempty"`
	ChangeSource    string   `json:"change_source,omitempty"` // "revision", "git", "headings"
	ChangedHeadings []string `json:"changed_headings,omitempty"`
}

// Audit computes comprehensive workspace token and graph diagnostics.
func (s *Store) Audit(topN int) (*AuditReport, error) {
	if topN <= 0 {
		topN = 10
	}
	rep := &AuditReport{
		RootDir: s.RootDir,
		DBPath:  s.DBPath,
		Rev:     s.CurrentRev(),
	}

	now := time.Now()
	cut24h := now.Add(-24 * time.Hour).UnixNano()
	cut7d := now.Add(-7 * 24 * time.Hour).UnixNano()

	_ = s.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(est_tokens), 0) FROM documents`).Scan(&rep.TotalDocs, &rep.TotalTokens)
	_ = s.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(est_tokens), 0) FROM documents WHERE tier = 'active'`).Scan(&rep.ActiveDocs, &rep.ActiveTokens)
	_ = s.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(est_tokens), 0) FROM documents WHERE tier = 'archive'`).Scan(&rep.ArchiveDocs, &rep.ArchiveTokens)
	if rep.TotalTokens > 0 {
		rep.ArchivePctTokens = round1(float64(rep.ArchiveTokens) * 100 / float64(rep.TotalTokens))
	}

	_ = s.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(est_tokens), 0) FROM documents WHERE canonical_doc_id IS NOT NULL`).Scan(&rep.DuplicateDocs, &rep.DuplicateTokens)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM (SELECT stem FROM documents GROUP BY stem HAVING COUNT(*) > 1)`).Scan(&rep.AmbiguousStems)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM documents d WHERE NOT EXISTS (SELECT 1 FROM sections s WHERE s.doc_id = d.id AND s.level > 0)`).Scan(&rep.ZeroHeadingDocs)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM documents WHERE frontmatter_json != '{}'`).Scan(&rep.FrontmatterDocs)
	if rep.TotalDocs > 0 {
		rep.FrontmatterPct = round1(float64(rep.FrontmatterDocs) * 100 / float64(rep.TotalDocs))
	}

	_ = s.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN resolved = 1 THEN 1 ELSE 0 END), 0) FROM links WHERE kind != 'mention'`).Scan(&rep.TotalLinks, &rep.ResolvedLinks)
	if rep.TotalLinks > 0 {
		rep.LinkResolvePct = round1(float64(rep.ResolvedLinks) * 100 / float64(rep.TotalLinks))
	}
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM links WHERE kind = 'mention'`).Scan(&rep.ImplicitMentions)
	_ = s.DB.QueryRow(`SELECT COUNT(*), COALESCE(MAX(model), '') FROM section_embeddings`).Scan(&rep.EmbeddedSections, &rep.EmbeddingModel)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM tags`).Scan(&rep.TotalTags)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM documents WHERE mtime_ns >= ?`, cut24h).Scan(&rep.Recent24hDocs)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM documents WHERE mtime_ns >= ?`, cut7d).Scan(&rep.Recent7dDocs)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM sections s JOIN documents d ON d.id = s.doc_id WHERE d.tier = 'active' AND d.canonical_doc_id IS NULL AND s.own_tokens > 2000`).Scan(&rep.OversizedSections)

	// Top folders
	fStats, err := s.topFolderStats(cut7d, topN)
	if err == nil {
		rep.TopFolders = fStats
	}

	// Top giant active docs
	rows, err := s.DB.Query(`
		SELECT d.rel_path, d.tier, d.est_tokens, d.line_count,
		       (SELECT COUNT(*) FROM sections s WHERE s.doc_id = d.id)
		FROM documents d
		WHERE d.canonical_doc_id IS NULL
		ORDER BY d.est_tokens DESC
		LIMIT ?`, topN)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var g GiantDocStat
			if err := rows.Scan(&g.RelPath, &g.Tier, &g.EstTokens, &g.LineCount, &g.Sections); err == nil {
				rep.TopGiantDocs = append(rep.TopGiantDocs, g)
			}
		}
	}

	// Top giant sections (own_tokens to find unsliced giant blocks)
	srows, err := s.DB.Query(`
		SELECT d.rel_path, s.slug, s.heading, s.start_line, s.end_line, s.own_tokens, s.subtree_tokens
		FROM sections s
		JOIN documents d ON d.id = s.doc_id
		WHERE d.tier = 'active' AND d.canonical_doc_id IS NULL
		ORDER BY s.own_tokens DESC
		LIMIT ?`, topN)
	if err == nil {
		defer srows.Close()
		for srows.Next() {
			var g GiantSecStat
			if err := srows.Scan(&g.RelPath, &g.Slug, &g.Heading, &g.StartLine, &g.EndLine, &g.OwnTokens, &g.SubtreeTokens); err == nil {
				rep.TopGiantSections = append(rep.TopGiantSections, g)
			}
		}
	}

	rep.TopStatuses = s.topMetaValues("status", 8)
	rep.TopTypes = s.topMetaValues("type", 8)
	return rep, nil
}

func (s *Store) topMetaValues(key string, limit int) []KeyCount {
	rows, err := s.DB.Query(`
		SELECT value, COUNT(*) as cnt
		FROM doc_meta
		WHERE key = ?
		GROUP BY value
		ORDER BY cnt DESC
		LIMIT ?`, key, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []KeyCount
	for rows.Next() {
		var kc KeyCount
		if err := rows.Scan(&kc.Value, &kc.Count); err == nil {
			out = append(out, kc)
		}
	}
	return out
}

func (s *Store) topFolderStats(cut7d int64, limit int) ([]FolderStat, error) {
	rows, err := s.DB.Query(`SELECT dir_path, tier, est_tokens, mtime_ns, canonical_doc_id FROM documents`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	agg := map[string]*FolderStat{}
	for rows.Next() {
		var dirPath, tier string
		var tok int
		var mtime int64
		var canon sql.NullInt64
		if err := rows.Scan(&dirPath, &tier, &tok, &mtime, &canon); err != nil {
			continue
		}
		top := "(root)"
		if dirPath != "" {
			top = strings.Split(dirPath, "/")[0]
		}
		fs, ok := agg[top]
		if !ok {
			fs = &FolderStat{Folder: top}
			agg[top] = fs
		}
		if tier == "active" {
			if !canon.Valid {
				fs.ActiveDocs++
				fs.ActiveTokens += tok
			}
			if mtime >= cut7d {
				fs.Recent7d++
			}
		} else {
			fs.ArchiveDocs++
		}
	}

	out := make([]FolderStat, 0, len(agg))
	for _, v := range agg {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ActiveTokens != out[j].ActiveTokens {
			return out[i].ActiveTokens > out[j].ActiveTokens
		}
		return out[i].Folder < out[j].Folder
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Map produces a compact high-level workspace map for agent orientation.
func (s *Store) Map(topFolders int, topHubs int, recentLimit int) (*MapReport, error) {
	if topFolders <= 0 {
		topFolders = 12
	}
	if topHubs <= 0 {
		topHubs = 10
	}
	if recentLimit <= 0 {
		recentLimit = 8
	}
	cut7d := time.Now().Add(-7 * 24 * time.Hour).UnixNano()

	rep := &MapReport{
		RootDir: s.RootDir,
		Rev:     s.CurrentRev(),
	}
	_ = s.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(est_tokens), 0) FROM documents WHERE tier = 'active' AND canonical_doc_id IS NULL`).Scan(&rep.ActiveDocs, &rep.ActiveTokens)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM documents WHERE tier = 'archive'`).Scan(&rep.ArchiveDocs)

	fStats, _ := s.topFolderStats(cut7d, 0)
	for _, f := range fStats {
		if f.ActiveDocs > 0 {
			rep.Folders = append(rep.Folders, f)
			if len(rep.Folders) >= topFolders {
				break
			}
		}
	}

	// Hub docs: ranked primarily by active explicit incoming backlink authority across active canonical docs
	hrows, err := s.DB.Query(`
		SELECT d.rel_path, d.title, d.est_tokens,
		       COUNT(DISTINCT CASE WHEN sd.tier = 'active' AND sd.canonical_doc_id IS NULL THEN l.src_doc_id END) AS bl_cnt,
		       COALESCE((SELECT m.value FROM doc_meta m WHERE m.doc_id = d.id AND m.key = 'status' LIMIT 1), '') AS status
		FROM documents d
		LEFT JOIN links l ON l.dst_doc_id = d.id AND l.resolved = 1 AND l.kind != 'mention'
		LEFT JOIN documents sd ON sd.id = l.src_doc_id
		WHERE d.tier = 'active' AND d.canonical_doc_id IS NULL
		GROUP BY d.id
		HAVING bl_cnt > 0
		ORDER BY bl_cnt DESC, d.mtime_ns DESC
		LIMIT ?`, topHubs)
	if err == nil {
		defer hrows.Close()
		for hrows.Next() {
			var h HubDocInfo
			if err := hrows.Scan(&h.RelPath, &h.Title, &h.EstTokens, &h.Backlinks, &h.Status); err == nil {
				rep.HubDocs = append(rep.HubDocs, h)
			}
		}
	}

	// Recently modified active docs
	rrows, err := s.DB.Query(`
		SELECT rel_path, title, est_tokens, mtime_ns
		FROM documents
		WHERE tier = 'active' AND canonical_doc_id IS NULL
		ORDER BY mtime_ns DESC
		LIMIT ?`, recentLimit)
	if err == nil {
		defer rrows.Close()
		for rrows.Next() {
			var r RecentDoc
			var mtime int64
			if err := rrows.Scan(&r.RelPath, &r.Title, &r.EstTokens, &mtime); err == nil {
				r.Modified = time.Unix(0, mtime).Format("2006-01-02 15:04")
				rep.RecentDocs = append(rep.RecentDocs, r)
			}
		}
	}

	return rep, nil
}

// Search executes hybrid Dual-FTS5 (unicode61 + trigram) + 2-char CJK fallback + inline operators + facet + graph ranking.
func (s *Store) Search(opts SearchOptions) (*SearchResult, error) {
	if opts.Limit <= 0 {
		opts.Limit = 10
	}
	if opts.BudgetTokens <= 0 {
		opts.BudgetTokens = 600
	}
	// Parse inline operators embedded inside Query (e.g. "유튜브 mod:>=2026-12-01 status:active")
	rawQuery := opts.Query
	opts = applyInlineQueryOperators(opts)

	res := &SearchResult{
		Query:        rawQuery,
		Rev:          s.CurrentRev(),
		BudgetTokens: opts.BudgetTokens,
	}

	// Build allowed doc filter SQL
	filterSQL, filterArgs := buildDocFilterSQL(opts)

	qTokens := extractQueryTokens(opts.Query)
	if len(qTokens) == 0 {
		// Pure metadata/date/facet browse mode
		return s.browseByFilters(res, opts, filterSQL, filterArgs)
	}

	// Score accumulator keyed by section_id
	type secCandidate struct {
		sectionID int64
		docID     int64
		rrfScore  float64
		bodyText  string
	}
	cands := map[int64]*secCandidate{}
	const rrfK = 60.0

	// 1. Word-level FTS5 (unicode61 prefix match)
	wordExpr := buildWordFTSQuery(qTokens)
	if wordExpr != "" {
		rows, err := s.DB.Query(`
			SELECT f.section_id, f.doc_id, f.body
			FROM fts_word f
			JOIN documents d ON d.id = f.doc_id
			WHERE fts_word MATCH ? `+filterSQL+`
			ORDER BY bm25(fts_word, 0, 0, 6.0, 4.0, 1.0)
			LIMIT 80`, append([]any{wordExpr}, filterArgs...)...)
		if err == nil {
			rank := 1
			for rows.Next() {
				var sid, did int64
				var body string
				if err := rows.Scan(&sid, &did, &body); err == nil {
					c, ok := cands[sid]
					if !ok {
						c = &secCandidate{sectionID: sid, docID: did, bodyText: body}
						cands[sid] = c
					}
					c.rrfScore += 1.0 / (rrfK + float64(rank))
					rank++
				}
			}
			rows.Close()
		}
	}

	// 2. Trigram FTS5 (for tokens with rune length >= 3: Korean compounds & substrings)
	triExpr := buildTrigramFTSQuery(qTokens)
	if triExpr != "" {
		rows, err := s.DB.Query(`
			SELECT f.section_id, f.doc_id, f.body
			FROM fts_trigram f
			JOIN documents d ON d.id = f.doc_id
			WHERE fts_trigram MATCH ? `+filterSQL+`
			ORDER BY bm25(fts_trigram, 0, 0, 5.0, 3.5, 1.0)
			LIMIT 80`, append([]any{triExpr}, filterArgs...)...)
		if err == nil {
			rank := 1
			for rows.Next() {
				var sid, did int64
				var body string
				if err := rows.Scan(&sid, &did, &body); err == nil {
					c, ok := cands[sid]
					if !ok {
						c = &secCandidate{sectionID: sid, docID: did, bodyText: body}
						cands[sid] = c
					}
					c.rrfScore += 1.15 / (rrfK + float64(rank))
					rank++
				}
			}
			rows.Close()
		}
	}

	// 3. Fallback for short 2-char CJK tokens (e.g., "회의", "인증", "기획") that trigram cannot index
	// or if FTS returned too few matches (e.g., mid-word Korean compound match).
	shortCJK := collectShortCJKTokens(qTokens)
	if len(shortCJK) > 0 && len(cands) < opts.Limit*3 {
		var likeConds []string
		likeArgs := make([]any, 0, len(shortCJK)*3+len(filterArgs))
		for _, tok := range shortCJK {
			pat := "%" + tok + "%"
			likeConds = append(likeConds, `(f.title LIKE ? OR f.heading LIKE ? OR f.body LIKE ?)`)
			likeArgs = append(likeArgs, pat, pat, pat)
		}
		likeArgs = append(likeArgs, filterArgs...)
		q := `
			SELECT f.section_id, f.doc_id, f.body
			FROM fts_word f
			JOIN documents d ON d.id = f.doc_id
			WHERE (` + strings.Join(likeConds, " AND ") + `) ` + filterSQL + `
			ORDER BY d.mtime_ns DESC
			LIMIT 60`
		rows, err := s.DB.Query(q, likeArgs...)
		if err == nil {
			rank := 1
			for rows.Next() {
				var sid, did int64
				var body string
				if err := rows.Scan(&sid, &did, &body); err == nil {
					c, ok := cands[sid]
					if !ok {
						c = &secCandidate{sectionID: sid, docID: did, bodyText: body}
						cands[sid] = c
					}
					c.rrfScore += 0.9 / (rrfK + float64(rank))
					rank++
				}
			}
			rows.Close()
		}
	}

	// 4. Opt-in Layer-2 Semantic Vector Search (RRF fusion with lexical Dual-FTS5)
	useSemantic := opts.Semantic || (s.Config != nil && s.Config.Semantic.Enabled)
	if useSemantic && strings.TrimSpace(opts.Query) != "" {
		semHits, semNote := s.semanticSearch(opts.Query, opts, filterSQL, filterArgs)
		res.SemanticNote = semNote
		for idx, sh := range semHits {
			c, ok := cands[sh.sectionID]
			if !ok {
				c = &secCandidate{sectionID: sh.sectionID, docID: sh.docID, bodyText: sh.body}
				cands[sh.sectionID] = c
			}
			// Weight semantic rank via RRF + subtle cosine bonus
			c.rrfScore += 1.25/(rrfK+float64(idx+1)) + float64(sh.sim)*0.008
		}
	}

	if len(cands) == 0 {
		return res, nil
	}

	// Hydrate candidate sections with structural metadata, backlink count, and recency/status signals
	now := time.Now()
	cut2d := now.Add(-48 * time.Hour).UnixNano()
	cut7d := now.Add(-7 * 24 * time.Hour).UnixNano()
	cut30d := now.Add(-30 * 24 * time.Hour).UnixNano()
	cut90d := now.Add(-90 * 24 * time.Hour).UnixNano()

	hits := make([]SearchHit, 0, len(cands))
	for _, c := range cands {
		var h SearchHit
		var mtime int64
		err := s.DB.QueryRow(`
			SELECT d.id, d.rel_path, d.title, d.est_tokens, d.tier, d.mtime_ns,
			       s.slug, s.heading, s.start_line, s.end_line, s.own_tokens, s.subtree_tokens, s.latest_date,
			       (SELECT COUNT(DISTINCT CASE WHEN sd.tier = 'active' AND sd.canonical_doc_id IS NULL THEN l.src_doc_id END)
			        FROM links l LEFT JOIN documents sd ON sd.id = l.src_doc_id
			        WHERE l.dst_doc_id = d.id AND l.resolved = 1 AND l.kind != 'mention'),
			       COALESCE((SELECT m.value FROM doc_meta m WHERE m.doc_id = d.id AND m.key = 'status' LIMIT 1), ''),
			       COALESCE((SELECT m.value FROM doc_meta m WHERE m.doc_id = d.id AND m.key = 'type' LIMIT 1), '')
			FROM sections s
			JOIN documents d ON d.id = s.doc_id
			WHERE s.id = ?`, c.sectionID).Scan(
			&h.DocID, &h.RelPath, &h.Title, &h.DocTokens, &h.Tier, &mtime,
			&h.Slug, &h.Heading, &h.StartLine, &h.EndLine, &h.OwnTokens, &h.SubtreeTokens, &h.SectionDate,
			&h.Backlinks, &h.Status, &h.DocType,
		)
		if err != nil {
			continue
		}
		h.MtimeNS = mtime
		h.Modified = time.Unix(0, mtime).Format("2006-01-02")
		h.MatchLine = findBestMatchLine(c.bodyText, h.StartLine, qTokens)

		score := c.rrfScore * 100.0
		// Structural & hygiene signals
		titleLower := strings.ToLower(h.Title)
		headingLower := strings.ToLower(h.Heading)
		pathLower := strings.ToLower(h.RelPath)
		matchedTitle := 0
		matchedHeading := 0
		for _, tok := range qTokens {
			tl := strings.ToLower(tok)
			if strings.Contains(titleLower, tl) || strings.Contains(pathLower, tl) {
				matchedTitle++
			}
			if strings.Contains(headingLower, tl) {
				matchedHeading++
			}
		}
		if matchedTitle > 0 {
			score += 1.2 * (float64(matchedTitle) / float64(len(qTokens)))
		}
		if matchedHeading > 0 {
			score += 0.9 * (float64(matchedHeading) / float64(len(qTokens)))
		}
		if h.Backlinks > 0 {
			score += math.Min(0.8, 0.25*math.Log1p(float64(h.Backlinks)))
		}
		if mtime >= cut2d {
			score += 0.55
		} else if mtime >= cut7d {
			score += 0.35
		} else if mtime >= cut30d {
			score += 0.15
		} else if mtime < cut90d {
			score -= 0.15
		}
		score += statusScoreDelta(h.Status)
		if h.Tier == "archive" {
			score *= 0.45
		}

		h.Score = math.Round(score*100) / 100
		h.Snippet = makeSnippet(c.bodyText, qTokens, 130)
		hits = append(hits, h)
	}

	sort.Slice(hits, func(i, j int) bool {
		if strings.EqualFold(opts.Sort, "recent") {
			if hits[i].MtimeNS != hits[j].MtimeNS {
				return hits[i].MtimeNS > hits[j].MtimeNS
			}
		}
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].RelPath < hits[j].RelPath
	})

	res.TotalMatches = len(hits)

	// Keep at most 2 sections per doc to maximize coverage across documents
	perDoc := map[int64]int{}
	seenBaselineDoc := map[int64]bool{}
	usedBudget := 40 // header overhead

	for _, h := range hits {
		if len(res.Hits) >= opts.Limit {
			break
		}
		if perDoc[h.DocID] >= 2 {
			continue
		}
		hitTokens := tokens.Estimate(h.RelPath + " " + h.Heading + " " + h.Snippet) + 18
		if len(res.Hits) > 0 && usedBudget+hitTokens > opts.BudgetTokens {
			break
		}
		usedBudget += hitTokens
		perDoc[h.DocID]++
		if !seenBaselineDoc[h.DocID] {
			seenBaselineDoc[h.DocID] = true
			res.BaselineTokens += h.DocTokens
		}
		res.Hits = append(res.Hits, h)
	}
	res.ReturnedTokens = usedBudget
	return res, nil
}

func (s *Store) browseByFilters(res *SearchResult, opts SearchOptions, filterSQL string, filterArgs []any) (*SearchResult, error) {
	q := `
		SELECT d.id, d.rel_path, d.title, d.est_tokens, d.tier, d.mtime_ns, d.summary,
		       (SELECT COUNT(DISTINCT CASE WHEN sd.tier = 'active' AND sd.canonical_doc_id IS NULL THEN l.src_doc_id END)
		        FROM links l LEFT JOIN documents sd ON sd.id = l.src_doc_id
		        WHERE l.dst_doc_id = d.id AND l.resolved = 1 AND l.kind != 'mention'),
		       COALESCE((SELECT m.value FROM doc_meta m WHERE m.doc_id = d.id AND m.key = 'status' LIMIT 1), ''),
		       COALESCE((SELECT m.value FROM doc_meta m WHERE m.doc_id = d.id AND m.key = 'type' LIMIT 1), '')
		FROM documents d
		WHERE 1=1 ` + filterSQL + `
		ORDER BY d.mtime_ns DESC
		LIMIT ?`
	args := append(filterArgs, opts.Limit)
	rows, err := s.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	used := 40
	for rows.Next() {
		var h SearchHit
		var mtime int64
		if err := rows.Scan(&h.DocID, &h.RelPath, &h.Title, &h.DocTokens, &h.Tier, &mtime, &h.Snippet, &h.Backlinks, &h.Status, &h.DocType); err != nil {
			continue
		}
		h.MtimeNS = mtime
		h.Modified = time.Unix(0, mtime).Format("2006-01-02")
		h.OwnTokens = h.DocTokens
		h.SubtreeTokens = h.DocTokens
		h.Score = 1.0
		ht := tokens.Estimate(h.RelPath+" "+h.Title+" "+h.Snippet) + 18
		if len(res.Hits) > 0 && used+ht > opts.BudgetTokens {
			break
		}
		used += ht
		res.BaselineTokens += h.DocTokens
		res.Hits = append(res.Hits, h)
	}
	res.TotalMatches = len(res.Hits)
	res.ReturnedTokens = used
	return res, nil
}

func statusScoreDelta(status string) float64 {
	st := strings.ToLower(strings.TrimSpace(status))
	if st == "" {
		return 0
	}
	// Check authoritative/active signals first
	for _, pos := range []string{"active", "approved", "published", "final", "확정", "최종", "승인", "목차", "index"} {
		if st == pos || strings.HasPrefix(st, pos) {
			return 0.85
		}
	}
	// Penalize drafts / tentative / pending documents so active canonical docs win
	for _, neg := range []string{"draft", "wip", "todo", "가안", "초안", "미개발", "보류", "대기"} {
		if st == neg || strings.Contains(st, neg) {
			return -0.65
		}
	}
	return 0
}

func buildDocFilterSQL(opts SearchOptions) (string, []any) {
	var clauses []string
	var args []any
	if !opts.IncludeArchive {
		clauses = append(clauses, `AND d.tier = 'active'`)
	}
	if !opts.IncludeDups {
		clauses = append(clauses, `AND d.canonical_doc_id IS NULL`)
	}
	if opts.SinceDays > 0 {
		cutoff := time.Now().Add(-time.Duration(opts.SinceDays) * 24 * time.Hour).UnixNano()
		clauses = append(clauses, `AND d.mtime_ns >= ?`)
		args = append(args, cutoff)
	}
	if opts.AfterDate != "" {
		if t, err := parseDateBound(opts.AfterDate, false); err == nil {
			clauses = append(clauses, `AND d.mtime_ns >= ?`)
			args = append(args, t.UnixNano())
		}
	}
	if opts.BeforeDate != "" {
		if t, err := parseDateBound(opts.BeforeDate, true); err == nil {
			clauses = append(clauses, `AND d.mtime_ns <= ?`)
			args = append(args, t.UnixNano())
		}
	}
	if opts.DirPrefix != "" {
		pref := strings.Trim(strings.ReplaceAll(opts.DirPrefix, "\\", "/"), "/")
		clauses = append(clauses, `AND (d.rel_path LIKE ? OR d.dir_path = ?)`)
		args = append(args, pref+"/%", pref)
	}
	if opts.Tag != "" {
		t := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(opts.Tag), "#"))
		clauses = append(clauses, `AND EXISTS (SELECT 1 FROM tags t WHERE t.doc_id = d.id AND t.tag = ?)`)
		args = append(args, t)
	}
	for k, v := range opts.Where {
		kl := strings.ToLower(strings.TrimSpace(k))
		vl := strings.TrimSpace(v)
		if kl == "" || vl == "" {
			continue
		}
		clauses = append(clauses, `AND EXISTS (SELECT 1 FROM doc_meta m WHERE m.doc_id = d.id AND m.key = ? AND lower(m.value) = lower(?))`)
		args = append(args, kl, vl)
	}
	return strings.Join(clauses, " "), args
}

// ResolveDoc finds a document ID and rel_path from an exact path, suffix, or stem.
func (s *Store) ResolveDoc(ref string) (int64, string, error) {
	clean := strings.TrimSpace(strings.ReplaceAll(ref, "\\", "/"))
	clean = strings.TrimPrefix(clean, "./")
	if clean == "" {
		return 0, "", fmt.Errorf("empty document reference")
	}
	lower := strings.ToLower(clean)

	// 1. Exact path match (case-insensitive)
	var id int64
	var rel string
	if err := s.DB.QueryRow(`SELECT id, rel_path FROM documents WHERE lower(rel_path) = ? OR lower(rel_path) = ? ORDER BY (tier='active') DESC, (canonical_doc_id IS NULL) DESC LIMIT 1`,
		lower, lower+".md").Scan(&id, &rel); err == nil {
		return id, rel, nil
	}

	// 2. Suffix path match
	suffix := "%/" + strings.TrimPrefix(lower, "/")
	if err := s.DB.QueryRow(`SELECT id, rel_path FROM documents WHERE lower(rel_path) LIKE ? OR lower(rel_path) LIKE ? ORDER BY (tier='active') DESC, (canonical_doc_id IS NULL) DESC, mtime_ns DESC LIMIT 1`,
		suffix, suffix+".md").Scan(&id, &rel); err == nil {
		return id, rel, nil
	}

	// 3. Stem match
	stem := strings.TrimSuffix(filepath.Base(lower), filepath.Ext(lower))
	if err := s.DB.QueryRow(`SELECT id, rel_path FROM documents WHERE stem = ? ORDER BY (tier='active') DESC, (canonical_doc_id IS NULL) DESC, mtime_ns DESC LIMIT 1`,
		stem).Scan(&id, &rel); err == nil {
		return id, rel, nil
	}

	return 0, "", fmt.Errorf("document %q not found in index", ref)
}

// Outline returns frontmatter metadata, hierarchical heading tree with token sizes, and backlinks.
func (s *Store) Outline(docRef string) (*OutlineReport, error) {
	return s.OutlineWithOptions(docRef, OutlineOptions{})
}

// OutlineWithOptions returns a document outline with optional head/tail section windowing and staleness hints.
func (s *Store) OutlineWithOptions(docRef string, opts OutlineOptions) (*OutlineReport, error) {
	docID, _, err := s.ResolveDoc(docRef)
	if err != nil {
		return nil, err
	}

	var rep OutlineReport
	var mtime int64
	var contentHash string
	var canonID sql.NullInt64
	err = s.DB.QueryRow(`
		SELECT rel_path, title, rev, tier, mtime_ns, line_count, est_tokens, summary, content_hash, canonical_doc_id
		FROM documents WHERE id = ?`, docID).Scan(
		&rep.RelPath, &rep.Title, &rep.Rev, &rep.Tier, &mtime, &rep.LineCount, &rep.EstTokens, &rep.Summary, &contentHash, &canonID,
	)
	if err != nil {
		return nil, err
	}
	rep.Modified = time.Unix(0, mtime).Format("2006-01-02 15:04")

	// Compact meta summary (top useful keys)
	metaMap := map[string]string{}
	mrows, err := s.DB.Query(`SELECT key, value FROM doc_meta WHERE doc_id = ?`, docID)
	if err == nil {
		for mrows.Next() {
			var k, v string
			if err := mrows.Scan(&k, &v); err == nil {
				if prev, ok := metaMap[k]; ok {
					metaMap[k] = prev + ", " + v
				} else {
					metaMap[k] = v
				}
			}
		}
		mrows.Close()
	}
	if len(metaMap) > 0 {
		rep.Meta = metaMap
		// Detect significant drift between frontmatter `updated` and actual disk mtime
		if upd, ok := metaMap["updated"]; ok {
			rep.MetaDrift = computeMetaDrift(upd, mtime)
		}
	}

	// Tags
	trows, err := s.DB.Query(`SELECT DISTINCT tag FROM tags WHERE doc_id = ? ORDER BY tag`, docID)
	if err == nil {
		for trows.Next() {
			var t string
			if err := trows.Scan(&t); err == nil {
				rep.Tags = append(rep.Tags, t)
			}
		}
		trows.Close()
	}

	// Outgoing explicit links grouped by section_ord
	secLinks := map[int][]string{}
	lrows, err := s.DB.Query(`
		SELECT l.src_section_ord, COALESCE(d.rel_path, l.raw_target), l.target_anchor
		FROM links l
		LEFT JOIN documents d ON d.id = l.dst_doc_id
		WHERE l.src_doc_id = ? AND l.kind != 'mention'`, docID)
	if err == nil {
		for lrows.Next() {
			var ord int
			var tgt, anch string
			if err := lrows.Scan(&ord, &tgt, &anch); err == nil {
				if anch != "" {
					tgt += "#" + anch
				}
				secLinks[ord] = append(secLinks[ord], tgt)
			}
		}
		lrows.Close()
	}

	// Sections
	srows, err := s.DB.Query(`
		SELECT ord, slug, heading, level, start_line, end_line, own_tokens, subtree_tokens, section_hash, latest_date, entry_count
		FROM sections
		WHERE doc_id = ?
		ORDER BY ord ASC`, docID)
	if err != nil {
		return nil, err
	}
	var allSections []OutlineSection
	for srows.Next() {
		var sec OutlineSection
		if err := srows.Scan(&sec.Ord, &sec.Slug, &sec.Heading, &sec.Level, &sec.StartLine, &sec.EndLine, &sec.OwnTokens, &sec.SubtreeTokens, &sec.SectionHash, &sec.LatestDate, &sec.EntryCount); err == nil {
			if ls := secLinks[sec.Ord]; len(ls) > 0 {
				sec.OutLinks = dedupStrings(ls)
			}
			allSections = append(allSections, sec)
		}
	}
	srows.Close()

	rep.TotalSections = len(allSections)
	rep.SectionsMode = "all"
	if opts.Tail > 0 && len(allSections) > opts.Tail {
		rep.Sections = allSections[len(allSections)-opts.Tail:]
		rep.SectionsMode = "tail"
	} else if opts.Limit > 0 && len(allSections) > opts.Limit {
		rep.Sections = allSections[:opts.Limit]
		rep.SectionsMode = "head"
	} else if !opts.All && opts.Tail == 0 && opts.Limit == 0 && len(allSections) > 25 {
		// Smart default compact windowing: head 8 + omitted middle + tail 12
		const headN, tailN = 8, 12
		rep.Sections = make([]OutlineSection, 0, headN+tailN)
		rep.Sections = append(rep.Sections, allSections[:headN]...)
		rep.Sections = append(rep.Sections, allSections[len(allSections)-tailN:]...)
		rep.OmittedAt = headN
		rep.OmittedCount = len(allSections) - (headN + tailN)
		rep.SectionsMode = "compact"
	} else {
		rep.Sections = allSections
	}

	// Warn if newer active documents reference this document, including link context & change signals
	rep.NewerRefs = s.loadNewerBacklinks(docID, mtime, 3)

	// Incoming active backlinks
	rep.Backlinks = s.loadBacklinks(docID, 25, false)
	rep.DuplicateCopy = s.loadDuplicatePaths(docID, contentHash)
	return &rep, nil
}

func (s *Store) loadNewerBacklinks(docID int64, docMtimeNS int64, limit int) []NewerRef {
	threshold := docMtimeNS + int64(24*time.Hour)
	rows, err := s.DB.Query(`
		SELECT d.rel_path, d.mtime_ns, d.title,
		       COALESCE((SELECT m.value FROM doc_meta m WHERE m.doc_id = d.id AND m.key = 'status' LIMIT 1), ''),
		       l.context_snippet
		FROM links l
		JOIN documents d ON d.id = l.src_doc_id
		WHERE l.dst_doc_id = ? AND l.resolved = 1 AND l.kind != 'mention'
		  AND d.tier = 'active' AND d.canonical_doc_id IS NULL
		  AND d.mtime_ns > ?
		ORDER BY d.mtime_ns DESC
		LIMIT ?`, docID, threshold, limit*4)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []NewerRef
	seen := map[string]bool{}
	for rows.Next() {
		var nr NewerRef
		var mt int64
		var title string
		if err := rows.Scan(&nr.RelPath, &mt, &title, &nr.Status, &nr.Context); err == nil {
			if seen[nr.RelPath] {
				continue
			}
			seen[nr.RelPath] = true
			nr.Modified = time.Unix(0, mt).Format("2006-01-02")
			nr.Signal = detectChangeSignal(title + " " + nr.Status + " " + nr.Context)
			out = append(out, nr)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func detectChangeSignal(text string) string {
	low := strings.ToLower(text)
	checks := []struct {
		kw    string
		label string
	}{
		{"중단", "중단"},
		{"폐기", "폐기"},
		{"대체", "대체"},
		{"교체", "교체"},
		{"변경", "변경"},
		{"보류", "보류"},
		{"superseded", "superseded"},
		{"deprecated", "deprecated"},
		{"replaced", "replaced"},
		{"paused", "paused"},
	}
	var found []string
	for _, c := range checks {
		if strings.Contains(low, c.kw) {
			found = append(found, c.label)
			if len(found) >= 2 {
				break
			}
		}
	}
	return strings.Join(found, "/")
}

func computeMetaDrift(updatedRaw string, mtimeNS int64) string {
	updDate := ""
	if len(updatedRaw) >= 10 {
		cand := updatedRaw[:10]
		if _, err := time.Parse("2006-01-02", cand); err == nil {
			updDate = cand
		}
	}
	if updDate == "" {
		return ""
	}
	updTime, err := time.Parse("2006-01-02", updDate)
	if err != nil {
		return ""
	}
	fileTime := time.Unix(0, mtimeNS)
	fileDate := fileTime.Format("2006-01-02")
	fileDay, _ := time.Parse("2006-01-02", fileDate)
	days := int(fileDay.Sub(updTime).Hours() / 24)
	if days >= 2 {
		return fmt.Sprintf("frontmatter updated=%s vs file mtime=%s (%dd newer on disk)", updDate, fileDate, days)
	}
	return ""
}

// Read returns a token-capped exact section or line slice from disk with cursor pagination.
func (s *Store) Read(target string, opts ReadOptions) (*ReadResult, error) {
	if opts.MaxTokens <= 0 {
		opts.MaxTokens = 800
	}

	docRef := target
	secSlug := ""
	var docID int64
	var relPath string
	var err error
	// If target contains '#', split doc#slug first so stem matching does not swallow '#slug'
	if idx := strings.LastIndex(target, "#"); idx > 0 {
		left := strings.TrimSpace(target[:idx])
		right := strings.TrimSpace(target[idx+1:])
		if id, rp, rerr := s.ResolveDoc(left); rerr == nil {
			docID, relPath = id, rp
			docRef = left
			secSlug = right
		} else {
			docID, relPath, err = s.ResolveDoc(target)
		}
	} else {
		docID, relPath, err = s.ResolveDoc(docRef)
	}
	if err != nil {
		return nil, err
	}

	var docRev int64
	var docTotalTok, docLineCount int
	if err := s.DB.QueryRow(`SELECT rev, est_tokens, line_count FROM documents WHERE id = ?`, docID).Scan(&docRev, &docTotalTok, &docLineCount); err != nil {
		return nil, err
	}

	rangeStart := 1
	rangeEnd := docLineCount
	var heading, matchedSlug, secHash string

	if opts.StartLine > 0 {
		rangeStart = opts.StartLine
		if opts.EndLine > 0 && opts.EndLine >= opts.StartLine {
			rangeEnd = opts.EndLine
		}
	} else if secSlug != "" {
		var sLine, bEnd, eLine int
		err := s.DB.QueryRow(`
			SELECT slug, heading, start_line, body_end_line, end_line, section_hash
			FROM sections
			WHERE doc_id = ? AND (lower(slug) = lower(?) OR lower(heading) = lower(?))
			LIMIT 1`, docID, secSlug, secSlug).Scan(&matchedSlug, &heading, &sLine, &bEnd, &eLine, &secHash)
		if err != nil {
			// Try partial heading match
			err = s.DB.QueryRow(`
				SELECT slug, heading, start_line, body_end_line, end_line, section_hash
				FROM sections
				WHERE doc_id = ? AND (lower(slug) LIKE ? OR lower(heading) LIKE ?)
				ORDER BY ord ASC LIMIT 1`, docID, "%"+strings.ToLower(secSlug)+"%", "%"+strings.ToLower(secSlug)+"%").Scan(&matchedSlug, &heading, &sLine, &bEnd, &eLine, &secHash)
		}
		if err != nil {
			return nil, fmt.Errorf("section %q not found in %s (run `briefmap outline %q` to list sections)", secSlug, relPath, relPath)
		}
		rangeStart = sLine
		if opts.Shallow {
			rangeEnd = bEnd
		} else {
			rangeEnd = eLine
		}
	}

	// Read actual fresh lines from disk
	absPath := filepath.Join(s.RootDir, filepath.FromSlash(relPath))
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("read file %s: %w", relPath, err)
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")

	if rangeStart < 1 {
		rangeStart = 1
	}
	if rangeEnd > len(lines) || rangeEnd < rangeStart {
		rangeEnd = len(lines)
	}

	var picked []string
	tokAcc := 0
	actualStart := rangeStart
	actualEnd := rangeEnd
	truncated := false
	nextCursor := 0
	prevCursor := 0
	remainingTok := 0

	if opts.TailLines > 0 {
		opts.Tail = true
	}

	if opts.AroundLine > 0 {
		center := opts.AroundLine
		if center < rangeStart {
			center = rangeStart
		}
		if center > rangeEnd {
			center = rangeEnd
		}
		// Resolve containing section metadata if caller didn't specify a #slug
		if matchedSlug == "" {
			_ = s.DB.QueryRow(`
				SELECT slug, heading, section_hash
				FROM sections
				WHERE doc_id = ? AND start_line <= ? AND end_line >= ?
				ORDER BY level DESC, ord DESC LIMIT 1`, docID, center, center).Scan(&matchedSlug, &heading, &secHash)
		}
		// Symmetrically expand lines outward from center within MaxTokens
		lo, hi := center, center
		centerLine := lines[center-1]
		centerTok := tokens.Estimate(centerLine) + 1
		if centerTok > opts.MaxTokens {
			maxChars := opts.MaxTokens * 2
			if maxChars < 200 {
				maxChars = 200
			}
			centerLine = tokens.TruncateRunes(centerLine, maxChars)
			centerTok = tokens.Estimate(centerLine)
		}
		tokAcc = centerTok
		for {
			expanded := false
			if lo > rangeStart {
				lt := tokens.Estimate(lines[lo-2]) + 1
				if tokAcc+lt <= opts.MaxTokens {
					lo--
					tokAcc += lt
					expanded = true
				}
			}
			if hi < rangeEnd {
				lt := tokens.Estimate(lines[hi]) + 1
				if tokAcc+lt <= opts.MaxTokens {
					hi++
					tokAcc += lt
					expanded = true
				}
			}
			if !expanded {
				break
			}
		}
		picked = make([]string, 0, hi-lo+1)
		for ln := lo; ln <= hi; ln++ {
			if ln == center && centerLine != lines[center-1] {
				picked = append(picked, centerLine)
			} else {
				picked = append(picked, lines[ln-1])
			}
		}
		actualStart = lo
		actualEnd = hi
		if lo > rangeStart {
			truncated = true
			prevCursor = lo - 1
			remainingTok += tokens.Estimate(strings.Join(lines[rangeStart-1:lo-1], "\n"))
		}
		if hi < rangeEnd {
			truncated = true
			nextCursor = hi + 1
			remainingTok += tokens.Estimate(strings.Join(lines[hi:rangeEnd], "\n"))
		}
	} else if opts.Tail {
		// Bottom-up reading: collect lines from end backwards up to MaxTokens (and optional TailLines), then restore natural order
		tailEnd := rangeEnd
		if opts.Cursor > 0 && opts.Cursor >= rangeStart && opts.Cursor < rangeEnd {
			tailEnd = opts.Cursor
		}
		var revPicked []string
		firstLn := tailEnd + 1
		for ln := tailEnd; ln >= rangeStart; ln-- {
			if opts.TailLines > 0 && len(revPicked) >= opts.TailLines {
				truncated = true
				break
			}
			line := lines[ln-1]
			lt := tokens.Estimate(line) + 1
			if len(revPicked) > 0 && tokAcc+lt > opts.MaxTokens {
				truncated = true
				break
			}
			if len(revPicked) == 0 && lt > opts.MaxTokens {
				maxChars := opts.MaxTokens * 2
				if maxChars < 200 {
					maxChars = 200
				}
				line = tokens.TruncateRunes(line, maxChars)
				lt = tokens.Estimate(line)
				revPicked = append(revPicked, line)
				tokAcc += lt
				firstLn = ln
				if ln > rangeStart {
					truncated = true
				}
				break
			}
			revPicked = append(revPicked, line)
			tokAcc += lt
			firstLn = ln
		}
		// Reverse back to top-to-bottom order
		picked = make([]string, len(revPicked))
		for i := range revPicked {
			picked[i] = revPicked[len(revPicked)-1-i]
		}
		actualStart = firstLn
		actualEnd = tailEnd
		if truncated && actualStart > rangeStart {
			prevCursor = actualStart - 1
			remainingTok = tokens.Estimate(strings.Join(lines[rangeStart-1:actualStart-1], "\n"))
		}
	} else {
		actualStart = rangeStart
		if opts.Cursor > actualStart && opts.Cursor <= rangeEnd {
			actualStart = opts.Cursor
		}
		actualEnd = actualStart - 1

		for ln := actualStart; ln <= rangeEnd; ln++ {
			line := lines[ln-1]
			lt := tokens.Estimate(line) + 1
			if len(picked) > 0 && tokAcc+lt > opts.MaxTokens {
				truncated = true
				break
			}
			if len(picked) == 0 && lt > opts.MaxTokens {
				// Single giant line (e.g. minified JSON): safely truncate runes to honor budget
				maxChars := opts.MaxTokens * 2
				if maxChars < 200 {
					maxChars = 200
				}
				line = tokens.TruncateRunes(line, maxChars)
				lt = tokens.Estimate(line)
				picked = append(picked, line)
				tokAcc += lt
				actualEnd = ln
				if ln < rangeEnd {
					truncated = true
				}
				break
			}
			picked = append(picked, line)
			tokAcc += lt
			actualEnd = ln
		}
		if truncated && actualEnd < rangeEnd {
			nextCursor = actualEnd + 1
			remainingTok = tokens.Estimate(strings.Join(lines[actualEnd:rangeEnd], "\n"))
		}
	}

	content := strings.Join(picked, "\n")
	tokReturned := tokens.Estimate(content)
	if secHash == "" {
		h := sha256.Sum256([]byte(content))
		secHash = hex.EncodeToString(h[:8])
	}

	saved := docTotalTok - tokReturned
	if saved < 0 {
		saved = 0
	}

	return &ReadResult{
		RelPath:         relPath,
		Rev:             docRev,
		Slug:            matchedSlug,
		Heading:         heading,
		Tail:            opts.Tail,
		AroundLine:      opts.AroundLine,
		StartLine:       actualStart,
		EndLine:         actualEnd,
		RangeStartLine:  rangeStart,
		RangeEndLine:    rangeEnd,
		SectionHash:     secHash,
		TokensReturned:  tokReturned,
		DocTotalTokens:  docTotalTok,
		TokensRemaining: remainingTok,
		TokensSaved:     saved,
		Truncated:       truncated,
		NextCursor:      nextCursor,
		PrevCursor:      prevCursor,
		Content:         content,
	}, nil
}

// Links inspects outgoing links, incoming backlinks, duplicates, and optional 2-hop neighbors.
// limit caps each list (outgoing, backlinks, 2-hop) when > 0 to preserve agent token budget.
func (s *Store) Links(docRef string, hops int, includeArchive bool, limit int) (*LinksReport, error) {
	if hops <= 0 {
		hops = 1
	}
	if limit < 0 {
		limit = 0
	}
	docID, _, err := s.ResolveDoc(docRef)
	if err != nil {
		return nil, err
	}

	var rep LinksReport
	var contentHash string
	if err := s.DB.QueryRow(`SELECT rel_path, rev, est_tokens, tier, content_hash FROM documents WHERE id = ?`, docID).Scan(
		&rep.RelPath, &rep.Rev, &rep.EstTokens, &rep.Tier, &contentHash,
	); err != nil {
		return nil, err
	}

	// Outgoing explicit links
	orows, err := s.DB.Query(`
		SELECT l.raw_target, l.target_anchor, l.kind, l.resolved,
		       COALESCE(d.rel_path, ''), COALESCE(d.est_tokens, 0), COALESCE(d.tier, ''),
		       COALESCE((SELECT s.slug FROM sections s WHERE s.doc_id = l.src_doc_id AND s.ord = l.src_section_ord LIMIT 1), '')
		FROM links l
		LEFT JOIN documents d ON d.id = l.dst_doc_id
		WHERE l.src_doc_id = ? AND l.kind != 'mention'
		ORDER BY l.resolved DESC, d.rel_path ASC, l.raw_target ASC`, docID)
	if err == nil {
		seenOut := map[string]bool{}
		for orows.Next() {
			var rawTgt, anch, kind, dstPath, dstTier, srcSlug string
			var resolved, dstTok int
			if err := orows.Scan(&rawTgt, &anch, &kind, &resolved, &dstPath, &dstTok, &dstTier, &srcSlug); err != nil {
				continue
			}
			if resolved == 1 {
				key := dstPath + "#" + anch
				if seenOut[key] {
					continue
				}
				seenOut[key] = true
				rep.Outgoing = append(rep.Outgoing, LinkRef{
					RelPath:     dstPath,
					SectionSlug: srcSlug,
					Kind:        kind,
					Anchor:      anch,
					EstTokens:   dstTok,
					Tier:        dstTier,
					Resolved:    true,
				})
			} else {
				rep.Unresolved = append(rep.Unresolved, LinkRef{
					RelPath:     rawTgt,
					SectionSlug: srcSlug,
					Kind:        kind,
					Anchor:      anch,
					Resolved:    false,
				})
			}
		}
		orows.Close()
	}

	rep.TotalOutgoing = len(rep.Outgoing)
	if limit > 0 && len(rep.Outgoing) > limit {
		rep.Outgoing = rep.Outgoing[:limit]
	}
	if limit > 0 && len(rep.Unresolved) > limit {
		rep.Unresolved = rep.Unresolved[:limit]
	}

	allBacklinks := s.loadBacklinks(docID, 200, includeArchive)
	rep.TotalBacklinks = len(allBacklinks)
	if limit > 0 && len(allBacklinks) > limit {
		rep.Backlinks = allBacklinks[:limit]
	} else {
		rep.Backlinks = allBacklinks
	}
	rep.Duplicates = s.loadDuplicatePaths(docID, contentHash)

	// Implicit MENTIONS (unlinked docs connected by unambiguous title/alias)
	mentionCap := limit
	if mentionCap <= 0 || mentionCap > 10 {
		mentionCap = 10
	}
	rep.MentionsOut = s.loadMentionsOut(docID, mentionCap)
	rep.MentionedBy = s.loadMentionedBy(docID, mentionCap)

	if hops >= 2 {
		// 2-hop active neighbors (excluding self and 1-hop)
		rows, err := s.DB.Query(`
			WITH hop1(id) AS (
				SELECT dst_doc_id FROM links WHERE src_doc_id = ? AND resolved = 1
				UNION
				SELECT src_doc_id FROM links WHERE dst_doc_id = ? AND resolved = 1
			),
			hop2(id) AS (
				SELECT l.dst_doc_id FROM links l JOIN hop1 h ON l.src_doc_id = h.id WHERE l.resolved = 1
				UNION
				SELECT l.src_doc_id FROM links l JOIN hop1 h ON l.dst_doc_id = h.id WHERE l.resolved = 1
			)
			SELECT d.rel_path, d.est_tokens, d.tier
			FROM hop2 h2
			JOIN documents d ON d.id = h2.id
			WHERE h2.id != ? AND h2.id NOT IN (SELECT id FROM hop1)
			  AND d.tier = 'active' AND d.canonical_doc_id IS NULL
			ORDER BY d.mtime_ns DESC
			LIMIT 20`, docID, docID, docID)
		if err == nil {
			for rows.Next() {
				var lr LinkRef
				if err := rows.Scan(&lr.RelPath, &lr.EstTokens, &lr.Tier); err == nil {
					lr.Kind = "2-hop"
					lr.Resolved = true
					rep.TwoHopNeighbors = append(rep.TwoHopNeighbors, lr)
				}
			}
			rows.Close()
		}
	}

	return &rep, nil
}

// Changes returns revision-log deltas (when sinceRev > 0) or recently modified files by hours.
func (s *Store) Changes(sinceRev int64, sinceHours int, limit int, includeArchive bool) (*ChangesReport, error) {
	if limit <= 0 {
		limit = 30
	}
	curRev := s.CurrentRev()
	rep := &ChangesReport{CurrentRev: curRev}

	if sinceRev > 0 {
		rep.Mode = "revision"
		rep.SinceLabel = fmt.Sprintf("rev %d", sinceRev)
		rows, err := s.DB.Query(`
			SELECT ts_unix, rel_path, action, est_tokens, delta_tokens, changed_headings
			FROM revisions
			WHERE rev > ?
			ORDER BY rev DESC, id DESC`, sinceRev)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		byPath := map[string]*ChangeEntry{}
		var order []string
		for rows.Next() {
			var ts int64
			var rp, action, chJSON string
			var estTok, deltaTok int
			if err := rows.Scan(&ts, &rp, &action, &estTok, &deltaTok, &chJSON); err != nil {
				continue
			}
			var headings []string
			_ = json.Unmarshal([]byte(chJSON), &headings)
			if existing, ok := byPath[rp]; ok {
				existing.DeltaTokens += deltaTok
				existing.ChangedHeadings = dedupStrings(append(existing.ChangedHeadings, headings...))
			} else {
				order = append(order, rp)
				byPath[rp] = &ChangeEntry{
					RelPath:         rp,
					Action:          action,
					EstTokens:       estTok,
					DeltaTokens:     deltaTok,
					Modified:        time.Unix(ts, 0).Format("2006-01-02 15:04"),
					ChangedHeadings: headings,
				}
			}
		}
		for _, rp := range order {
			if len(rep.Items) >= limit {
				break
			}
			rep.Items = append(rep.Items, *byPath[rp])
		}
		rep.Count = len(rep.Items)
		return rep, nil
	}

	if sinceHours <= 0 {
		sinceHours = 24
	}
	rep.Mode = "mtime"
	rep.SinceLabel = fmt.Sprintf("last %dh", sinceHours)
	cutoff := time.Now().Add(-time.Duration(sinceHours) * time.Hour).UnixNano()

	tierClause := `AND d.tier = 'active' AND d.canonical_doc_id IS NULL`
	if includeArchive {
		tierClause = ``
	}
	rows, err := s.DB.Query(`
		SELECT d.id, d.rel_path, d.est_tokens, d.mtime_ns, d.tier
		FROM documents d
		WHERE d.mtime_ns >= ? `+tierClause+`
		ORDER BY d.mtime_ns DESC
		LIMIT ?`, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type recentRow struct {
		did   int64
		rp    string
		tok   int
		mtime int64
		tier  string
	}
	var recentRows []recentRow
	for rows.Next() {
		var r recentRow
		if err := rows.Scan(&r.did, &r.rp, &r.tok, &r.mtime, &r.tier); err != nil {
			continue
		}
		recentRows = append(recentRows, r)
	}
	rows.Close()

	cutoffUnix := time.Now().Add(-time.Duration(sinceHours) * time.Hour).Unix()
	gitCache := map[string]string{}

	for _, r := range recentRows {
		spans := s.sectionSpansForDoc(r.did)
		totalSec := len(spans)
		latestSlug := ""
		if totalSec > 0 {
			latestSlug = spans[totalSec-1].slug
		}

		// 1) Prefer recorded watcher/sync revision section diffs in this window
		headings, src := s.recentRevisionHeadings(r.rp, cutoffUnix), "revision"
		// 2) Fall back to git diff / last commit hunk-to-section mapping if inside a git repo
		if len(headings) == 0 {
			headings = detectGitChangedSections(s.RootDir, r.rp, spans, gitCache)
			if len(headings) > 0 {
				src = "git"
			}
		}
		// 3) Fall back to head + tail headings so chronological logs expose their latest sections
		if len(headings) == 0 {
			headings = summarizeHeadAndTailHeadings(spans)
			src = "headings"
		}

		rep.Items = append(rep.Items, ChangeEntry{
			RelPath:         r.rp,
			Action:          "recent",
			EstTokens:       r.tok,
			Modified:        time.Unix(0, r.mtime).Format("2006-01-02 15:04"),
			Tier:            r.tier,
			TotalSections:   totalSec,
			LatestSlug:      latestSlug,
			ChangeSource:    src,
			ChangedHeadings: headings,
		})
	}
	rep.Count = len(rep.Items)
	return rep, nil
}

func (s *Store) sectionSpansForDoc(docID int64) []sectionSpan {
	rows, err := s.DB.Query(`SELECT slug, heading, start_line, body_end_line, end_line FROM sections WHERE doc_id = ? ORDER BY ord ASC`, docID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []sectionSpan
	for rows.Next() {
		var sp sectionSpan
		if err := rows.Scan(&sp.slug, &sp.heading, &sp.startLine, &sp.bodyEndLine, &sp.endLine); err == nil {
			out = append(out, sp)
		}
	}
	return out
}

func (s *Store) recentRevisionHeadings(relPath string, sinceUnix int64) []string {
	rows, err := s.DB.Query(`SELECT changed_headings FROM revisions WHERE rel_path = ? AND ts_unix >= ? ORDER BY id DESC LIMIT 10`, relPath, sinceUnix)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var merged []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err == nil {
			var arr []string
			if json.Unmarshal([]byte(raw), &arr) == nil {
				merged = append(merged, arr...)
			}
		}
	}
	merged = dedupStrings(merged)
	if len(merged) > 6 {
		merged = merged[:6]
	}
	return merged
}

func summarizeHeadAndTailHeadings(spans []sectionSpan) []string {
	var named []string
	for _, sp := range spans {
		if sp.heading != "" && sp.heading != "(intro)" && sp.heading != "(empty)" {
			named = append(named, sp.heading)
		}
	}
	if len(named) <= 4 {
		return named
	}
	// Show first heading + ellipsis + last 3 (newest) headings so chronological logs highlight latest entries
	out := make([]string, 0, 5)
	out = append(out, named[0], "...")
	out = append(out, named[len(named)-3:]...)
	return out
}

func (s *Store) loadBacklinks(docID int64, limit int, includeArchive bool) []LinkRef {
	tierCond := `AND d.tier = 'active'`
	if includeArchive {
		tierCond = ``
	}
	rows, err := s.DB.Query(`
		SELECT d.rel_path, COALESCE(s.slug, ''), COALESCE(s.heading, ''), l.kind, l.target_anchor, d.est_tokens, d.tier
		FROM links l
		JOIN documents d ON d.id = l.src_doc_id
		LEFT JOIN sections s ON s.doc_id = l.src_doc_id AND s.ord = l.src_section_ord
		WHERE l.dst_doc_id = ? AND l.resolved = 1 AND l.kind != 'mention' AND d.canonical_doc_id IS NULL `+tierCond+`
		ORDER BY (d.tier='active') DESC, d.mtime_ns DESC
		LIMIT ?`, docID, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []LinkRef
	seen := map[string]bool{}
	for rows.Next() {
		var lr LinkRef
		if err := rows.Scan(&lr.RelPath, &lr.SectionSlug, &lr.Heading, &lr.Kind, &lr.Anchor, &lr.EstTokens, &lr.Tier); err == nil {
			key := lr.RelPath + "#" + lr.SectionSlug
			if seen[key] {
				continue
			}
			seen[key] = true
			lr.Resolved = true
			out = append(out, lr)
		}
	}
	return out
}

func (s *Store) loadMentionsOut(docID int64, limit int) []LinkRef {
	rows, err := s.DB.Query(`
		SELECT d.rel_path, l.raw_target, d.est_tokens, d.tier
		FROM links l
		JOIN documents d ON d.id = l.dst_doc_id
		WHERE l.src_doc_id = ? AND l.kind = 'mention' AND d.tier = 'active' AND d.canonical_doc_id IS NULL
		ORDER BY d.mtime_ns DESC
		LIMIT ?`, docID, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []LinkRef
	for rows.Next() {
		var lr LinkRef
		if err := rows.Scan(&lr.RelPath, &lr.Heading, &lr.EstTokens, &lr.Tier); err == nil {
			lr.Kind = "mention"
			lr.Resolved = true
			out = append(out, lr)
		}
	}
	return out
}

func (s *Store) loadMentionedBy(docID int64, limit int) []LinkRef {
	rows, err := s.DB.Query(`
		SELECT d.rel_path, COALESCE(s.slug, ''), l.raw_target, d.est_tokens, d.tier
		FROM links l
		JOIN documents d ON d.id = l.src_doc_id
		LEFT JOIN sections s ON s.doc_id = l.src_doc_id AND s.ord = l.src_section_ord
		WHERE l.dst_doc_id = ? AND l.kind = 'mention' AND d.tier = 'active' AND d.canonical_doc_id IS NULL
		ORDER BY d.mtime_ns DESC
		LIMIT ?`, docID, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []LinkRef
	for rows.Next() {
		var lr LinkRef
		if err := rows.Scan(&lr.RelPath, &lr.SectionSlug, &lr.Heading, &lr.EstTokens, &lr.Tier); err == nil {
			lr.Kind = "mention"
			lr.Resolved = true
			out = append(out, lr)
		}
	}
	return out
}

func (s *Store) loadDuplicatePaths(docID int64, contentHash string) []string {
	rows, err := s.DB.Query(`SELECT rel_path FROM documents WHERE content_hash = ? AND id != ? ORDER BY rel_path`, contentHash, docID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var rp string
		if err := rows.Scan(&rp); err == nil {
			out = append(out, rp)
		}
	}
	return out
}

func applyInlineQueryOperators(opts SearchOptions) SearchOptions {
	if strings.TrimSpace(opts.Query) == "" {
		return opts
	}
	whereCopy := make(map[string]string, len(opts.Where))
	for k, v := range opts.Where {
		whereCopy[k] = v
	}
	opts.Where = whereCopy

	var rest []string
	for _, field := range strings.Fields(opts.Query) {
		k, v, hasColon := strings.Cut(field, ":")
		if !hasColon || k == "" || v == "" {
			rest = append(rest, field)
			continue
		}
		kl := strings.ToLower(k)
		consumed := true
		switch kl {
		case "mod", "updated", "date":
			switch {
			case strings.HasPrefix(v, ">="):
				opts.AfterDate = strings.TrimPrefix(v, ">=")
			case strings.HasPrefix(v, ">"):
				opts.AfterDate = shiftDay(strings.TrimPrefix(v, ">"), 1)
			case strings.HasPrefix(v, "<="):
				opts.BeforeDate = strings.TrimPrefix(v, "<=")
			case strings.HasPrefix(v, "<"):
				opts.BeforeDate = shiftDay(strings.TrimPrefix(v, "<"), -1)
			default:
				if _, err := time.Parse("2006-01-02", v); err == nil {
					opts.AfterDate = v
					opts.BeforeDate = v
				} else {
					consumed = false
				}
			}
		case "after", "since":
			opts.AfterDate = strings.TrimLeft(v, ">=")
		case "before", "until":
			opts.BeforeDate = strings.TrimLeft(v, "<=")
		case "status", "type", "owner", "kind":
			if _, exists := opts.Where[kl]; !exists {
				opts.Where[kl] = v
			}
		case "tag":
			if opts.Tag == "" {
				opts.Tag = v
			}
		case "dir", "path":
			if opts.DirPrefix == "" {
				opts.DirPrefix = v
			}
		case "sort":
			opts.Sort = v
		default:
			consumed = false
		}
		if !consumed {
			rest = append(rest, field)
		}
	}
	opts.Query = strings.Join(rest, " ")
	return opts
}

func shiftDay(dateStr string, deltaDays int) string {
	t, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return dateStr
	}
	return t.AddDate(0, 0, deltaDays).Format("2006-01-02")
}

func parseDateBound(dateStr string, endOfDay bool) (time.Time, error) {
	t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(dateStr), time.Local)
	if err != nil {
		return time.Time{}, err
	}
	if endOfDay {
		return t.Add(24*time.Hour - time.Nanosecond), nil
	}
	return t, nil
}

func findBestMatchLine(body string, startLine int, qTokens []string) int {
	if body == "" || len(qTokens) == 0 {
		return startLine
	}
	lines := strings.Split(body, "\n")
	lowerTokens := make([]string, len(qTokens))
	for i, t := range qTokens {
		lowerTokens[i] = strings.ToLower(t)
	}
	bestIdx := -1
	bestScore := 0
	for i, line := range lines {
		low := strings.ToLower(line)
		score := 0
		for _, tok := range lowerTokens {
			if strings.Contains(low, tok) {
				score += 2
			}
		}
		if score == 0 {
			continue
		}
		// Prefer body lines slightly over repeating the heading line on giant sections
		if i > 0 {
			score++
		}
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return startLine
	}
	return startLine + bestIdx
}

func extractQueryTokens(q string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tok := cur.String()
			if utf8.RuneCountInString(tok) >= 2 || tokens.ContainsCJK(tok) {
				out = append(out, tok)
			}
			cur.Reset()
		}
	}
	for _, r := range q {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return dedupStrings(out)
}

func buildWordFTSQuery(toks []string) string {
	var parts []string
	for _, t := range toks {
		esc := strings.ReplaceAll(t, `"`, ``)
		if esc == "" {
			continue
		}
		parts = append(parts, `"`+esc+`"*`)
	}
	return strings.Join(parts, " ")
}

func buildTrigramFTSQuery(toks []string) string {
	var parts []string
	for _, t := range toks {
		esc := strings.ReplaceAll(t, `"`, ``)
		if utf8.RuneCountInString(esc) >= 3 {
			parts = append(parts, `"`+esc+`"`)
		}
	}
	return strings.Join(parts, " ")
}

func collectShortCJKTokens(toks []string) []string {
	var out []string
	for _, t := range toks {
		if tokens.ContainsCJK(t) && utf8.RuneCountInString(t) <= 2 {
			out = append(out, t)
		}
	}
	return out
}

func makeSnippet(body string, qTokens []string, maxRunes int) string {
	// Skip the leading ATX heading line so snippet shows body prose rather than repeating H:
	lines := strings.Split(body, "\n")
	if len(lines) > 1 && strings.HasPrefix(strings.TrimSpace(lines[0]), "#") {
		rest := strings.TrimSpace(strings.Join(lines[1:], "\n"))
		if rest != "" {
			body = rest
		}
	}
	flat := strings.Join(strings.Fields(body), " ")
	if flat == "" {
		return ""
	}
	lowerFlat := strings.ToLower(flat)
	bestBytePos := -1
	for _, t := range qTokens {
		if idx := strings.Index(lowerFlat, strings.ToLower(t)); idx >= 0 {
			if bestBytePos == -1 || idx < bestBytePos {
				bestBytePos = idx
			}
		}
	}
	if bestBytePos <= 0 {
		return tokens.TruncateRunes(flat, maxRunes)
	}
	// Walk back ~35 runes for context around the first match
	prefixRunes := []rune(flat[:bestBytePos])
	startRune := len(prefixRunes) - 35
	prefix := ""
	if startRune > 0 {
		prefix = "..."
	} else {
		startRune = 0
	}
	allRunes := []rune(flat)
	slice := string(allRunes[startRune:])
	return prefix + tokens.TruncateRunes(slice, maxRunes)
}

func dedupStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func round1(f float64) float64 {
	return math.Round(f*10) / 10
}

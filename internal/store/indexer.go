package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/itconnect-ai/briefmap/internal/config"
	"github.com/itconnect-ai/briefmap/internal/parser"
)

const MaxTextFileBytes = 4 * 1024 * 1024 // 4 MB safety cap per text file

var defaultSupportedExts = map[string]bool{
	".md":       true,
	".markdown": true,
	".mdx":      true,
	".txt":      true,
	".json":     true,
	".jsonl":    true,
	".yaml":     true,
	".yml":      true,
	".toml":     true,
	".csv":      true,
	".tsv":      true,
}

var defaultSkipDirs = map[string]bool{
	".git":            true,
	".svn":            true,
	".hg":             true,
	".obsidian":       true,
	".trash":          true,
	".briefmap":        true,
	".smtcmp_json_db": true,
	".serena":         true,
	".codex":          true,
	".codex-snapshots": true,
	".claude":         true,
	".firebase":       true,
	".setup":          true,
	".venv":           true,
	"venv":            true,
	"__pycache__":     true,
	"node_modules":    true,
	"vendor":          true,
	".next":           true,
	".cache":          true,
	".idea":           true,
	".vscode":         true,
	"target":          true,
}

var archivePathKeywords = []string{
	"backup", "backups", "_backup",
	"archive", "archives", "_archive",
	"보관", "_보관", "보관함",
	"이관", "종료과정",
	"deprecated", "obsolete",
	".work-temp",
}

var archiveStatuses = map[string]bool{
	"archived":   true,
	"archive":    true,
	"deprecated": true,
	"obsolete":   true,
	"superseded": true,
	"deleted":    true,
	"보관":         true,
	"폐기":         true,
	"종료":         true,
}

// IsSkippedDir reports whether a directory basename should be excluded from indexing and watching.
func IsSkippedDir(name string) bool {
	return defaultSkipDirs[strings.ToLower(name)]
}

// IsSupportedExt reports whether a file extension is indexed by briefmap.
func IsSupportedExt(ext string) bool {
	return defaultSupportedExts[strings.ToLower(ext)]
}

func (s *Store) isSkippedDir(name string) bool {
	low := strings.ToLower(name)
	if defaultSkipDirs[low] {
		return true
	}
	if s != nil && s.Config != nil {
		for _, d := range s.Config.IgnoreDirs {
			if strings.ToLower(strings.TrimSpace(d)) == low {
				return true
			}
		}
	}
	return false
}

func (s *Store) isSupportedExt(ext string) bool {
	low := strings.ToLower(ext)
	if defaultSupportedExts[low] {
		return true
	}
	if s != nil && s.Config != nil {
		for _, e := range s.Config.ExtraExts {
			if e == low {
				return true
			}
		}
	}
	return false
}

// ShouldSkipDir exposes workspace-configured dir skipping for watchers.
func (s *Store) ShouldSkipDir(name string) bool { return s.isSkippedDir(name) }

// ShouldIndexExt exposes workspace-configured extension matching for watchers.
func (s *Store) ShouldIndexExt(ext string) bool { return s.isSupportedExt(ext) }

// SyncStats reports what happened during an index/sync run.
type SyncStats struct {
	Rev        int64         `json:"rev"`
	Scanned    int           `json:"scanned"`
	Added      int           `json:"added"`
	Modified   int           `json:"modified"`
	Touched    int           `json:"touched"`
	Deleted    int           `json:"deleted"`
	Unchanged  int           `json:"unchanged"`
	Skipped    int           `json:"skipped"`
	DurationMs int64         `json:"duration_ms"`
	Duration   time.Duration `json:"-"`
}

type existingDoc struct {
	id          int64
	relPath     string
	sizeBytes   int64
	mtimeNS     int64
	contentHash string
	estTokens   int
}

type diskFile struct {
	relPath   string
	absPath   string
	sizeBytes int64
	mtimeNS   int64
}

type parseJobResult struct {
	file   diskFile
	parsed *parser.ParsedDoc
	err    error
}

// Sync incrementally synchronizes the workspace directory into SQLite.
// If force is true, every supported file is re-parsed regardless of mtime/size.
func (s *Store) Sync(force bool) (*SyncStats, error) {
	start := time.Now()
	stats := &SyncStats{}

	existing, err := s.loadExistingDocs()
	if err != nil {
		return nil, err
	}

	// 1. Walk directory and classify changes via fast (size, mtime) comparison
	seenOnDisk := make(map[string]struct{}, len(existing))
	var toParse []diskFile

	err = filepath.WalkDir(s.RootDir, func(absPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil // Skip unreadable entries gracefully
		}
		name := d.Name()
		if d.IsDir() {
			if absPath == s.RootDir {
				return nil
			}
			if s.isSkippedDir(name) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if strings.EqualFold(name, config.FileName) {
			stats.Skipped++
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if !s.isSupportedExt(ext) {
			stats.Skipped++
			return nil
		}
		info, err := d.Info()
		if err != nil {
			stats.Skipped++
			return nil
		}
		if info.Size() > s.Config.MaxFileBytes() {
			stats.Skipped++
			return nil
		}

		relOS, err := filepath.Rel(s.RootDir, absPath)
		if err != nil {
			return nil
		}
		relPath := filepath.ToSlash(relOS)
		seenOnDisk[relPath] = struct{}{}
		stats.Scanned++

		mtimeNS := info.ModTime().UnixNano()
		if !force {
			if ex, ok := existing[relPath]; ok && ex.sizeBytes == info.Size() && ex.mtimeNS == mtimeNS {
				stats.Unchanged++
				return nil
			}
		}

		toParse = append(toParse, diskFile{
			relPath:   relPath,
			absPath:   absPath,
			sizeBytes: info.Size(),
			mtimeNS:   mtimeNS,
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk workspace: %w", err)
	}

	var deleted []existingDoc
	for relPath, ex := range existing {
		if _, ok := seenOnDisk[relPath]; !ok {
			deleted = append(deleted, ex)
		}
	}

	curRev := s.CurrentRev()
	if len(toParse) == 0 && len(deleted) == 0 {
		stats.Rev = curRev
		stats.Duration = time.Since(start)
		stats.DurationMs = stats.Duration.Milliseconds()
		return stats, nil
	}

	// 2. Parse new/changed files concurrently
	results := parseConcurrently(toParse)

	// 3. Apply all mutations inside a single transaction
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	newRev := curRev + 1
	isInitialIndex := curRev == 0
	nowUnix := time.Now().Unix()

	needGraphRebuild := false
	var changedDocIDs []int64

	if force {
		// Full force rebuild: clearing FTS tables in bulk avoids per-document FTS deletes
		if _, err := tx.Exec(`DELETE FROM fts_word`); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`DELETE FROM fts_trigram`); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`DELETE FROM documents`); err != nil {
			return nil, err
		}
		existing = map[string]existingDoc{}
		deleted = nil
	}

	// Deletions
	for _, ex := range deleted {
		if err := deleteDocData(tx, ex.id); err != nil {
			return nil, err
		}
		if !isInitialIndex {
			if _, err := tx.Exec(
				`INSERT INTO revisions(rev, ts_unix, rel_path, action, est_tokens, delta_tokens, changed_headings) VALUES(?, ?, ?, 'deleted', 0, ?, '[]')`,
				newRev, nowUnix, ex.relPath, -ex.estTokens,
			); err != nil {
				return nil, err
			}
		}
		stats.Deleted++
		needGraphRebuild = true
	}

	// Upserts
	for _, r := range results {
		if r.err != nil || r.parsed == nil {
			stats.Skipped++
			continue
		}
		ex, existed := existing[r.file.relPath]
		if existed && !force && ex.contentHash == r.parsed.ContentHash {
			// File mtime changed without actual content modification
			if _, err := tx.Exec(`UPDATE documents SET mtime_ns = ?, size_bytes = ? WHERE id = ?`,
				r.file.mtimeNS, r.file.sizeBytes, ex.id); err != nil {
				return nil, err
			}
			stats.Touched++
			continue
		}

		var prevHeadings map[string]string
		if existed && !isInitialIndex {
			prevHeadings, _ = loadSectionHashes(tx, ex.id)
		}

		docID, err := s.upsertParsedDoc(tx, r.file, r.parsed, newRev)
		if err != nil {
			return nil, fmt.Errorf("upsert %s: %w", r.file.relPath, err)
		}
		changedDocIDs = append(changedDocIDs, docID)

		if existed {
			stats.Modified++
			if !isInitialIndex {
				diff := diffSectionHeadings(prevHeadings, r.parsed.Sections)
				diffJSON, _ := json.Marshal(diff)
				if _, err := tx.Exec(
					`INSERT INTO revisions(rev, ts_unix, rel_path, action, est_tokens, delta_tokens, changed_headings) VALUES(?, ?, ?, 'modified', ?, ?, ?)`,
					newRev, nowUnix, r.file.relPath, r.parsed.EstTokens, r.parsed.EstTokens-ex.estTokens, string(diffJSON),
				); err != nil {
					return nil, err
				}
			}
		} else {
			stats.Added++
			if !isInitialIndex {
				var topH []string
				for _, sec := range r.parsed.Sections {
					if sec.Level > 0 && len(topH) < 5 {
						topH = append(topH, "+"+sec.Heading)
					}
				}
				diffJSON, _ := json.Marshal(topH)
				if _, err := tx.Exec(
					`INSERT INTO revisions(rev, ts_unix, rel_path, action, est_tokens, delta_tokens, changed_headings) VALUES(?, ?, ?, 'added', ?, ?, ?)`,
					newRev, nowUnix, r.file.relPath, r.parsed.EstTokens, r.parsed.EstTokens, string(diffJSON),
				); err != nil {
					return nil, err
				}
			}
		}
		needGraphRebuild = true
	}

	if needGraphRebuild {
		if err := resolveDuplicatesTx(tx); err != nil {
			return nil, fmt.Errorf("resolve duplicates: %w", err)
		}
		if err := resolveLinksTx(tx); err != nil {
			return nil, fmt.Errorf("resolve links: %w", err)
		}
		if s.Config == nil || s.Config.MentionsEnabled() {
			var scope []int64
			if !isInitialIndex && !force && stats.Added == 0 && stats.Deleted == 0 && len(changedDocIDs) > 0 && len(changedDocIDs) <= 20 {
				scope = changedDocIDs
			}
			if err := resolveMentionsTx(tx, scope); err != nil {
				return nil, fmt.Errorf("resolve mentions: %w", err)
			}
		}
		if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES('current_rev', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, strconv.FormatInt(newRev, 10)); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES('last_indexed_at', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, strconv.FormatInt(nowUnix, 10)); err != nil {
			return nil, err
		}
		stats.Rev = newRev
	} else {
		stats.Rev = curRev
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit sync tx: %w", err)
	}

	stats.Duration = time.Since(start)
	stats.DurationMs = stats.Duration.Milliseconds()
	return stats, nil
}

func parseConcurrently(files []diskFile) []parseJobResult {
	results := make([]parseJobResult, len(files))
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers > len(files) {
		workers = len(files)
	}
	if workers < 1 {
		workers = 1
	}

	jobs := make(chan int, len(files))
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				f := files[idx]
				raw, err := os.ReadFile(f.absPath)
				if err != nil {
					results[idx] = parseJobResult{file: f, err: err}
					continue
				}
				results[idx] = parseJobResult{
					file:   f,
					parsed: parser.Parse(f.relPath, raw),
				}
			}
		}()
	}
	for i := range files {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return results
}

func (s *Store) loadExistingDocs() (map[string]existingDoc, error) {
	rows, err := s.DB.Query(`SELECT id, rel_path, size_bytes, mtime_ns, content_hash, est_tokens FROM documents`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]existingDoc)
	for rows.Next() {
		var d existingDoc
		if err := rows.Scan(&d.id, &d.relPath, &d.sizeBytes, &d.mtimeNS, &d.contentHash, &d.estTokens); err != nil {
			return nil, err
		}
		out[d.relPath] = d
	}
	return out, rows.Err()
}

func deleteDocData(tx *sql.Tx, docID int64) error {
	if _, err := tx.Exec(`DELETE FROM fts_word WHERE rowid IN (SELECT id FROM sections WHERE doc_id = ?)`, docID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM fts_trigram WHERE rowid IN (SELECT id FROM sections WHERE doc_id = ?)`, docID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM documents WHERE id = ?`, docID); err != nil {
		return err
	}
	return nil
}

func loadSectionHashes(tx *sql.Tx, docID int64) (map[string]string, error) {
	rows, err := tx.Query(`SELECT heading, section_hash FROM sections WHERE doc_id = ?`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var h, sh string
		if err := rows.Scan(&h, &sh); err == nil {
			m[h] = sh
		}
	}
	return m, nil
}

func diffSectionHeadings(prev map[string]string, next []parser.Section) []string {
	var diff []string
	nextMap := map[string]string{}
	for _, s := range next {
		nextMap[s.Heading] = s.SectionHash
		if oldHash, ok := prev[s.Heading]; !ok {
			diff = append(diff, "+"+s.Heading)
		} else if oldHash != s.SectionHash {
			diff = append(diff, "~"+s.Heading)
		}
	}
	for h := range prev {
		if _, ok := nextMap[h]; !ok {
			diff = append(diff, "-"+h)
		}
	}
	sort.Strings(diff)
	if len(diff) > 12 {
		diff = diff[:12]
	}
	return diff
}

func (s *Store) classifyTier(relPath string, meta []parser.MetaKV) string {
	lowerPath := strings.ToLower(relPath)
	segments := strings.Split(lowerPath, "/")
	for _, seg := range segments {
		for _, kw := range archivePathKeywords {
			if strings.Contains(seg, kw) {
				return "archive"
			}
		}
		if s != nil && s.Config != nil {
			for _, kw := range s.Config.ArchiveDirs {
				kw = strings.ToLower(strings.TrimSpace(kw))
				if kw != "" && strings.Contains(seg, kw) {
					return "archive"
				}
			}
		}
	}
	for _, kv := range meta {
		if kv.Key == "status" {
			v := strings.ToLower(strings.TrimSpace(kv.Value))
			if archiveStatuses[v] {
				return "archive"
			}
			if s != nil && s.Config != nil {
				for _, as := range s.Config.ArchiveStatuses {
					if strings.ToLower(strings.TrimSpace(as)) == v {
						return "archive"
					}
				}
			}
		}
	}
	return "active"
}

func (s *Store) upsertParsedDoc(tx *sql.Tx, file diskFile, doc *parser.ParsedDoc, rev int64) (int64, error) {
	dirPath := path.Dir(file.relPath)
	if dirPath == "." {
		dirPath = ""
	}
	base := path.Base(file.relPath)
	stem := strings.ToLower(strings.TrimSuffix(base, path.Ext(base)))
	tier := s.classifyTier(file.relPath, doc.Meta)
	aliasesJSON, _ := json.Marshal(doc.Aliases)

	var existingID int64
	err := tx.QueryRow(`SELECT id FROM documents WHERE rel_path = ?`, file.relPath).Scan(&existingID)
	if err == nil {
		// Clean dependent child tables & FTS entries via indexed B-tree rowid before re-inserting
		if _, err := tx.Exec(`DELETE FROM fts_word WHERE rowid IN (SELECT id FROM sections WHERE doc_id = ?)`, existingID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`DELETE FROM fts_trigram WHERE rowid IN (SELECT id FROM sections WHERE doc_id = ?)`, existingID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`DELETE FROM doc_meta WHERE doc_id = ?`, existingID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`DELETE FROM sections WHERE doc_id = ?`, existingID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`DELETE FROM links WHERE src_doc_id = ?`, existingID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`DELETE FROM tags WHERE doc_id = ?`, existingID); err != nil {
			return 0, err
		}

		_, err = tx.Exec(`
			UPDATE documents
			SET dir_path=?, stem=?, ext=?, title=?, content_hash=?, size_bytes=?,
			    line_count=?, est_tokens=?, mtime_ns=?, tier=?, canonical_doc_id=NULL,
			    summary=?, frontmatter_json=?, aliases_json=?, rev=?
			WHERE id=?`,
			dirPath, stem, doc.Ext, doc.Title, doc.ContentHash, file.sizeBytes,
			doc.LineCount, doc.EstTokens, file.mtimeNS, tier,
			doc.Summary, doc.FrontmatterJSON, string(aliasesJSON), rev, existingID,
		)
		if err != nil {
			return 0, err
		}
	} else {
		res, err := tx.Exec(`
			INSERT INTO documents(
				rel_path, dir_path, stem, ext, title, content_hash, size_bytes,
				line_count, est_tokens, mtime_ns, tier, summary, frontmatter_json, aliases_json, rev
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			file.relPath, dirPath, stem, doc.Ext, doc.Title, doc.ContentHash, file.sizeBytes,
			doc.LineCount, doc.EstTokens, file.mtimeNS, tier, doc.Summary, doc.FrontmatterJSON, string(aliasesJSON), rev,
		)
		if err != nil {
			return 0, err
		}
		existingID, err = res.LastInsertId()
		if err != nil {
			return 0, err
		}
	}

	// Insert frontmatter facets
	for _, kv := range doc.Meta {
		if _, err := tx.Exec(`INSERT INTO doc_meta(doc_id, key, value) VALUES(?, ?, ?)`, existingID, kv.Key, kv.Value); err != nil {
			return 0, err
		}
	}

	// Insert sections + Dual FTS5 rows
	for _, sec := range doc.Sections {
		res, err := tx.Exec(`
			INSERT INTO sections(
				doc_id, ord, parent_ord, slug, heading, level,
				start_line, body_end_line, end_line, own_tokens, subtree_tokens, section_hash, latest_date, entry_count
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			existingID, sec.Ord, sec.ParentOrd, sec.Slug, sec.Heading, sec.Level,
			sec.StartLine, sec.BodyEndLine, sec.EndLine, sec.OwnTokens, sec.SubtreeTokens, sec.SectionHash, sec.LatestDate, sec.EntryCount,
		)
		if err != nil {
			return 0, err
		}
		secID, err := res.LastInsertId()
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO fts_word(rowid, section_id, doc_id, title, heading, body) VALUES(?, ?, ?, ?, ?, ?)`,
			secID, secID, existingID, doc.Title, sec.Heading, sec.OwnBody); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO fts_trigram(rowid, section_id, doc_id, title, heading, body) VALUES(?, ?, ?, ?, ?, ?)`,
			secID, secID, existingID, doc.Title, sec.Heading, sec.OwnBody); err != nil {
			return 0, err
		}
	}

	// Insert outgoing links
	for _, l := range doc.Links {
		if _, err := tx.Exec(`INSERT INTO links(src_doc_id, src_section_ord, raw_target, target_anchor, kind, context_snippet) VALUES(?, ?, ?, ?, ?, ?)`,
			existingID, l.SectionOrd, l.RawTarget, l.TargetAnchor, l.Kind, l.Context); err != nil {
			return 0, err
		}
	}

	// Insert tags
	for _, t := range doc.Tags {
		if _, err := tx.Exec(`INSERT INTO tags(doc_id, section_ord, tag) VALUES(?, ?, ?)`, existingID, t.SectionOrd, t.Name); err != nil {
			return 0, err
		}
	}

	return existingID, nil
}

type docLite struct {
	id          int64
	relPath     string
	relLower    string
	dirPath     string
	stem        string
	tier        string
	canonicalID sql.NullInt64
	mtimeNS     int64
	contentHash string
	aliases     []string
}

func resolveDuplicatesTx(tx *sql.Tx) error {
	if _, err := tx.Exec(`UPDATE documents SET canonical_doc_id = NULL`); err != nil {
		return err
	}

	rows, err := tx.Query(`
		SELECT id, rel_path, tier, mtime_ns, content_hash
		FROM documents
		WHERE content_hash IN (
			SELECT content_hash FROM documents GROUP BY content_hash HAVING COUNT(*) > 1
		)`)
	if err != nil {
		return err
	}
	groups := map[string][]docLite{}
	for rows.Next() {
		var d docLite
		if err := rows.Scan(&d.id, &d.relPath, &d.tier, &d.mtimeNS, &d.contentHash); err != nil {
			rows.Close()
			return err
		}
		groups[d.contentHash] = append(groups[d.contentHash], d)
	}
	rows.Close()

	for _, docs := range groups {
		sort.Slice(docs, func(i, j int) bool {
			// Active wins over archive
			if docs[i].tier != docs[j].tier {
				return docs[i].tier == "active"
			}
			// Shallower directory path wins
			di := strings.Count(docs[i].relPath, "/")
			dj := strings.Count(docs[j].relPath, "/")
			if di != dj {
				return di < dj
			}
			// Newer mtime wins
			if docs[i].mtimeNS != docs[j].mtimeNS {
				return docs[i].mtimeNS > docs[j].mtimeNS
			}
			return docs[i].relPath < docs[j].relPath
		})
		winnerID := docs[0].id
		for _, dup := range docs[1:] {
			if _, err := tx.Exec(`UPDATE documents SET canonical_doc_id = ? WHERE id = ?`, winnerID, dup.id); err != nil {
				return err
			}
		}
	}
	return nil
}

func resolveLinksTx(tx *sql.Tx) error {
	// Load all docs into fast lookup indexes
	rows, err := tx.Query(`SELECT id, rel_path, dir_path, stem, tier, canonical_doc_id, mtime_ns, aliases_json FROM documents`)
	if err != nil {
		return err
	}
	byID := map[int64]docLite{}
	byRelLower := map[string]docLite{}
	byStem := map[string][]docLite{}
	var allDocs []docLite

	for rows.Next() {
		var d docLite
		var aliasesRaw string
		if err := rows.Scan(&d.id, &d.relPath, &d.dirPath, &d.stem, &d.tier, &d.canonicalID, &d.mtimeNS, &aliasesRaw); err != nil {
			rows.Close()
			return err
		}
		d.relLower = strings.ToLower(d.relPath)
		_ = json.Unmarshal([]byte(aliasesRaw), &d.aliases)
		byID[d.id] = d
		byRelLower[d.relLower] = d
		byStem[d.stem] = append(byStem[d.stem], d)
		for _, al := range d.aliases {
			alKey := strings.ToLower(strings.TrimSpace(al))
			if alKey != "" && alKey != d.stem {
				byStem[alKey] = append(byStem[alKey], d)
			}
		}
		allDocs = append(allDocs, d)
	}
	rows.Close()

	// Load all explicit links (implicit mentions are handled separately by resolveMentionsTx)
	type linkRow struct {
		id        int64
		srcDocID  int64
		rawTarget string
		kind      string
	}
	lrows, err := tx.Query(`SELECT id, src_doc_id, raw_target, kind FROM links WHERE kind != 'mention'`)
	if err != nil {
		return err
	}
	var allLinks []linkRow
	for lrows.Next() {
		var lr linkRow
		if err := lrows.Scan(&lr.id, &lr.srcDocID, &lr.rawTarget, &lr.kind); err != nil {
			lrows.Close()
			return err
		}
		allLinks = append(allLinks, lr)
	}
	lrows.Close()

	stmt, err := tx.Prepare(`UPDATE links SET dst_doc_id = ?, resolved = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, lr := range allLinks {
		src := byID[lr.srcDocID]
		dstID, ok := matchTargetDoc(src, lr.rawTarget, lr.kind, byRelLower, byStem, allDocs)
		if ok {
			if _, err := stmt.Exec(dstID, 1, lr.id); err != nil {
				return err
			}
		} else {
			if _, err := stmt.Exec(nil, 0, lr.id); err != nil {
				return err
			}
		}
	}
	return nil
}

func matchTargetDoc(src docLite, rawTarget, kind string, byRelLower map[string]docLite, byStem map[string][]docLite, allDocs []docLite) (int64, bool) {
	t := strings.TrimSpace(strings.ReplaceAll(rawTarget, "\\", "/"))
	t = strings.TrimPrefix(t, "./")
	if t == "" {
		return 0, false
	}
	tLower := strings.ToLower(t)

	// 1. Relative path resolution for mdlink (or paths starting with ../)
	if kind == "mdlink" || strings.HasPrefix(t, "../") || strings.Contains(t, "/") {
		relCandidate := path.Clean(path.Join(src.dirPath, t))
		if d, ok := lookupRelVariants(strings.ToLower(relCandidate), byRelLower); ok {
			return d.id, true
		}
		if d, ok := lookupRelVariants(tLower, byRelLower); ok {
			return d.id, true
		}
		// Suffix match for vault-relative wikilinks like [[팀/문서]]
		suffix := "/" + strings.TrimPrefix(tLower, "/")
		var suffixMatches []docLite
		for _, d := range allDocs {
			if strings.HasSuffix(d.relLower, suffix) || strings.HasSuffix(d.relLower, suffix+".md") {
				suffixMatches = append(suffixMatches, d)
			}
		}
		if len(suffixMatches) > 0 {
			return pickBestCandidate(src, suffixMatches).id, true
		}
	}

	// 2. Exact stem / alias match (disambiguated deterministically)
	base := path.Base(tLower)
	stem := strings.TrimSuffix(base, path.Ext(base))
	if cands := byStem[stem]; len(cands) > 0 {
		return pickBestCandidate(src, cands).id, true
	}
	if cands := byStem[tLower]; len(cands) > 0 {
		return pickBestCandidate(src, cands).id, true
	}
	return 0, false
}

func lookupRelVariants(lowerRel string, byRelLower map[string]docLite) (docLite, bool) {
	lowerRel = strings.TrimPrefix(lowerRel, "/")
	if d, ok := byRelLower[lowerRel]; ok {
		return d, true
	}
	if !strings.HasSuffix(lowerRel, ".md") {
		if d, ok := byRelLower[lowerRel+".md"]; ok {
			return d, true
		}
	}
	return docLite{}, false
}

// pickBestCandidate resolves ambiguous wikilinks deterministically:
// active > canonical > closest directory to src > newer mtime > shorter path.
func pickBestCandidate(src docLite, cands []docLite) docLite {
	if len(cands) == 1 {
		return cands[0]
	}
	srcParts := splitDirParts(src.dirPath)
	best := cands[0]
	bestScore := scoreCandidate(srcParts, best)
	for _, c := range cands[1:] {
		sc := scoreCandidate(srcParts, c)
		if sc > bestScore || (sc == bestScore && (c.mtimeNS > best.mtimeNS || (c.mtimeNS == best.mtimeNS && len(c.relPath) < len(best.relPath)))) {
			best = c
			bestScore = sc
		}
	}
	return best
}

func scoreCandidate(srcParts []string, c docLite) int {
	score := 0
	if c.tier == "active" {
		score += 1000
	}
	if !c.canonicalID.Valid {
		score += 500
	}
	cParts := splitDirParts(c.dirPath)
	common := 0
	for i := 0; i < len(srcParts) && i < len(cParts); i++ {
		if srcParts[i] == cParts[i] {
			common++
		} else {
			break
		}
	}
	score += common * 100
	return score
}

func splitDirParts(dirPath string) []string {
	if dirPath == "" || dirPath == "." {
		return nil
	}
	return strings.Split(strings.ToLower(dirPath), "/")
}

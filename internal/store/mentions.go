package store

import (
	"database/sql"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/cloudflare/ahocorasick"
	"github.com/itconnect-ai/briefmap/internal/tokens"
)

var (
	reDateLikeTerm = regexp.MustCompile(`^(\d{4}[-./]\d{1,2}([-./]\d{1,2})?|\d{6,8}|r-\d{4}-\d+)$`)
	mentionStops   = map[string]bool{
		"readme": true, "index": true, "notes": true, "note": true, "draft": true,
		"summary": true, "overview": true, "changelog": true, "todo": true, "config": true,
		"template": true, "guide": true, "plan": true, "report": true, "status": true,
		"기록": true, "목차": true, "개요": true, "요약": true, "안건": true, "메모": true,
		"참고": true, "시작하기": true, "변경 요청": true, "업데이트 기록": true, "주간 회의": true,
		"작업 기록": true, "결정 기록": true, "볼트 점검": true, "업무보고": true, "회의록": true,
		"공통 맥락": true, "기본 규칙": true, "운영 기준": true, "진행 현황": true,
	}
)

type entityTerm struct {
	term    string // lowercased
	docID   int64
	isASCII bool
	runeLen int
}

// resolveMentionsTx builds deterministic implicit MENTIONS edges via Aho-Corasick matching
// against unambiguous active document titles and aliases (zero LLM cost).
// If targetDocIDs is non-empty (small incremental update), only those source docs are refreshed.
func resolveMentionsTx(tx *sql.Tx, targetDocIDs []int64) error {
	// 1. Build unambiguous entity dictionary from active canonical documents
	rows, err := tx.Query(`SELECT id, title, stem, aliases_json FROM documents WHERE tier = 'active' AND canonical_doc_id IS NULL`)
	if err != nil {
		return err
	}
	termToDoc := map[string]int64{}
	ambiguous := map[string]bool{}
	register := func(raw string, docID int64) {
		t := strings.ToLower(strings.TrimSpace(raw))
		if !isValidMentionTerm(t) {
			return
		}
		if ambiguous[t] {
			return
		}
		if prev, exists := termToDoc[t]; exists && prev != docID {
			delete(termToDoc, t)
			ambiguous[t] = true
			return
		}
		termToDoc[t] = docID
	}

	for rows.Next() {
		var id int64
		var title, stem, aliasesRaw string
		if err := rows.Scan(&id, &title, &stem, &aliasesRaw); err != nil {
			continue
		}
		register(title, id)
		register(stem, id)
		var aliases []string
		if json.Unmarshal([]byte(aliasesRaw), &aliases) == nil {
			for _, al := range aliases {
				register(al, id)
			}
		}
	}
	rows.Close()

	if len(termToDoc) == 0 {
		if len(targetDocIDs) == 0 {
			_, _ = tx.Exec(`DELETE FROM links WHERE kind = 'mention'`)
		}
		return nil
	}

	// Build Aho-Corasick pattern table
	dict := make([]entityTerm, 0, len(termToDoc))
	patterns := make([]string, 0, len(termToDoc))
	for term, did := range termToDoc {
		dict = append(dict, entityTerm{
			term:    term,
			docID:   did,
			isASCII: !tokens.ContainsCJK(term),
			runeLen: utf8.RuneCountInString(term),
		})
	}
	sort.Slice(dict, func(i, j int) bool { return dict[i].term < dict[j].term })
	for _, d := range dict {
		patterns = append(patterns, d.term)
	}
	matcher := ahocorasick.NewStringMatcher(patterns)

	// 2. Clear existing mention edges for scope
	scopeSet := map[int64]bool{}
	if len(targetDocIDs) > 0 {
		for _, id := range targetDocIDs {
			scopeSet[id] = true
			if _, err := tx.Exec(`DELETE FROM links WHERE src_doc_id = ? AND kind = 'mention'`, id); err != nil {
				return err
			}
		}
	} else {
		if _, err := tx.Exec(`DELETE FROM links WHERE kind = 'mention'`); err != nil {
			return err
		}
	}

	// 3. Load existing explicit links so we never duplicate an explicit edge as a mention
	explicitPairs := map[[2]int64]bool{}
	erows, err := tx.Query(`SELECT src_doc_id, dst_doc_id FROM links WHERE kind != 'mention' AND resolved = 1 AND dst_doc_id IS NOT NULL`)
	if err == nil {
		for erows.Next() {
			var src, dst int64
			if err := erows.Scan(&src, &dst); err == nil {
				explicitPairs[[2]int64{src, dst}] = true
			}
		}
		erows.Close()
	}

	// 4. Load active section bodies to scan
	type secBody struct {
		docID   int64
		ord     int
		body    string
	}
	var toScan []secBody
	q := `
		SELECT f.doc_id, s.ord, f.body
		FROM fts_word f
		JOIN sections s ON s.id = f.section_id
		JOIN documents d ON d.id = f.doc_id
		WHERE d.tier = 'active' AND d.canonical_doc_id IS NULL`
	srows, err := tx.Query(q)
	if err != nil {
		return err
	}
	for srows.Next() {
		var sb secBody
		if err := srows.Scan(&sb.docID, &sb.ord, &sb.body); err == nil {
			if len(scopeSet) > 0 && !scopeSet[sb.docID] {
				continue
			}
			toScan = append(toScan, sb)
		}
	}
	srows.Close()

	// 5. Match mentions per source doc (capped at 12 highest-specificity targets per doc)
	type hitRec struct {
		dstDocID int64
		secOrd   int
		term     string
		runeLen  int
		context  string
	}
	docHits := map[int64]map[int64]hitRec{}

	for _, sb := range toScan {
		if sb.body == "" {
			continue
		}
		low := strings.ToLower(sb.body)
		idxs := matcher.Match([]byte(low))
		if len(idxs) == 0 {
			continue
		}
		hitsForDoc := docHits[sb.docID]
		if hitsForDoc == nil {
			hitsForDoc = map[int64]hitRec{}
			docHits[sb.docID] = hitsForDoc
		}
		for _, patIdx := range idxs {
			ent := dict[patIdx]
			if ent.docID == sb.docID {
				continue
			}
			if explicitPairs[[2]int64{sb.docID, ent.docID}] {
				continue
			}
			if existing, ok := hitsForDoc[ent.docID]; ok && existing.runeLen >= ent.runeLen {
				continue
			}
			// Verify word boundary for pure-ASCII terms and grab compact context line
			pos := findValidatedTermPos(low, ent.term, ent.isASCII)
			if pos < 0 {
				continue
			}
			ctx := extractLineAroundByte(sb.body, pos)
			hitsForDoc[ent.docID] = hitRec{
				dstDocID: ent.docID,
				secOrd:   sb.ord,
				term:     ent.term,
				runeLen:  ent.runeLen,
				context:  ctx,
			}
		}
	}

	stmt, err := tx.Prepare(`INSERT INTO links(src_doc_id, src_section_ord, raw_target, target_anchor, kind, context_snippet, dst_doc_id, resolved) VALUES(?, ?, ?, '', 'mention', ?, ?, 1)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	const maxMentionsPerDoc = 12
	for srcDocID, m := range docHits {
		arr := make([]hitRec, 0, len(m))
		for _, hr := range m {
			arr = append(arr, hr)
		}
		// Prefer longer/more specific entity terms first
		sort.Slice(arr, func(i, j int) bool {
			if arr[i].runeLen != arr[j].runeLen {
				return arr[i].runeLen > arr[j].runeLen
			}
			return arr[i].dstDocID < arr[j].dstDocID
		})
		if len(arr) > maxMentionsPerDoc {
			arr = arr[:maxMentionsPerDoc]
		}
		for _, hr := range arr {
			if _, err := stmt.Exec(srcDocID, hr.secOrd, hr.term, hr.context, hr.dstDocID); err != nil {
				return err
			}
		}
	}
	return nil
}

func isValidMentionTerm(t string) bool {
	if t == "" || mentionStops[t] || reDateLikeTerm.MatchString(t) {
		return false
	}
	rLen := utf8.RuneCountInString(t)
	if tokens.ContainsCJK(t) {
		return rLen >= 3 && rLen <= 24
	}
	return rLen >= 4 && rLen <= 32
}

func findValidatedTermPos(low, term string, isASCII bool) int {
	offset := 0
	for {
		idx := strings.Index(low[offset:], term)
		if idx < 0 {
			return -1
		}
		pos := offset + idx
		if !isASCII {
			return pos
		}
		beforeOK := pos == 0 || !isASCIIWordByte(low[pos-1])
		afterPos := pos + len(term)
		afterOK := afterPos >= len(low) || !isASCIIWordByte(low[afterPos])
		if beforeOK && afterOK {
			return pos
		}
		offset = pos + 1
	}
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func extractLineAroundByte(orig string, bytePos int) string {
	if bytePos < 0 || bytePos >= len(orig) {
		return tokens.TruncateRunes(strings.Join(strings.Fields(orig), " "), 96)
	}
	start := strings.LastIndexByte(orig[:bytePos], '\n')
	if start < 0 {
		start = 0
	} else {
		start++
	}
	end := strings.IndexByte(orig[bytePos:], '\n')
	if end < 0 {
		end = len(orig)
	} else {
		end += bytePos
	}
	line := strings.Join(strings.Fields(strings.TrimSpace(orig[start:end])), " ")
	return tokens.TruncateRunes(line, 96)
}

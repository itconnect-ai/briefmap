package parser

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/itconnect-ai/briefmap/internal/tokens"
	"gopkg.in/yaml.v3"
)

const (
	// VirtualChunkLines defines the target line count for virtual sections
	// in headingless markdown or plain-text files.
	VirtualChunkLines = 60
	// VirtualChunkTokens defines the soft token target for virtual chunks.
	VirtualChunkTokens = 550
	// MaxStructuredDataBytes caps full body parsing for large JSON/CSV/YAML files
	// so giant raw datasets do not bloat the full-text index.
	MaxStructuredDataBytes = 256 * 1024
)

// MetaKV represents a flattened YAML frontmatter key/value facet.
type MetaKV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Section represents a heading-scoped or virtual chunk node in a document.
type Section struct {
	Ord           int
	ParentOrd     int // -1 if top-level
	Slug          string
	Heading       string
	Level         int // 0 for preamble/virtual part, 1..6 for ATX headings
	StartLine     int // 1-based inclusive
	BodyEndLine   int // 1-based inclusive (own direct body before child headings)
	EndLine       int // 1-based inclusive (full subtree)
	OwnBody       string
	OwnTokens     int
	SubtreeTokens int
	SectionHash   string
	LatestDate    string // Newest explicit YYYY-MM-DD (or YYYY-MM) found inside this section
	EntryCount    int    // Count of bullet/numbered/table log entries inside OwnBody
}

// Link represents an outgoing reference from a document/section.
type Link struct {
	SectionOrd   int // -1 for frontmatter/doc-level
	RawTarget    string
	TargetAnchor string
	Kind         string // "wikilink", "embed", "mdlink", "frontmatter"
	Context      string // Compact line snippet around the link for staleness/impact hints
}

// Tag represents an inline or frontmatter tag.
type Tag struct {
	SectionOrd int // -1 for frontmatter/doc-level
	Name       string
}

// ParsedDoc is the deterministic structural representation of a single file.
type ParsedDoc struct {
	RelPath         string
	Ext             string
	Title           string
	Summary         string
	ContentHash     string
	LineCount       int
	EstTokens       int
	FrontmatterJSON string
	FrontmatterMap  map[string]any
	Meta            []MetaKV
	Aliases         []string
	Sections        []Section
	Links           []Link
	Tags            []Tag
	TruncatedData   bool
}

var (
	reATXHeading  = regexp.MustCompile(`^(#{1,6})[ \t]+(.+?)(?:[ \t]+#+[ \t]*)?$`)
	reFenceOpen   = regexp.MustCompile("^([`~]{3,})")
	reInlineCode  = regexp.MustCompile("`[^`]*`")
	reWikiLink    = regexp.MustCompile(`(!?)\[\[([^\]\|#]+)(?:#([^\]\|]+))?(?:\|[^\]]+)?\]\]`)
	reMDLink      = regexp.MustCompile(`(!?)\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	reInlineTag   = regexp.MustCompile(`(?:^|[\s(])#([A-Za-z0-9_\-/\p{Hangul}\p{Han}\p{Hiragana}\p{Katakana}]+)`)
	reHexColor    = regexp.MustCompile(`^[0-9a-fA-F]{3}([0-9a-fA-F]{3})?([0-9a-fA-F]{2})?$`)
	reAllDigits   = regexp.MustCompile(`^[0-9]+$`)
	reFallbackKV  = regexp.MustCompile(`^([A-Za-z0-9_\-\p{Hangul}]+)\s*:\s*(.*)$`)
	reMDDecor     = regexp.MustCompile(`(\*\*|__|~~|\*|_)`)
	reInlineURL   = regexp.MustCompile(`https?://\S+`)
	reRelMDInMeta = regexp.MustCompile(`[^\s"']+\.md(?:#[^\s"']+)?`)
	reISODate     = regexp.MustCompile(`(20[1-3]\d)[-./](0?[1-9]|1[0-2])[-./](0?[1-9]|[12]\d|3[01])(?:\b|[^\d])`)
	reReqMonth    = regexp.MustCompile(`(?i)\bR-(2[0-9])(0[1-9]|1[0-2])-\d+\b`)
	reNumBullet   = regexp.MustCompile(`^\d+\.\s+`)
)

// Parse extracts structural sections, frontmatter, links, tags, and token metrics.
func Parse(relPath string, raw []byte) *ParsedDoc {
	sum := sha256.Sum256(raw)
	contentHash := hex.EncodeToString(sum[:])

	ext := strings.ToLower(filepath.Ext(relPath))
	stem := strings.TrimSuffix(filepath.Base(relPath), filepath.Ext(relPath))

	doc := &ParsedDoc{
		RelPath:         relPath,
		Ext:             ext,
		ContentHash:     contentHash,
		FrontmatterJSON: "{}",
		FrontmatterMap:  map[string]any{},
	}

	// Strip UTF-8 BOM if present
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		raw = raw[3:]
	}

	// Guard against giant raw JSON/CSV/YAML datasets bloating FTS5.
	if isStructuredDataExt(ext) && len(raw) > MaxStructuredDataBytes {
		doc.TruncatedData = true
		return parseTruncatedStructuredData(doc, stem, raw)
	}

	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	doc.LineCount = len(lines)
	doc.EstTokens = tokens.Estimate(text)

	if ext == ".md" || ext == ".markdown" || ext == ".mdx" {
		parseMarkdown(doc, stem, lines)
	} else {
		parsePlainOrStructured(doc, stem, lines)
	}

	if doc.Title == "" {
		doc.Title = stem
	}
	return doc
}

func isStructuredDataExt(ext string) bool {
	switch ext {
	case ".json", ".jsonl", ".csv", ".tsv":
		return true
	default:
		return false
	}
}

func parseTruncatedStructuredData(doc *ParsedDoc, stem string, raw []byte) *ParsedDoc {
	previewBytes := raw
	if len(previewBytes) > 8192 {
		previewBytes = previewBytes[:8192]
	}
	preview := strings.ReplaceAll(string(previewBytes), "\r\n", "\n")
	previewLines := strings.Split(preview, "\n")
	if len(previewLines) > 50 {
		previewLines = previewLines[:50]
	}
	allLines := strings.Count(string(raw), "\n") + 1
	doc.LineCount = allLines
	// Fast approximate token count for giant raw files
	doc.EstTokens = len(raw) / 4
	doc.Title = stem
	body := strings.Join(previewLines, "\n")
	doc.Summary = "Large structured data file (preview indexed only)"
	doc.Sections = []Section{
		{
			Ord:           0,
			ParentOrd:     -1,
			Slug:          "preview",
			Heading:       "(data preview)",
			Level:         0,
			StartLine:     1,
			BodyEndLine:   len(previewLines),
			EndLine:       allLines,
			OwnBody:       body,
			OwnTokens:     tokens.Estimate(body),
			SubtreeTokens: doc.EstTokens,
			SectionHash:   shortHash(body),
		},
	}
	return doc
}

func parsePlainOrStructured(doc *ParsedDoc, stem string, lines []string) {
	doc.Title = stem
	doc.Sections = buildVirtualChunks(lines, 1, len(lines), "part", "(part %d)")
	doc.Summary = extractSummary(lines, 0)
}

func parseMarkdown(doc *ParsedDoc, stem string, lines []string) {
	bodyStartIdx := 0 // 0-based index into lines

	// 1. Parse YAML Frontmatter if present at line 1
	if len(lines) >= 3 && strings.TrimSpace(lines[0]) == "---" {
		endIdx := -1
		for i := 1; i < len(lines); i++ {
			trimmed := strings.TrimSpace(lines[i])
			if trimmed == "---" || trimmed == "..." {
				endIdx = i
				break
			}
		}
		if endIdx > 0 {
			fmText := strings.Join(lines[1:endIdx], "\n")
			parseFrontmatter(doc, fmText)
			bodyStartIdx = endIdx + 1
		}
	}

	// 2. Scan lines for ATX headings while respecting fenced code blocks
	type rawHeading struct {
		lineIdx int // 0-based
		level   int
		text    string
	}
	var headings []rawHeading
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0

	for i := bodyStartIdx; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if m := reFenceOpen.FindStringSubmatch(trimmed); m != nil {
			marker := m[1]
			if !inFence {
				inFence = true
				fenceChar = marker[0]
				fenceLen = len(marker)
				continue
			} else if marker[0] == fenceChar && len(marker) >= fenceLen && strings.TrimSpace(trimmed[len(marker):]) == "" {
				inFence = false
				continue
			}
		}
		if inFence {
			continue
		}
		if m := reATXHeading.FindStringSubmatch(lines[i]); m != nil {
			level := len(m[1])
			htext := strings.TrimSpace(m[2])
			headings = append(headings, rawHeading{
				lineIdx: i,
				level:   level,
				text:    htext,
			})
			if doc.Title == "" && level == 1 {
				doc.Title = cleanHeadingTitle(htext)
			}
		}
	}

	// 3. Build sections
	slugCounts := map[string]int{}
	uniqueSlug := func(base string) string {
		s := Slugify(base)
		if s == "" {
			s = "section"
		}
		slugCounts[s]++
		if slugCounts[s] == 1 {
			return s
		}
		return s + "-" + itoa(slugCounts[s])
	}

	if len(headings) == 0 {
		// Headingless markdown: build virtual chunks so oversized notes remain navigable.
		if bodyStartIdx < len(lines) {
			doc.Sections = buildVirtualChunks(lines[bodyStartIdx:], bodyStartIdx+1, len(lines), "part", "(part %d)")
		}
		if len(doc.Sections) == 0 {
			doc.Sections = []Section{{
				Ord:         0,
				ParentOrd:   -1,
				Slug:        "intro",
				Heading:     "(empty)",
				Level:       0,
				StartLine:   1,
				BodyEndLine: len(lines),
				EndLine:     len(lines),
				SectionHash: shortHash(""),
			}}
		}
	} else {
		// Optional preamble before first heading
		if headings[0].lineIdx > bodyStartIdx {
			preLines := lines[bodyStartIdx:headings[0].lineIdx]
			preBody := strings.Join(preLines, "\n")
			if strings.TrimSpace(preBody) != "" {
				tok := tokens.Estimate(preBody)
				doc.Sections = append(doc.Sections, Section{
					Ord:           len(doc.Sections),
					ParentOrd:     -1,
					Slug:          uniqueSlug("intro"),
					Heading:       "(intro)",
					Level:         0,
					StartLine:     bodyStartIdx + 1,
					BodyEndLine:   headings[0].lineIdx,
					EndLine:       headings[0].lineIdx,
					OwnBody:       preBody,
					OwnTokens:     tok,
					SubtreeTokens: tok,
					SectionHash:   shortHash(preBody),
				})
			}
		}

		// Heading sections + parent stack
		type stackEntry struct {
			ord   int
			level int
		}
		var stack []stackEntry

		for idx, h := range headings {
			ord := len(doc.Sections)
			for len(stack) > 0 && stack[len(stack)-1].level >= h.level {
				popped := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				// Subtree ends right before this heading
				doc.Sections[popped.ord].EndLine = h.lineIdx
			}
			parentOrd := -1
			if len(stack) > 0 {
				parentOrd = stack[len(stack)-1].ord
			}
			bodyEndLine := len(lines)
			if idx+1 < len(headings) {
				bodyEndLine = headings[idx+1].lineIdx
			}
			ownBody := strings.Join(lines[h.lineIdx:bodyEndLine], "\n")
			ownTok := tokens.Estimate(ownBody)

			doc.Sections = append(doc.Sections, Section{
				Ord:         ord,
				ParentOrd:   parentOrd,
				Slug:        uniqueSlug(h.text),
				Heading:     cleanHeadingTitle(h.text),
				Level:       h.level,
				StartLine:   h.lineIdx + 1,
				BodyEndLine: bodyEndLine,
				EndLine:     len(lines), // refined when popped or EOF
				OwnBody:     ownBody,
				OwnTokens:   ownTok,
			})
			stack = append(stack, stackEntry{ord: ord, level: h.level})
		}

		// Compute subtree tokens & section hashes bottom-up
		children := make([][]int, len(doc.Sections))
		for i := range doc.Sections {
			if doc.Sections[i].ParentOrd >= 0 {
				children[doc.Sections[i].ParentOrd] = append(children[doc.Sections[i].ParentOrd], i)
			}
		}
		for i := len(doc.Sections) - 1; i >= 0; i-- {
			sec := &doc.Sections[i]
			sub := sec.OwnTokens
			for _, ch := range children[i] {
				sub += doc.Sections[ch].SubtreeTokens
			}
			sec.SubtreeTokens = sub
			// Hash covers full subtree range
			sIdx := sec.StartLine - 1
			eIdx := sec.EndLine
			if sIdx < 0 {
				sIdx = 0
			}
			if eIdx > len(lines) {
				eIdx = len(lines)
			}
			sec.SectionHash = shortHash(strings.Join(lines[sIdx:eIdx], "\n"))
		}
	}

	// 4. Extract links, tags, section dates, and log entry counts per section
	for i := range doc.Sections {
		sec := &doc.Sections[i]
		sec.LatestDate = extractLatestDate(sec.Heading + "\n" + sec.OwnBody)
		sec.EntryCount = countLogEntries(sec.OwnBody)
		extractSectionLinksAndTags(doc, i, sec.OwnBody)
	}

	// 5. Extract summary if not set by frontmatter
	if doc.Summary == "" {
		doc.Summary = extractSummary(lines, bodyStartIdx)
	}
}

func parseFrontmatter(doc *ParsedDoc, fmText string) {
	var rawMap map[string]any
	if err := yaml.Unmarshal([]byte(fmText), &rawMap); err != nil || rawMap == nil {
		// Resilient fallback for malformed YAML (e.g., unquoted colons in LLM notes)
		rawMap = fallbackParseYAML(fmText)
	}
	doc.FrontmatterMap = rawMap
	if b, err := json.Marshal(rawMap); err == nil {
		doc.FrontmatterJSON = string(b)
	}

	keys := make([]string, 0, len(rawMap))
	for k := range rawMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	seenTag := map[string]bool{}
	for _, origKey := range keys {
		val := rawMap[origKey]
		key := strings.ToLower(strings.TrimSpace(origKey))
		if key == "" || val == nil {
			continue
		}
		vals := flattenScalarValues(val)
		for _, v := range vals {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			doc.Meta = append(doc.Meta, MetaKV{Key: key, Value: v})

			switch key {
			case "title":
				if doc.Title == "" {
					doc.Title = v
				}
			case "summary", "description":
				if doc.Summary == "" {
					doc.Summary = tokens.TruncateRunes(v, 180)
				}
			case "tags", "tag":
				t := normalizeTag(v)
				if t != "" && !seenTag[t] {
					seenTag[t] = true
					doc.Tags = append(doc.Tags, Tag{SectionOrd: -1, Name: t})
				}
			case "aliases", "alias":
				doc.Aliases = append(doc.Aliases, v)
			}

			// Extract wikilinks or relative .md paths inside frontmatter fields
			extractFrontmatterLinks(doc, key, v)
		}
	}
}

func extractFrontmatterLinks(doc *ParsedDoc, key, v string) {
	ctx := cleanLinkContext(key + ": " + v)
	foundWiki := false
	for _, m := range reWikiLink.FindAllStringSubmatch(v, -1) {
		target := strings.TrimSpace(m[2])
		anchor := strings.TrimSpace(m[3])
		if target != "" {
			doc.Links = append(doc.Links, Link{
				SectionOrd:   -1,
				RawTarget:    target,
				TargetAnchor: anchor,
				Kind:         "frontmatter",
				Context:      ctx,
			})
			foundWiki = true
		}
	}
	if foundWiki {
		return
	}
	switch key {
	case "related", "supersedes", "superseded_by", "parent", "depends_on", "source", "ceo_ref", "ref", "refs", "links":
		for _, match := range reRelMDInMeta.FindAllString(v, -1) {
			if strings.HasPrefix(match, "http://") || strings.HasPrefix(match, "https://") {
				continue
			}
			target, anchor := splitAnchor(match)
			if target != "" {
				doc.Links = append(doc.Links, Link{
					SectionOrd:   -1,
					RawTarget:    target,
					TargetAnchor: anchor,
					Kind:         "frontmatter",
					Context:      ctx,
				})
			}
		}
	}
}

func fallbackParseYAML(fmText string) map[string]any {
	res := map[string]any{}
	var currentKey string
	var listVals []string
	flushList := func() {
		if currentKey != "" && len(listVals) > 0 {
			res[currentKey] = append([]string(nil), listVals...)
		}
		listVals = nil
	}
	for _, line := range strings.Split(fmText, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if strings.HasPrefix(trim, "- ") && currentKey != "" {
			item := strings.Trim(strings.TrimSpace(trim[2:]), `"'`)
			if item != "" {
				listVals = append(listVals, item)
			}
			continue
		}
		if m := reFallbackKV.FindStringSubmatch(trim); m != nil {
			flushList()
			k := strings.TrimSpace(m[1])
			v := strings.TrimSpace(m[2])
			currentKey = k
			if v == "" {
				continue
			}
			// Handle inline YAML array: [a, b, c]
			if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
				inner := strings.TrimSpace(v[1 : len(v)-1])
				if inner != "" {
					parts := strings.Split(inner, ",")
					arr := make([]string, 0, len(parts))
					for _, p := range parts {
						p = strings.Trim(strings.TrimSpace(p), `"'`)
						if p != "" {
							arr = append(arr, p)
						}
					}
					res[k] = arr
				}
			} else {
				res[k] = strings.Trim(v, `"'`)
			}
		}
	}
	flushList()
	return res
}

func flattenScalarValues(val any) []string {
	switch v := val.(type) {
	case string:
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = append(out, flattenScalarValues(item)...)
		}
		return out
	case []string:
		return v
	case bool:
		if v {
			return []string{"true"}
		}
		return []string{"false"}
	case int, int64, uint64, float64:
		b, _ := json.Marshal(v)
		return []string{string(b)}
	default:
		b, err := json.Marshal(v)
		if err == nil {
			s := strings.Trim(string(b), `"`)
			if s != "" && s != "null" && s != "{}" && s != "[]" {
				return []string{s}
			}
		}
		return nil
	}
}

func extractSectionLinksAndTags(doc *ParsedDoc, secOrd int, body string) {
	lines := strings.Split(body, "\n")
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	seenTagInSec := map[string]bool{}

	for idx, line := range lines {
		trim := strings.TrimSpace(line)
		if m := reFenceOpen.FindStringSubmatch(trim); m != nil {
			marker := m[1]
			if !inFence {
				inFence = true
				fenceChar = marker[0]
				fenceLen = len(marker)
				continue
			} else if marker[0] == fenceChar && len(marker) >= fenceLen && strings.TrimSpace(trim[len(marker):]) == "" {
				inFence = false
				continue
			}
		}
		if inFence {
			continue
		}
		// Strip inline code spans before link/tag matching
		cleaned := reInlineCode.ReplaceAllString(line, " ")

		// Wikilinks and embeds
		lineCtx := cleanLinkContext(line)
		for _, m := range reWikiLink.FindAllStringSubmatch(cleaned, -1) {
			kind := "wikilink"
			if m[1] == "!" {
				kind = "embed"
			}
			target := strings.TrimSpace(m[2])
			anchor := strings.TrimSpace(m[3])
			if target != "" {
				doc.Links = append(doc.Links, Link{
					SectionOrd:   secOrd,
					RawTarget:    target,
					TargetAnchor: anchor,
					Kind:         kind,
					Context:      lineCtx,
				})
			}
		}

		// Relative Markdown links
		for _, m := range reMDLink.FindAllStringSubmatch(cleaned, -1) {
			rawURL := strings.TrimSpace(m[3])
			if rawURL == "" || strings.HasPrefix(rawURL, "#") ||
				strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") ||
				strings.HasPrefix(rawURL, "mailto:") || strings.HasPrefix(rawURL, "tel:") ||
				strings.HasPrefix(rawURL, "data:") || strings.HasPrefix(rawURL, "javascript:") {
				continue
			}
			// Skip binary/image embeds like ![img](foo.png)
			if m[1] == "!" && !strings.HasSuffix(strings.ToLower(strings.Split(rawURL, "#")[0]), ".md") {
				continue
			}
			if decoded, err := url.PathUnescape(rawURL); err == nil {
				rawURL = decoded
			}
			target, anchor := splitAnchor(rawURL)
			if target != "" {
				kind := "mdlink"
				if m[1] == "!" {
					kind = "embed"
				}
				doc.Links = append(doc.Links, Link{
					SectionOrd:   secOrd,
					RawTarget:    target,
					TargetAnchor: anchor,
					Kind:         kind,
					Context:      lineCtx,
				})
			}
		}

		// Inline tags (skip ATX heading line itself and URLs)
		if idx == 0 && reATXHeading.MatchString(line) {
			continue
		}
		noURL := reInlineURL.ReplaceAllString(cleaned, " ")
		for _, m := range reInlineTag.FindAllStringSubmatch(noURL, -1) {
			t := normalizeTag(m[1])
			if t == "" || reHexColor.MatchString(t) || reAllDigits.MatchString(t) {
				continue
			}
			if !seenTagInSec[t] {
				seenTagInSec[t] = true
				doc.Tags = append(doc.Tags, Tag{SectionOrd: secOrd, Name: t})
			}
		}
	}
}

func buildVirtualChunks(lines []string, baseLineNum int, totalLines int, slugPrefix, headingFmt string) []Section {
	if len(lines) == 0 {
		return nil
	}
	var out []Section
	start := 0
	partNum := 1
	for start < len(lines) {
		end := start
		tokAcc := 0
		bestBreak := -1
		for end < len(lines) {
			lineTok := tokens.Estimate(lines[end])
			tokAcc += lineTok
			lineCount := end - start + 1
			if strings.TrimSpace(lines[end]) == "" && (lineCount >= VirtualChunkLines/2 || tokAcc >= VirtualChunkTokens/2) {
				bestBreak = end
			}
			end++
			if lineCount >= VirtualChunkLines || tokAcc >= VirtualChunkTokens {
				if bestBreak > start {
					end = bestBreak + 1
				}
				break
			}
		}
		chunkBody := strings.Join(lines[start:end], "\n")
		tok := tokens.Estimate(chunkBody)
		slug := slugPrefix + "-" + itoa(partNum)
		heading := strings.ReplaceAll(headingFmt, "%d", itoa(partNum))
		sLine := baseLineNum + start
		eLine := baseLineNum + end - 1
		if eLine > totalLines {
			eLine = totalLines
		}
		out = append(out, Section{
			Ord:           len(out),
			ParentOrd:     -1,
			Slug:          slug,
			Heading:       heading,
			Level:         0,
			StartLine:     sLine,
			BodyEndLine:   eLine,
			EndLine:       eLine,
			OwnBody:       chunkBody,
			OwnTokens:     tok,
			SubtreeTokens: tok,
			SectionHash:   shortHash(chunkBody),
		})
		start = end
		partNum++
	}
	return out
}

func extractSummary(lines []string, startIdx int) string {
	inFence := false
	var para []string
	for i := startIdx; i < len(lines); i++ {
		trim := strings.TrimSpace(lines[i])
		if reFenceOpen.MatchString(trim) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if trim == "" {
			if len(para) > 0 {
				break
			}
			continue
		}
		// Skip headings, horizontal rules, markdown table dividers, HTML comments
		if strings.HasPrefix(trim, "#") || trim == "---" || trim == "***" ||
			strings.HasPrefix(trim, "<!--") || strings.HasPrefix(trim, "|---") || strings.HasPrefix(trim, "| ---") {
			if len(para) > 0 {
				break
			}
			continue
		}
		para = append(para, trim)
		if len(para) >= 3 {
			break
		}
	}
	s := strings.Join(para, " ")
	s = reMDDecor.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	return tokens.TruncateRunes(s, 180)
}

func cleanHeadingTitle(s string) string {
	s = reMDDecor.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func normalizeTag(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(s, "#"))
	s = strings.Trim(s, `.,;:!?'"()[]{}`)
	return strings.ToLower(s)
}

func splitAnchor(s string) (string, string) {
	if i := strings.IndexByte(s, '#'); i >= 0 {
		return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:])
	}
	return strings.TrimSpace(s), ""
}

// Slugify produces a deterministic, Unicode-friendly section slug.
func Slugify(s string) string {
	s = strings.ToLower(cleanHeadingTitle(s))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	runes := []rune(out)
	if len(runes) > 64 {
		out = strings.TrimRight(string(runes[:64]), "-")
	}
	return out
}

func shortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

func extractLatestDate(s string) string {
	today := time.Now().Format("2006-01-02")
	best := ""
	for _, m := range reISODate.FindAllStringSubmatch(s, -1) {
		y, mo, d := m[1], m[2], m[3]
		if len(mo) == 1 {
			mo = "0" + mo
		}
		if len(d) == 1 {
			d = "0" + d
		}
		cand := y + "-" + mo + "-" + d
		if cand <= today && cand > best {
			best = cand
		}
	}
	if best != "" {
		return best
	}
	todayMonth := today[:7]
	for _, m := range reReqMonth.FindAllStringSubmatch(s, -1) {
		cand := "20" + m[1] + "-" + m[2]
		if cand <= todayMonth && cand > best {
			best = cand
		}
	}
	return best
}

func countLogEntries(body string) int {
	cnt := 0
	for _, line := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, "|---") || strings.HasPrefix(trim, "| ---") {
			continue
		}
		if strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* ") || strings.HasPrefix(trim, "+ ") ||
			reNumBullet.MatchString(trim) || (strings.HasPrefix(trim, "|") && strings.Count(trim, "|") >= 2) {
			cnt++
		}
	}
	return cnt
}

func cleanLinkContext(line string) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(line)), " ")
	s = reMDDecor.ReplaceAllString(s, "")
	return tokens.TruncateRunes(s, 96)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

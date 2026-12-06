package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStoreSyncHygieneDisambiguationBilingualSearchAndSlicing(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "test.db")

	// Active canonical spec
	activeSpec := `---
title: 인증 프로토콜
status: active
type: decision-memo
tags: [auth, backend]
---
# 개요
우리 팀의 핵심 인증 설계 문서입니다. [[주간회의]]에서 확정되었습니다.

## 토큰 갱신
Refresh token rotation policy with 15-minute expiry.

## 대용량 로그
` + strings.Repeat("로그 라인 테스트 데이터입니다. 반복되는 긴 내용으로 토큰 상한을 테스트합니다.\n", 120)

	writeTestFile(t, root, "team/auth.md", activeSpec)
	// Exact duplicate inside archive/backup folder
	writeTestFile(t, root, "team/_보관/2026-11-17/auth.md", activeSpec)
	// Active meeting doc + archived same-stem doc (ambiguous wikilink test)
	writeTestFile(t, root, "team/주간회의.md", "---\nstatus: active\ntype: log\n---\n# 주간회의\n사업기획팀과 인증 이슈 논의.\n")
	writeTestFile(t, root, "backup/주간회의.md", "---\nstatus: archived\n---\n# 구버전 회의\n오래된 내용.\n")

	st, err := Open(root, OpenOptions{ExplicitDB: dbPath})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// 1. Initial sync
	stats, err := st.Sync(false)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if stats.Added != 4 || stats.Rev != 1 {
		t.Fatalf("unexpected initial sync stats: %+v", stats)
	}

	// 2. Fast no-op incremental sync
	stats2, err := st.Sync(false)
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if stats2.Added != 0 || stats2.Modified != 0 || stats2.Unchanged != 4 {
		t.Fatalf("expected all unchanged on second sync, got %+v", stats2)
	}

	// 3. Audit hygiene: archive + duplicate detected
	audit, err := st.Audit(5)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if audit.ActiveDocs != 2 || audit.ArchiveDocs != 2 || audit.DuplicateDocs != 1 {
		t.Fatalf("unexpected audit counts: active=%d archive=%d dup=%d", audit.ActiveDocs, audit.ArchiveDocs, audit.DuplicateDocs)
	}

	// 4. Ambiguous wikilink [[주간회의]] must resolve to active team/주간회의.md, NOT backup/주간회의.md
	links, err := st.Links("team/auth.md", 1, false, 15)
	if err != nil {
		t.Fatalf("links: %v", err)
	}
	if len(links.Outgoing) != 1 || links.Outgoing[0].RelPath != "team/주간회의.md" {
		t.Fatalf("wikilink disambiguation failed: %+v", links.Outgoing)
	}

	// 5. Bilingual search: 3+ char Korean compound, 2-char Korean mid-word ("회의"), English ("rotation"), and frontmatter facet
	for _, tc := range []struct {
		name  string
		opts  SearchOptions
		want  string
	}{
		{"korean-compound", SearchOptions{Query: "사업기획팀"}, "team/주간회의.md"},
		{"korean-2char-midword", SearchOptions{Query: "회의"}, "team/주간회의.md"},
		{"english-word", SearchOptions{Query: "rotation"}, "team/auth.md"},
		{"facet-only", SearchOptions{Where: map[string]string{"type": "decision-memo"}}, "team/auth.md"},
	} {
		res, err := st.Search(tc.opts)
		if err != nil {
			t.Fatalf("%s search err: %v", tc.name, err)
		}
		if len(res.Hits) == 0 {
			t.Fatalf("%s: expected >=1 hit, got 0", tc.name)
		}
		if res.Hits[0].RelPath != tc.want {
			t.Fatalf("%s: expected top hit %q, got %q", tc.name, tc.want, res.Hits[0].RelPath)
		}
		// Ensure archive/duplicate is excluded by default
		for _, h := range res.Hits {
			if h.Tier == "archive" {
				t.Fatalf("%s: archive doc leaked into default search: %s", tc.name, h.RelPath)
			}
		}
	}

	// 6. Token-capped read + cursor pagination on oversized section
	rd1, err := st.Read("team/auth.md#대용량-로그", ReadOptions{MaxTokens: 250})
	if err != nil {
		t.Fatalf("read section: %v", err)
	}
	if !rd1.Truncated || rd1.NextCursor <= rd1.StartLine || rd1.TokensReturned > 260 {
		t.Fatalf("expected truncated capped read, got: truncated=%v cursor=%d ret=%d", rd1.Truncated, rd1.NextCursor, rd1.TokensReturned)
	}
	rd2, err := st.Read("team/auth.md#대용량-로그", ReadOptions{MaxTokens: 250, Cursor: rd1.NextCursor})
	if err != nil {
		t.Fatalf("read cursor: %v", err)
	}
	if rd2.StartLine != rd1.NextCursor {
		t.Fatalf("expected cursor resume at L%d, got L%d", rd1.NextCursor, rd2.StartLine)
	}

	// 7. Incremental modification + revision diff (`changes --since 1`)
	time.Sleep(15 * time.Millisecond)
	writeTestFile(t, root, "team/주간회의.md", "---\nstatus: active\ntype: log\n---\n# 주간회의\n사업기획팀과 인증 이슈 논의.\n\n## 신규 안건\n토큰 절감 벤치마크 확정.\n")
	stats3, err := st.Sync(false)
	if err != nil {
		t.Fatalf("third sync: %v", err)
	}
	if stats3.Modified != 1 || stats3.Rev != 2 {
		t.Fatalf("expected 1 modified at rev 2, got %+v", stats3)
	}
	chg, err := st.Changes(1, 24, 10, false)
	if err != nil {
		t.Fatalf("changes: %v", err)
	}
	if chg.Count != 1 || chg.Items[0].RelPath != "team/주간회의.md" {
		t.Fatalf("unexpected changes: %+v", chg)
	}
	foundNewHeading := false
	for _, h := range chg.Items[0].ChangedHeadings {
		if h == "+신규 안건" {
			foundNewHeading = true
		}
	}
	if !foundNewHeading {
		t.Fatalf("expected +신규 안건 in changed headings, got %+v", chg.Items[0].ChangedHeadings)
	}

	// 8. Time-based changes (mtime mode) should also succeed cleanly without DB lock
	chgMtime, err := st.Changes(0, 24, 10, false)
	if err != nil {
		t.Fatalf("changes mtime mode: %v", err)
	}
	if chgMtime.Count < 2 {
		t.Fatalf("expected >=2 active recent files in mtime mode, got %d", chgMtime.Count)
	}

	// 9. Tail reading on oversized section returns the END lines + PrevCursor
	rdTail, err := st.Read("team/auth.md#대용량-로그", ReadOptions{MaxTokens: 250, Tail: true})
	if err != nil {
		t.Fatalf("tail read: %v", err)
	}
	if !rdTail.Tail || !rdTail.Truncated || rdTail.PrevCursor <= 0 || rdTail.EndLine != rdTail.RangeEndLine {
		t.Fatalf("unexpected tail read result: tail=%v trunc=%v prev=%d end=%d/%d",
			rdTail.Tail, rdTail.Truncated, rdTail.PrevCursor, rdTail.EndLine, rdTail.RangeEndLine)
	}

	// 10. Safe section patch (conflict on stale hash, succeed on valid hash)
	rdSec, err := st.Read("team/주간회의.md#신규-안건", ReadOptions{MaxTokens: 500})
	if err != nil {
		t.Fatalf("read before patch: %v", err)
	}
	if _, err := st.Patch(PatchOptions{Target: "team/주간회의.md#신규-안건", ExpectedHash: "badhash", Mode: "append", Content: "- bad"}); err == nil {
		t.Fatalf("expected conflict error with wrong hash")
	}
	pres, err := st.Patch(PatchOptions{Target: "team/주간회의.md#신규-안건", ExpectedHash: rdSec.SectionHash, Mode: "append", Content: "- 2차 실전 테스트 항목 추가"})
	if err != nil {
		t.Fatalf("valid patch failed: %v", err)
	}
	if pres.NewHash == pres.OldHash || pres.Rev <= stats3.Rev {
		t.Fatalf("expected updated hash and rev, got %+v", pres)
	}

	// 11. Inline query operator mod:>=future must exclude older docs cleanly
	futureRes, err := st.Search(SearchOptions{Query: "인증 mod:>=2099-01-01"})
	if err != nil {
		t.Fatalf("inline date filter search: %v", err)
	}
	if len(futureRes.Hits) != 0 {
		t.Fatalf("expected 0 hits for future mod:>=2099-01-01, got %d", len(futureRes.Hits))
	}

	// 12. Jump-to-hit reading via --around line inside giant section
	rdAround, err := st.Read("team/auth.md", ReadOptions{AroundLine: 60, MaxTokens: 250})
	if err != nil {
		t.Fatalf("read around line: %v", err)
	}
	if rdAround.StartLine > 60 || rdAround.EndLine < 60 || rdAround.Slug != "대용량-로그" {
		t.Fatalf("expected window around L60 inside 대용량-로그, got L%d-%d slug=%q", rdAround.StartLine, rdAround.EndLine, rdAround.Slug)
	}

	// 13. Force re-index must stay fast & preserve search/graph cleanly
	fstats, err := st.Sync(true)
	if err != nil {
		t.Fatalf("force sync: %v", err)
	}
	if fstats.Added != 4 {
		t.Fatalf("expected 4 docs on force rebuild, got %+v", fstats)
	}

	// 14. Second concurrent reader opening same WAL DB must succeed with zero writes
	st2, err := Open(root, OpenOptions{ExplicitDB: dbPath})
	if err != nil {
		t.Fatalf("second concurrent open: %v", err)
	}
	defer st2.Close()
	if _, err := st2.Outline("team/auth.md"); err != nil {
		t.Fatalf("concurrent reader outline failed: %v", err)
	}
}

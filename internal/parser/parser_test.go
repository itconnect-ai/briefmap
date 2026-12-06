package parser

import (
	"strings"
	"testing"
)

func TestParseMarkdownStructureAndCodeFenceSafety(t *testing.T) {
	md := `---
title: Auth Architecture: V2
status: active
type: decision-memo
tags: [Auth, Security]
aliases:
  - 인증설계
related: "[[Token Store]]"
---
Intro paragraph explaining [[Company Context]] before the first heading.

# Overview
Main summary with #backend tag and [relative spec](./token-store.md#refresh).

` + "```python\n# This is a python comment, not a heading\ncolor = '#ff00aa'\n#not_a_tag\n[[not_a_link]]\n```" + `

## Auth Flow
Details about flow with inline ` + "`#ignored_inline`" + ` and ![[Diagram Note]].

### Retry Policy
Retry 3 times.

## Auth Flow
Duplicate heading slug should be disambiguated.
`
	doc := Parse("specs/auth.md", []byte(md))

	if doc.Title != "Auth Architecture: V2" {
		t.Fatalf("unexpected title: %q", doc.Title)
	}
	// Sections: (intro), Overview, Auth Flow, Retry Policy, Auth Flow (-2)
	if len(doc.Sections) != 5 {
		t.Fatalf("expected 5 sections, got %d: %+v", len(doc.Sections), doc.Sections)
	}
	if doc.Sections[0].Slug != "intro" {
		t.Fatalf("expected intro preamble, got %q", doc.Sections[0].Slug)
	}
	if doc.Sections[2].Slug != "auth-flow" || doc.Sections[4].Slug != "auth-flow-2" {
		t.Fatalf("duplicate slug disambiguation failed: %q vs %q", doc.Sections[2].Slug, doc.Sections[4].Slug)
	}
	// Subtree of Auth Flow (idx 2) should include Retry Policy (idx 3)
	if doc.Sections[2].SubtreeTokens <= doc.Sections[2].OwnTokens {
		t.Fatalf("expected subtree_tokens (%d) > own_tokens (%d)", doc.Sections[2].SubtreeTokens, doc.Sections[2].OwnTokens)
	}

	// Ensure code fence comment/link/tag were ignored
	for _, s := range doc.Sections {
		if strings.Contains(s.Heading, "python comment") {
			t.Fatalf("heading parsed inside fenced code block")
		}
	}
	for _, l := range doc.Links {
		if l.RawTarget == "not_a_link" {
			t.Fatalf("wikilink parsed inside fenced code block")
		}
	}
	for _, tg := range doc.Tags {
		if tg.Name == "not_a_tag" || tg.Name == "ignored_inline" || tg.Name == "ff00aa" {
			t.Fatalf("invalid tag extracted: %q", tg.Name)
		}
	}

	// Check extracted links: frontmatter Token Store, Company Context, ./token-store.md, Diagram Note
	if len(doc.Links) != 4 {
		t.Fatalf("expected 4 links, got %d: %+v", len(doc.Links), doc.Links)
	}
	if len(doc.Aliases) != 1 || doc.Aliases[0] != "인증설계" {
		t.Fatalf("expected alias 인증설계, got %+v", doc.Aliases)
	}
}

func TestParseHeadinglessVirtualChunks(t *testing.T) {
	var lines []string
	for i := 0; i < 140; i++ {
		lines = append(lines, "This is a plain log line with enough content to test virtual chunking cleanly.")
	}
	doc := Parse("logs/raw.md", []byte(strings.Join(lines, "\n")))
	if len(doc.Sections) < 2 {
		t.Fatalf("expected headingless doc to split into virtual chunks, got %d", len(doc.Sections))
	}
	if doc.Sections[0].Slug != "part-1" || doc.Sections[1].Slug != "part-2" {
		t.Fatalf("unexpected virtual slugs: %q, %q", doc.Sections[0].Slug, doc.Sections[1].Slug)
	}
}

func TestParseLargeJSONTruncated(t *testing.T) {
	big := "[" + strings.Repeat(`{"id":1,"name":"item"},`, 15000) + `{"id":2}]`
	doc := Parse("data/huge.json", []byte(big))
	if !doc.TruncatedData {
		t.Fatalf("expected large json to be marked TruncatedData")
	}
	if len(doc.Sections) != 1 || doc.Sections[0].Slug != "preview" {
		t.Fatalf("expected single preview section, got %+v", doc.Sections)
	}
}

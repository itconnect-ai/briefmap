package store

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigTOMLAndImplicitMentionsAndSemanticHybridRRF(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "v03.db")

	// 1. Write custom .briefmap.toml (custom ignore_dir, archive_dir, extra_ext)
	tomlCfg := `
ignore_dirs = ["secret_generated"]
archive_dirs = ["legacy_specs"]
extra_exts = [".rst"]
enable_mentions = true
`
	writeTestFile(t, root, ".briefmap.toml", tomlCfg)
	writeTestFile(t, root, "secret_generated/skip.md", "# Should be ignored completely\n")
	writeTestFile(t, root, "legacy_specs/old.md", "# Old Spec\nArchived via custom archive_dirs.\n")
	writeTestFile(t, root, "notes/extra.rst", "Extra RST Title\n\nIndexed via extra_exts mentioning Startora Platform.\n")

	// 2. Unlinked docs that mention an unambiguous entity by title/alias (no [[wikilinks]]!)
	writeTestFile(t, root, "products/startora.md", "---\ntitle: Startora Platform\nstatus: active\naliases:\n  - 스타토라\n---\n# Startora Platform\nOur flagship automation engine.\n")
	writeTestFile(t, root, "reports/q4-review.md", "---\ntitle: Q4 Review\nstatus: active\n---\n# Q4 Review\n이번 분기 스타토라 고객 온보딩이 크게 늘었습니다.\n")
	writeTestFile(t, root, "security/login-policy.md", "---\ntitle: Sign-in Policy\nstatus: active\n---\n# Sign-in Policy\nUsers verify identity via passkeys and rotating session cookies.\n")

	st, err := Open(root, OpenOptions{ExplicitDB: dbPath})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	stats, err := st.Sync(false)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	// secret_generated/skip.md must be ignored; .rst must be indexed; 5 files total
	if stats.Added != 5 {
		t.Fatalf("expected 5 indexed files (excluding secret_generated, including .rst), got %+v", stats)
	}

	audit, err := st.Audit(10)
	if err != nil {
		t.Fatal(err)
	}
	if audit.ArchiveDocs != 1 {
		t.Fatalf("expected legacy_specs/old.md classified as archive via .briefmap.toml, got archive=%d", audit.ArchiveDocs)
	}
	if audit.ImplicitMentions < 2 {
		t.Fatalf("expected >=2 implicit MENTIONS edges (q4-review + extra.rst -> startora.md), got %d", audit.ImplicitMentions)
	}

	// Verify startora.md sees q4-review.md & extra.rst in MentionedBy (while explicit Backlinks stays 0!)
	lk, err := st.Links("products/startora.md", 1, false, 15)
	if err != nil {
		t.Fatal(err)
	}
	if len(lk.Backlinks) != 0 {
		t.Fatalf("expected 0 explicit backlinks, got %d", len(lk.Backlinks))
	}
	if len(lk.MentionedBy) < 2 {
		t.Fatalf("expected >=2 implicit MentionedBy docs, got %+v", lk.MentionedBy)
	}

	// 3. Test Opt-in Semantic Embedding + Hybrid RRF Search via mock Ollama HTTP server
	// Query "authentication" has ZERO lexical overlap with "Sign-in Policy / passkeys / cookies",
	// so semantic cosine similarity must surface security/login-policy.md!
	mockOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/embed" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		vecs := make([][]float32, len(req.Input))
		for i, text := range req.Input {
			low := strings.ToLower(text)
			switch {
			case strings.Contains(low, "authentication") || strings.Contains(low, "passkeys") || strings.Contains(low, "sign-in"):
				vecs[i] = []float32{1.0, 0.0, 0.0, 0.0}
			case strings.Contains(low, "startora") || strings.Contains(low, "스타토라"):
				vecs[i] = []float32{0.0, 1.0, 0.0, 0.0}
			default:
				vecs[i] = []float32{0.0, 0.0, 1.0, 0.0}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vecs})
	}))
	defer mockOllama.Close()

	embStats, err := st.Embed(context.Background(), EmbedOptions{
		Provider: "ollama",
		Endpoint: mockOllama.URL,
		Model:    "mock-bge-m3",
	})
	if err != nil {
		t.Fatalf("Embed failed: %v", err)
	}
	if embStats.Embedded < 4 || embStats.Dim != 4 {
		t.Fatalf("unexpected embed stats: %+v", embStats)
	}

	// Second embed call must skip all unchanged sections (incremental caching!)
	embStats2, err := st.Embed(context.Background(), EmbedOptions{
		Provider: "ollama",
		Endpoint: mockOllama.URL,
		Model:    "mock-bge-m3",
	})
	if err != nil {
		t.Fatalf("second Embed failed: %v", err)
	}
	if embStats2.Embedded != 0 || embStats2.Skipped != embStats.Embedded {
		t.Fatalf("expected full cache hit on second embed, got %+v", embStats2)
	}

	// Lexical-only search for "authentication" returns 0 hits
	lexOnly, err := st.Search(SearchOptions{Query: "authentication"})
	if err != nil {
		t.Fatal(err)
	}
	if len(lexOnly.Hits) != 0 {
		t.Fatalf("expected 0 lexical-only hits for synonym query, got %d", len(lexOnly.Hits))
	}

	// Hybrid --semantic search MUST find security/login-policy.md via cosine RRF!
	hyb, err := st.Search(SearchOptions{
		Query:            "authentication",
		Semantic:         true,
		SemanticProvider: "ollama",
		SemanticEndpoint: mockOllama.URL,
		SemanticModel:    "mock-bge-m3",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hyb.Hits) == 0 || hyb.Hits[0].RelPath != "security/login-policy.md" {
		t.Fatalf("expected semantic hybrid search to surface security/login-policy.md, got: %+v (note=%s)", hyb.Hits, hyb.SemanticNote)
	}
}

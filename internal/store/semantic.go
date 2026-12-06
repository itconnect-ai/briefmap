package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/itconnect-ai/briefmap/internal/semantic"
	"github.com/itconnect-ai/briefmap/internal/tokens"
)

// EmbedOptions configures incremental section embedding for Layer-2 semantic search.
type EmbedOptions struct {
	Provider   string
	Endpoint   string
	Model      string
	APIKeyEnv  string
	BatchSize  int
	Limit      int  // Optional cap on number of sections to embed in one run (0 = all pending)
	Force      bool // Re-embed all active sections regardless of cached section_hash
	OnProgress func(done, total int)
}

// EmbedStats summarizes an incremental semantic embedding run.
type EmbedStats struct {
	Provider            string `json:"provider"`
	Endpoint            string `json:"endpoint"`
	Model               string `json:"model"`
	TotalActiveSections int    `json:"total_active_sections"`
	Embedded            int    `json:"embedded"`
	Skipped             int    `json:"skipped"`
	Dim                 int    `json:"dim"`
	DurationMs          int64  `json:"duration_ms"`
}

type semHit struct {
	sectionID int64
	docID     int64
	body      string
	sim       float32
}

func (s *Store) resolveSemanticClient(provider, endpoint, model, apiKeyEnv string, timeout time.Duration) *semantic.Client {
	cfg := s.Config.Semantic
	if provider == "" {
		provider = cfg.Provider
	}
	if endpoint == "" {
		endpoint = cfg.Endpoint
	}
	if model == "" {
		model = cfg.Model
	}
	if apiKeyEnv == "" {
		apiKeyEnv = cfg.APIKeyEnv
	}
	return semantic.NewClient(provider, endpoint, model, apiKeyEnv, timeout)
}

// Embed incrementally embeds active canonical sections whose (model, section_hash) are not yet cached.
func (s *Store) Embed(ctx context.Context, opts EmbedOptions) (*EmbedStats, error) {
	start := time.Now()
	client := s.resolveSemanticClient(opts.Provider, opts.Endpoint, opts.Model, opts.APIKeyEnv, 60*time.Second)
	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = s.Config.Semantic.BatchSize
	}
	if batchSize <= 0 {
		batchSize = 32
	}

	type pendingSec struct {
		sectionID   int64
		docID       int64
		sectionHash string
		text        string
	}

	// Load existing embeddings for this model
	existing := map[int64]string{}
	if !opts.Force {
		erows, err := s.DB.Query(`SELECT section_id, section_hash FROM section_embeddings WHERE model = ?`, client.Model)
		if err == nil {
			for erows.Next() {
				var sid int64
				var sh string
				if err := erows.Scan(&sid, &sh); err == nil {
					existing[sid] = sh
				}
			}
			erows.Close()
		}
	}

	// Collect active canonical sections
	rows, err := s.DB.Query(`
		SELECT s.id, s.doc_id, s.section_hash, d.title, s.heading, f.body
		FROM sections s
		JOIN documents d ON d.id = s.doc_id
		JOIN fts_word f ON f.section_id = s.id
		WHERE d.tier = 'active' AND d.canonical_doc_id IS NULL
		ORDER BY d.mtime_ns DESC, s.ord ASC`)
	if err != nil {
		return nil, err
	}

	stats := &EmbedStats{
		Provider: client.Provider,
		Endpoint: client.Endpoint,
		Model:    client.Model,
	}
	var pending []pendingSec
	for rows.Next() {
		var ps pendingSec
		var title, heading, body string
		if err := rows.Scan(&ps.sectionID, &ps.docID, &ps.sectionHash, &title, &heading, &body); err != nil {
			continue
		}
		stats.TotalActiveSections++
		if !opts.Force && existing[ps.sectionID] == ps.sectionHash {
			stats.Skipped++
			continue
		}
		combined := strings.TrimSpace(title + "\n" + heading + "\n" + body)
		if combined == "" {
			stats.Skipped++
			continue
		}
		// Cap input text cleanly so embedding models with 512-8192 token windows never reject oversized sections
		ps.text = tokens.TruncateRunes(combined, 1800)
		pending = append(pending, ps)
		if opts.Limit > 0 && len(pending) >= opts.Limit {
			break
		}
	}
	rows.Close()

	if len(pending) == 0 {
		stats.DurationMs = time.Since(start).Milliseconds()
		return stats, nil
	}

	// Process in batches, committing per batch so progress is durable
	for i := 0; i < len(pending); i += batchSize {
		end := i + batchSize
		if end > len(pending) {
			end = len(pending)
		}
		batch := pending[i:end]
		inputs := make([]string, len(batch))
		for j, ps := range batch {
			inputs[j] = ps.text
		}

		vecs, err := client.EmbedBatch(ctx, inputs)
		if err != nil {
			return stats, fmt.Errorf("embed batch %d-%d: %w", i, end, err)
		}

		tx, err := s.DB.Begin()
		if err != nil {
			return stats, err
		}
		stmt, err := tx.Prepare(`
			INSERT INTO section_embeddings(section_id, doc_id, model, section_hash, dim, vec)
			VALUES(?, ?, ?, ?, ?, ?)
			ON CONFLICT(section_id) DO UPDATE SET
				model=excluded.model,
				section_hash=excluded.section_hash,
				dim=excluded.dim,
				vec=excluded.vec`)
		if err != nil {
			_ = tx.Rollback()
			return stats, err
		}
		for j, ps := range batch {
			v := vecs[j]
			if len(v) == 0 {
				continue
			}
			stats.Dim = len(v)
			if _, err := stmt.Exec(ps.sectionID, ps.docID, client.Model, ps.sectionHash, len(v), semantic.EncodeVec(v)); err != nil {
				stmt.Close()
				_ = tx.Rollback()
				return stats, err
			}
			stats.Embedded++
		}
		stmt.Close()
		if err := tx.Commit(); err != nil {
			return stats, err
		}
		if opts.OnProgress != nil {
			opts.OnProgress(stats.Embedded, len(pending))
		}
	}

	stats.DurationMs = time.Since(start).Milliseconds()
	return stats, nil
}

// semanticSearch embeds query and computes cosine similarity against filtered cached embeddings.
// Never hard-fails Search; returns a descriptive fallback note if unavailable.
func (s *Store) semanticSearch(query string, opts SearchOptions, filterSQL string, filterArgs []any) ([]semHit, string) {
	model := opts.SemanticModel
	if model == "" && s.Config != nil {
		model = s.Config.Semantic.Model
	}

	// Verify we actually have embeddings stored (and auto-pick stored model if default has 0 rows)
	var cnt int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM section_embeddings WHERE model = ?`, model).Scan(&cnt)
	if cnt == 0 {
		var altModel string
		if err := s.DB.QueryRow(`SELECT model, COUNT(*) AS c FROM section_embeddings GROUP BY model ORDER BY c DESC LIMIT 1`).Scan(&altModel, &cnt); err == nil && cnt > 0 && opts.SemanticModel == "" {
			model = altModel
		}
	}
	if cnt == 0 {
		return nil, "semantic: no cached embeddings (run `briefmap embed` first); using lexical+graph"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	client := s.resolveSemanticClient(opts.SemanticProvider, opts.SemanticEndpoint, model, "", 6*time.Second)
	vecs, err := client.EmbedBatch(ctx, []string{query})
	if err != nil || len(vecs) == 0 || len(vecs[0]) == 0 {
		return nil, fmt.Sprintf("semantic: provider %s (%s) unavailable; fell back to lexical+graph", client.Provider, client.Endpoint)
	}
	qVec := vecs[0]

	args := append([]any{model}, filterArgs...)
	rows, err := s.DB.Query(`
		SELECT e.section_id, e.doc_id, e.vec, f.body
		FROM section_embeddings e
		JOIN documents d ON d.id = e.doc_id
		JOIN fts_word f ON f.section_id = e.section_id
		WHERE e.model = ? `+filterSQL, args...)
	if err != nil {
		return nil, ""
	}
	defer rows.Close()

	var hits []semHit
	for rows.Next() {
		var sid, did int64
		var blob []byte
		var body string
		if err := rows.Scan(&sid, &did, &blob, &body); err != nil {
			continue
		}
		sim := semantic.DotBytes(qVec, blob)
		if sim >= 0.25 {
			hits = append(hits, semHit{sectionID: sid, docID: did, body: body, sim: sim})
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].sim > hits[j].sim })
	if len(hits) > 60 {
		hits = hits[:60]
	}
	return hits, fmt.Sprintf("semantic:%s (%d vecs scanned)", model, cnt)
}

package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/itconnect-ai/briefmap/internal/config"
	_ "modernc.org/sqlite"
)

const SchemaVersion = "4"

// OpenOptions configures where and how the index database is stored.
type OpenOptions struct {
	LocalIndex bool   // Store DB inside <root>/.briefmap/index.db instead of OS cache dir
	ExplicitDB string // Override DB path directly
}

// Store wraps the SQLite graph + Dual FTS5 + optional vector index for a single workspace root.
type Store struct {
	RootDir string
	DBPath  string
	Config  *config.Config
	DB      *sql.DB
}

// ResolvePaths computes the canonical workspace root and zero-pollution DB path.
func ResolvePaths(rootDir string, opts OpenOptions) (rootAbs, dbPath string, err error) {
	if rootDir == "" {
		rootDir = "."
	}
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return "", "", fmt.Errorf("resolve root dir: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", "", fmt.Errorf("stat root dir %q: %w", abs, err)
	}
	if !info.IsDir() {
		return "", "", fmt.Errorf("root path %q is not a directory", abs)
	}

	if opts.ExplicitDB != "" {
		return abs, opts.ExplicitDB, nil
	}
	if opts.LocalIndex {
		localDir := filepath.Join(abs, ".briefmap")
		if err := os.MkdirAll(localDir, 0o755); err != nil {
			return "", "", fmt.Errorf("create local index dir: %w", err)
		}
		giPath := filepath.Join(localDir, ".gitignore")
		if _, err := os.Stat(giPath); os.IsNotExist(err) {
			_ = os.WriteFile(giPath, []byte("*\n"), 0o644)
		}
		return abs, filepath.Join(localDir, "index.db"), nil
	}

	cacheBase, err := os.UserCacheDir()
	if err != nil || cacheBase == "" {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", "", fmt.Errorf("resolve user cache dir: %w", err)
		}
		cacheBase = filepath.Join(home, ".cache")
	}

	normForHash := abs
	if runtime.GOOS == "windows" {
		normForHash = strings.ToLower(normForHash)
	}
	sum := sha256.Sum256([]byte(normForHash))
	wsHash := hex.EncodeToString(sum[:8])
	wsDir := filepath.Join(cacheBase, "briefmap", "workspaces", wsHash)
	return abs, filepath.Join(wsDir, "index.db"), nil
}

// UsageLogPath returns the companion JSONL telemetry log path next to index.db.
func (s *Store) UsageLogPath() string {
	return filepath.Join(filepath.Dir(s.DBPath), "usage.jsonl")
}

// Open initializes or opens the SQLite index database for rootDir.
func Open(rootDir string, opts OpenOptions) (*Store, error) {
	rootAbs, dbPath, err := ResolvePaths(rootDir, opts)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create db directory: %w", err)
	}

	cfg, _, err := config.Load(rootAbs)
	if err != nil {
		return nil, err
	}

	dsn := dbPath + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-32000)&_pragma=wal_autocheckpoint(1000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", dbPath, err)
	}
	db.SetMaxOpenConns(1)

	st := &Store{
		RootDir: rootAbs,
		DBPath:  dbPath,
		Config:  cfg,
		DB:      db,
	}
	if err := st.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return st, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.DB == nil {
		return nil
	}
	return s.DB.Close()
}

func (s *Store) initSchema() error {
	// Fast read-only check first: when schema_version already matches, perform ZERO writes
	// on Open() so concurrent CLI/MCP readers never contend for a write lock in SQLite WAL mode.
	var curVer string
	if err := s.DB.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&curVer); err == nil && curVer == SchemaVersion {
		return nil
	}

	if _, err := s.DB.Exec(`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("create meta table: %w", err)
	}

	err := s.DB.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&curVer)
	if err == nil && curVer != SchemaVersion {
		if err := s.dropDataTables(); err != nil {
			return err
		}
	}

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS documents (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			rel_path TEXT UNIQUE NOT NULL,
			dir_path TEXT NOT NULL,
			stem TEXT NOT NULL,
			ext TEXT NOT NULL,
			title TEXT NOT NULL,
			content_hash TEXT NOT NULL,
			size_bytes INTEGER NOT NULL,
			line_count INTEGER NOT NULL,
			est_tokens INTEGER NOT NULL,
			mtime_ns INTEGER NOT NULL,
			tier TEXT NOT NULL DEFAULT 'active',
			canonical_doc_id INTEGER,
			summary TEXT NOT NULL DEFAULT '',
			frontmatter_json TEXT NOT NULL DEFAULT '{}',
			aliases_json TEXT NOT NULL DEFAULT '[]',
			rev INTEGER NOT NULL DEFAULT 1
		)`,
		`CREATE INDEX IF NOT EXISTS idx_docs_dir ON documents(dir_path)`,
		`CREATE INDEX IF NOT EXISTS idx_docs_stem ON documents(stem)`,
		`CREATE INDEX IF NOT EXISTS idx_docs_hash ON documents(content_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_docs_tier_mtime ON documents(tier, mtime_ns DESC)`,

		`CREATE TABLE IF NOT EXISTS doc_meta (
			doc_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			key TEXT NOT NULL,
			value TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_doc_meta_kv ON doc_meta(key, value)`,
		`CREATE INDEX IF NOT EXISTS idx_doc_meta_doc ON doc_meta(doc_id)`,

		`CREATE TABLE IF NOT EXISTS sections (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			doc_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			ord INTEGER NOT NULL,
			parent_ord INTEGER NOT NULL DEFAULT -1,
			slug TEXT NOT NULL,
			heading TEXT NOT NULL,
			level INTEGER NOT NULL,
			start_line INTEGER NOT NULL,
			body_end_line INTEGER NOT NULL,
			end_line INTEGER NOT NULL,
			own_tokens INTEGER NOT NULL,
			subtree_tokens INTEGER NOT NULL,
			section_hash TEXT NOT NULL,
			latest_date TEXT NOT NULL DEFAULT '',
			entry_count INTEGER NOT NULL DEFAULT 0,
			UNIQUE(doc_id, slug)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sections_doc ON sections(doc_id, ord)`,
		`CREATE INDEX IF NOT EXISTS idx_sections_tokens ON sections(subtree_tokens DESC)`,

		`CREATE TABLE IF NOT EXISTS links (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			src_doc_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			src_section_ord INTEGER NOT NULL DEFAULT -1,
			raw_target TEXT NOT NULL,
			target_anchor TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			context_snippet TEXT NOT NULL DEFAULT '',
			dst_doc_id INTEGER REFERENCES documents(id) ON DELETE SET NULL,
			resolved INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_links_src ON links(src_doc_id)`,
		`CREATE INDEX IF NOT EXISTS idx_links_dst ON links(dst_doc_id)`,

		`CREATE TABLE IF NOT EXISTS tags (
			doc_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			section_ord INTEGER NOT NULL DEFAULT -1,
			tag TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_tags_tag ON tags(tag)`,
		`CREATE INDEX IF NOT EXISTS idx_tags_doc ON tags(doc_id)`,

		`CREATE TABLE IF NOT EXISTS revisions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			rev INTEGER NOT NULL,
			ts_unix INTEGER NOT NULL,
			rel_path TEXT NOT NULL,
			action TEXT NOT NULL,
			est_tokens INTEGER NOT NULL,
			delta_tokens INTEGER NOT NULL,
			changed_headings TEXT NOT NULL DEFAULT '[]'
		)`,
		`CREATE INDEX IF NOT EXISTS idx_revisions_rev ON revisions(rev)`,

		// Dual FTS5 tables:
		// 1) fts_word (unicode61) for English word-level BM25 & Korean prefix stems
		`CREATE VIRTUAL TABLE IF NOT EXISTS fts_word USING fts5(
			section_id UNINDEXED,
			doc_id UNINDEXED,
			title,
			heading,
			body,
			tokenize='unicode61 remove_diacritics 2'
		)`,
		// 2) fts_trigram (trigram) for CJK/Korean compound words and substring recall
		`CREATE VIRTUAL TABLE IF NOT EXISTS fts_trigram USING fts5(
			section_id UNINDEXED,
			doc_id UNINDEXED,
			title,
			heading,
			body,
			tokenize='trigram'
		)`,

		// Opt-in Layer-2 semantic embeddings (packed L2-normalized float32 blobs)
		`CREATE TABLE IF NOT EXISTS section_embeddings (
			section_id INTEGER PRIMARY KEY REFERENCES sections(id) ON DELETE CASCADE,
			doc_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
			model TEXT NOT NULL,
			section_hash TEXT NOT NULL,
			dim INTEGER NOT NULL,
			vec BLOB NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sec_emb_model ON section_embeddings(model)`,
		`CREATE INDEX IF NOT EXISTS idx_sec_emb_doc ON section_embeddings(doc_id)`,
	}

	for _, stmt := range stmts {
		if _, err := s.DB.Exec(stmt); err != nil {
			return fmt.Errorf("init schema statement failed: %w\nSQL: %s", err, stmt)
		}
	}

	if _, err := s.DB.Exec(`INSERT INTO meta(key, value) VALUES('schema_version', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, SchemaVersion); err != nil {
		return err
	}
	if _, err := s.DB.Exec(`INSERT INTO meta(key, value) VALUES('root_path', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, s.RootDir); err != nil {
		return err
	}
	if _, err := s.DB.Exec(`INSERT OR IGNORE INTO meta(key, value) VALUES('current_rev', '0')`); err != nil {
		return err
	}
	return nil
}

func (s *Store) dropDataTables() error {
	drops := []string{
		`DROP TABLE IF EXISTS section_embeddings`,
		`DROP TABLE IF EXISTS fts_trigram`,
		`DROP TABLE IF EXISTS fts_word`,
		`DROP TABLE IF EXISTS revisions`,
		`DROP TABLE IF EXISTS tags`,
		`DROP TABLE IF EXISTS links`,
		`DROP TABLE IF EXISTS sections`,
		`DROP TABLE IF EXISTS doc_meta`,
		`DROP TABLE IF EXISTS documents`,
	}
	for _, d := range drops {
		if _, err := s.DB.Exec(d); err != nil {
			return err
		}
	}
	return nil
}

// CurrentRev returns the workspace's monotonic index revision counter.
func (s *Store) CurrentRev() int64 {
	var raw string
	if err := s.DB.QueryRow(`SELECT value FROM meta WHERE key = 'current_rev'`).Scan(&raw); err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(raw, 10, 64)
	return n
}

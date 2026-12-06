package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const FileName = ".briefmap.toml"

// SemanticConfig configures the optional Layer-2 semantic embedding & hybrid RRF search.
type SemanticConfig struct {
	Enabled   bool   `toml:"enabled" json:"enabled"`
	Provider  string `toml:"provider" json:"provider"`       // "ollama" (default) or "openai"
	Endpoint  string `toml:"endpoint" json:"endpoint"`       // e.g. "http://127.0.0.1:11434" or "https://api.openai.com"
	Model     string `toml:"model" json:"model"`             // e.g. "bge-m3", "nomic-embed-text", "text-embedding-3-small"
	APIKeyEnv string `toml:"api_key_env" json:"api_key_env"` // Env var holding Bearer token for OpenAI-compatible endpoints
	BatchSize int    `toml:"batch_size" json:"batch_size"`
}

// Config holds optional workspace-level overrides loaded from .briefmap.toml.
type Config struct {
	IgnoreDirs      []string       `toml:"ignore_dirs" json:"ignore_dirs,omitempty"`
	ArchiveDirs     []string       `toml:"archive_dirs" json:"archive_dirs,omitempty"`
	ArchiveStatuses []string       `toml:"archive_statuses" json:"archive_statuses,omitempty"`
	ExtraExts       []string       `toml:"extra_exts" json:"extra_exts,omitempty"`
	MaxFileMB       int            `toml:"max_file_mb" json:"max_file_mb,omitempty"`
	EnableMentions  *bool          `toml:"enable_mentions" json:"enable_mentions,omitempty"`
	Semantic        SemanticConfig `toml:"semantic" json:"semantic"`
}

// Default returns zero-config defaults when .briefmap.toml is absent.
func Default() *Config {
	t := true
	return &Config{
		MaxFileMB:      4,
		EnableMentions: &t,
		Semantic: SemanticConfig{
			Enabled:   false,
			Provider:  "ollama",
			Endpoint:  "http://127.0.0.1:11434",
			Model:     "nomic-embed-text",
			APIKeyEnv: "OPENAI_API_KEY",
			BatchSize: 32,
		},
	}
}

// Load reads <rootDir>/.briefmap.toml if present, otherwise returns Default().
func Load(rootDir string) (*Config, bool, error) {
	cfg := Default()
	path := filepath.Join(rootDir, FileName)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return cfg, false, nil
	}
	if _, err := toml.DecodeFile(path, cfg); err != nil {
		return nil, true, fmt.Errorf("parse %s: %w", FileName, err)
	}
	cfg.normalize()
	return cfg, true, nil
}

func (c *Config) normalize() {
	if c.MaxFileMB <= 0 {
		c.MaxFileMB = 4
	}
	if c.EnableMentions == nil {
		t := true
		c.EnableMentions = &t
	}
	if c.Semantic.Provider == "" {
		c.Semantic.Provider = "ollama"
	}
	c.Semantic.Provider = strings.ToLower(strings.TrimSpace(c.Semantic.Provider))
	if c.Semantic.Endpoint == "" {
		if c.Semantic.Provider == "openai" {
			c.Semantic.Endpoint = "https://api.openai.com"
		} else {
			c.Semantic.Endpoint = "http://127.0.0.1:11434"
		}
	}
	c.Semantic.Endpoint = strings.TrimRight(c.Semantic.Endpoint, "/")
	if c.Semantic.Model == "" {
		if c.Semantic.Provider == "openai" {
			c.Semantic.Model = "text-embedding-3-small"
		} else {
			c.Semantic.Model = "nomic-embed-text"
		}
	}
	if c.Semantic.BatchSize <= 0 {
		c.Semantic.BatchSize = 32
	}
	for i, ext := range c.ExtraExts {
		ext = strings.ToLower(strings.TrimSpace(ext))
		if ext != "" && !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		c.ExtraExts[i] = ext
	}
}

// MentionsEnabled reports whether deterministic implicit entity graph extraction is enabled.
func (c *Config) MentionsEnabled() bool {
	if c == nil || c.EnableMentions == nil {
		return true
	}
	return *c.EnableMentions
}

// MaxFileBytes returns the maximum text file size in bytes.
func (c *Config) MaxFileBytes() int64 {
	if c == nil || c.MaxFileMB <= 0 {
		return 4 * 1024 * 1024
	}
	return int64(c.MaxFileMB) * 1024 * 1024
}

// StarterTOML returns a commented template for `briefmap init`.
func StarterTOML() string {
	return `# briefmap optional project configuration
# Delete this file at any time to revert to zero-config defaults.

# Extra directory basenames to skip completely during indexing and watching
ignore_dirs = []

# Extra directory path substrings to classify as archive tier (hidden from default search)
archive_dirs = []

# Extra YAML frontmatter status values to classify as archive tier
archive_statuses = []

# Additional plain-text file extensions to index (e.g. [".rst", ".adoc", ".org"])
extra_exts = []

# Maximum single text file size to index in MB (default: 4)
max_file_mb = 4

# Enable deterministic implicit entity graph (MENTIONS) linking unlinked notes by title/alias
enable_mentions = true

[semantic]
# Opt-in Layer-2 hybrid semantic search (off by default to keep indexing zero-model)
enabled = false
provider = "ollama"                    # "ollama" or "openai" (any OpenAI-compatible endpoint)
endpoint = "http://127.0.0.1:11434"
model = "bge-m3"                       # multilingual EN+KO: "bge-m3"; English: "nomic-embed-text"
api_key_env = "OPENAI_API_KEY"         # used only for provider = "openai"
batch_size = 32
`
}

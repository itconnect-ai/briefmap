package store

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/itconnect-ai/briefmap/internal/parser"
	"github.com/itconnect-ai/briefmap/internal/tokens"
)

// PatchOptions controls safe, hash-verified section editing.
type PatchOptions struct {
	Target       string // "path/to/doc.md#slug" or "path/to/doc.md"
	ExpectedHash string // Must match current on-disk section_hash unless Force is true
	Mode         string // "replace" or "append" (default: "replace")
	Shallow      bool   // Only replace/append to direct section body before child headings
	Content      string // Replacement or appended text
	Force        bool   // Skip expected_hash verification
}

// PatchResult reports the outcome of a verified section edit.
type PatchResult struct {
	RelPath     string `json:"rel_path"`
	Slug        string `json:"slug,omitempty"`
	Mode        string `json:"mode"`
	Rev         int64  `json:"rev"`
	OldHash     string `json:"old_hash"`
	NewHash     string `json:"new_hash"`
	OldTokens   int    `json:"old_tokens"`
	NewTokens   int    `json:"new_tokens"`
	DeltaTokens int    `json:"delta_tokens"`
	StartLine   int    `json:"start_line"`
	EndLine     int    `json:"end_line"`
}

// Patch safely modifies a single section (or appends to a doc/section) using optimistic concurrency.
func (s *Store) Patch(opts PatchOptions) (*PatchResult, error) {
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = "replace"
	}
	if mode != "replace" && mode != "append" {
		return nil, fmt.Errorf("invalid patch mode %q (expected replace or append)", opts.Mode)
	}
	if !opts.Force && strings.TrimSpace(opts.ExpectedHash) == "" {
		return nil, fmt.Errorf("expected_hash is required for safe patching (read the target first or pass --force)")
	}

	// Resolve doc#slug
	docRef := opts.Target
	secSlug := ""
	var relPath string
	var err error
	if idx := strings.LastIndex(opts.Target, "#"); idx > 0 {
		left := strings.TrimSpace(opts.Target[:idx])
		right := strings.TrimSpace(opts.Target[idx+1:])
		if _, rp, rerr := s.ResolveDoc(left); rerr == nil {
			relPath = rp
			docRef = left
			secSlug = right
		} else {
			_, relPath, err = s.ResolveDoc(opts.Target)
		}
	} else {
		_, relPath, err = s.ResolveDoc(docRef)
	}
	if err != nil {
		return nil, err
	}

	absPath := filepath.Join(s.RootDir, filepath.FromSlash(relPath))
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", relPath, err)
	}

	// Detect original newline style
	eol := "\n"
	if strings.Contains(string(raw), "\r\n") {
		eol = "\r\n"
	}

	// Parse fresh on-disk content directly so conflict check is authoritative
	fresh := parser.Parse(relPath, raw)
	normText := strings.ReplaceAll(string(raw), "\r\n", "\n")
	normText = strings.ReplaceAll(normText, "\r", "\n")
	lines := strings.Split(normText, "\n")

	startLine := 1
	endLine := len(lines)
	currentHash := ""
	matchedSlug := ""
	oldTok := fresh.EstTokens

	if secSlug != "" {
		var found *parser.Section
		for i := range fresh.Sections {
			sec := &fresh.Sections[i]
			if strings.EqualFold(sec.Slug, secSlug) || strings.EqualFold(sec.Heading, secSlug) {
				found = sec
				break
			}
		}
		if found == nil {
			return nil, fmt.Errorf("section %q not found on disk in %s", secSlug, relPath)
		}
		matchedSlug = found.Slug
		startLine = found.StartLine
		if opts.Shallow {
			endLine = found.BodyEndLine
		} else {
			endLine = found.EndLine
		}
		currentHash = found.SectionHash
		oldTok = found.SubtreeTokens
		if opts.Shallow {
			oldTok = found.OwnTokens
		}
	} else {
		h := sha256.Sum256([]byte(normText))
		currentHash = hex.EncodeToString(h[:8])
	}

	if !opts.Force && !strings.EqualFold(strings.TrimSpace(opts.ExpectedHash), currentHash) {
		ref := relPath
		if matchedSlug != "" {
			ref += "#" + matchedSlug
		}
		return nil, fmt.Errorf("conflict: %s changed on disk (expected hash %s, current hash %s) — re-read before patching",
			ref, opts.ExpectedHash, currentHash)
	}

	// Prepare replacement/append lines
	patchContent := strings.ReplaceAll(opts.Content, "\r\n", "\n")
	patchContent = strings.ReplaceAll(patchContent, "\r", "\n")
	patchContent = strings.TrimRight(patchContent, "\n")
	patchLines := strings.Split(patchContent, "\n")

	if startLine < 1 {
		startLine = 1
	}
	if endLine > len(lines) {
		endLine = len(lines)
	}

	var updated []string
	var newStart, newEnd int

	if mode == "replace" {
		updated = append(updated, lines[:startLine-1]...)
		updated = append(updated, patchLines...)
		updated = append(updated, lines[endLine:]...)
		newStart = startLine
		newEnd = startLine + len(patchLines) - 1
	} else {
		// Append cleanly at the end of the target section (before trailing blank lines if appending inside a section)
		insertAt := endLine
		for insertAt > startLine && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
		updated = append(updated, lines[:insertAt]...)
		updated = append(updated, patchLines...)
		updated = append(updated, lines[insertAt:]...)
		newStart = startLine
		newEnd = endLine + len(patchLines)
	}

	outBytes := []byte(strings.Join(updated, eol))
	if err := writeFileAtomic(absPath, outBytes); err != nil {
		return nil, fmt.Errorf("write %s: %w", relPath, err)
	}

	// Re-sync immediately so index, revisions, and new hash reflect the edit
	stats, err := s.Sync(false)
	if err != nil {
		return nil, fmt.Errorf("sync after patch: %w", err)
	}

	// Compute new section hash & tokens
	reParsed := parser.Parse(relPath, outBytes)
	newHash := ""
	newTok := reParsed.EstTokens
	if matchedSlug != "" {
		for _, sec := range reParsed.Sections {
			if sec.Slug == matchedSlug {
				newHash = sec.SectionHash
				newTok = sec.SubtreeTokens
				if opts.Shallow {
					newTok = sec.OwnTokens
				}
				break
			}
		}
	}
	if newHash == "" {
		h := sha256.Sum256([]byte(strings.Join(updated, "\n")))
		newHash = hex.EncodeToString(h[:8])
		newTok = tokens.Estimate(strings.Join(updated[newStart-1:min(newEnd, len(updated))], "\n"))
	}

	return &PatchResult{
		RelPath:     relPath,
		Slug:        matchedSlug,
		Mode:        mode,
		Rev:         stats.Rev,
		OldHash:     currentHash,
		NewHash:     newHash,
		OldTokens:   oldTok,
		NewTokens:   newTok,
		DeltaTokens: newTok - oldTok,
		StartLine:   newStart,
		EndLine:     newEnd,
	}, nil
}

func writeFileAtomic(absPath string, data []byte) error {
	dir := filepath.Dir(absPath)
	tmp, err := os.CreateTemp(dir, ".briefmap-tmp-*")
	if err != nil {
		return os.WriteFile(absPath, data, 0o644)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, absPath); err != nil {
		_ = os.Remove(tmpName)
		// Fallback direct overwrite on Windows if target is briefly held by editor/sync client
		return os.WriteFile(absPath, data, 0o644)
	}
	return nil
}

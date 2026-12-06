package store

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type sectionSpan struct {
	slug        string
	heading     string
	startLine   int
	bodyEndLine int
	endLine     int
}

var reGitHunk = regexp.MustCompile(`(?m)^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// findNearestGitRoot walks upward from fileDir (stopping at workspaceRoot) to locate a .git directory/file.
func findNearestGitRoot(workspaceRoot, relPath string, cache map[string]string) string {
	dir := filepath.Dir(filepath.Join(workspaceRoot, filepath.FromSlash(relPath)))
	if cached, ok := cache[dir]; ok {
		return cached
	}
	cur := dir
	wsAbs := filepath.Clean(workspaceRoot)
	found := ""
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			found = cur
			break
		}
		if strings.EqualFold(filepath.Clean(cur), wsAbs) {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	cache[dir] = found
	return found
}

// detectGitChangedSections maps recent git diff / last-commit hunks for relPath onto indexed sections.
func detectGitChangedSections(workspaceRoot, relPath string, spans []sectionSpan, gitCache map[string]string) []string {
	if len(spans) == 0 {
		return nil
	}
	gitRoot := findNearestGitRoot(workspaceRoot, relPath, gitCache)
	if gitRoot == "" {
		return nil
	}
	fullPath := filepath.Join(workspaceRoot, filepath.FromSlash(relPath))
	repoRel, err := filepath.Rel(gitRoot, fullPath)
	if err != nil {
		return nil
	}
	repoRel = filepath.ToSlash(repoRel)

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	// Try uncommitted working-tree diff first; fall back to most recent commit diff for this file.
	diffOut, err := exec.CommandContext(ctx, "git", "-C", gitRoot, "diff", "--unified=0", "--", repoRel).Output()
	if err != nil || len(strings.TrimSpace(string(diffOut))) == 0 {
		diffOut, err = exec.CommandContext(ctx, "git", "-C", gitRoot, "log", "-n", "1", "-p", "--unified=0", "--", repoRel).Output()
		if err != nil || len(strings.TrimSpace(string(diffOut))) == 0 {
			return nil
		}
	}

	matches := reGitHunk.FindAllStringSubmatch(string(diffOut), -1)
	if len(matches) == 0 {
		return nil
	}

	var changed []string
	seen := map[string]bool{}
	for _, m := range matches {
		startLn, _ := strconv.Atoi(m[1])
		cnt := 1
		if m[2] != "" {
			if c, cerr := strconv.Atoi(m[2]); cerr == nil && c > 0 {
				cnt = c
			}
		}
		endLn := startLn + cnt - 1
		for _, sp := range spans {
			if sp.startLine <= endLn && sp.bodyEndLine >= startLn {
				label := "~" + sp.heading
				if !seen[label] {
					seen[label] = true
					changed = append(changed, label)
				}
			}
		}
		if len(changed) >= 6 {
			break
		}
	}
	return changed
}

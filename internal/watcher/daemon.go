package watcher

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/itconnect-ai/briefmap/internal/store"
)

// StartDetached starts a background watcher daemon for st.RootDir if not already running.
func StartDetached(exePath string, st *store.Store, extraArgs []string) (*State, bool, error) {
	if existing, alive := ReadState(st); alive {
		return existing, false, nil
	}
	if err := os.MkdirAll(filepath.Dir(st.DBPath), 0o755); err != nil {
		return nil, false, err
	}

	logFile, err := os.OpenFile(LogPath(st), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, false, fmt.Errorf("open daemon log: %w", err)
	}
	defer logFile.Close()

	args := append([]string{"watch", "--dir", st.RootDir, "--write-state"}, extraArgs...)
	cmd := exec.Command(exePath, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	configureDetached(cmd)

	if err := cmd.Start(); err != nil {
		return nil, false, fmt.Errorf("start background watcher: %w", err)
	}
	_ = cmd.Process.Release()

	// Wait up to 4 seconds for initial sync + daemon.json registration
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if s, alive := ReadState(st); alive {
			return s, true, nil
		}
		time.Sleep(120 * time.Millisecond)
	}

	// Still starting (e.g. cold index on huge folder)
	return &State{
		PID:       cmd.Process.Pid,
		RootDir:   st.RootDir,
		DBPath:    st.DBPath,
		StartedAt: time.Now().UTC().Format(time.RFC3339),
		Alive:     processAlive(cmd.Process.Pid),
	}, true, nil
}

// Stop terminates a running background watcher daemon for st.RootDir.
func Stop(st *store.Store) (*State, bool, error) {
	s, alive := ReadState(st)
	if s == nil {
		return nil, false, nil
	}
	if !alive {
		_ = os.Remove(StatePath(st))
		return s, false, nil
	}
	proc, err := os.FindProcess(s.PID)
	if err != nil {
		return s, false, err
	}
	if err := proc.Kill(); err != nil {
		return s, false, fmt.Errorf("stop pid %d: %w", s.PID, err)
	}
	_ = os.Remove(StatePath(st))
	s.Alive = false
	return s, true, nil
}

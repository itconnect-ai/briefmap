package watcher

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/itconnect-ai/briefmap/internal/store"
)

// Options configures the real-time workspace file watcher.
type Options struct {
	Debounce    time.Duration
	WriteState  bool // Persist daemon.json state/PID alongside index.db
	OnSync      func(stats *store.SyncStats, err error)
	OnReady     func(watchedDirs int, rev int64)
}

// State records live watcher/daemon status next to the workspace SQLite DB.
type State struct {
	PID         int    `json:"pid"`
	RootDir     string `json:"root_dir"`
	DBPath      string `json:"db_path"`
	StartedAt   string `json:"started_at"`
	LastSyncAt  string `json:"last_sync_at"`
	Rev         int64  `json:"rev"`
	WatchedDirs int    `json:"watched_dirs"`
	Alive       bool   `json:"alive"`
}

// StatePath returns the daemon.json path for a workspace store.
func StatePath(st *store.Store) string {
	return filepath.Join(filepath.Dir(st.DBPath), "daemon.json")
}

// LogPath returns the daemon.log path for a workspace store.
func LogPath(st *store.Store) string {
	return filepath.Join(filepath.Dir(st.DBPath), "daemon.log")
}

// Run watches st.RootDir recursively and runs debounced incremental syncs until ctx is cancelled.
func Run(ctx context.Context, st *store.Store, opts Options) error {
	debounce := opts.Debounce
	if debounce <= 0 {
		debounce = 250 * time.Millisecond
	}

	// Initial sync before entering watch loop
	initStats, err := st.Sync(false)
	if err != nil {
		return fmt.Errorf("initial sync: %w", err)
	}
	if opts.OnSync != nil {
		opts.OnSync(initStats, nil)
	}

	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("create fsnotify watcher: %w", err)
	}
	defer fw.Close()

	watchedCount := 0
	var mu sync.Mutex
	addDirRecursive := func(dir string) int {
		added := 0
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || !d.IsDir() {
				return nil
			}
			if p != st.RootDir && store.IsSkippedDir(d.Name()) {
				return filepath.SkipDir
			}
			if err := fw.Add(p); err == nil {
				added++
			}
			return nil
		})
		return added
	}

	watchedCount = addDirRecursive(st.RootDir)
	startedAt := time.Now().UTC().Format(time.RFC3339)

	writeStateFile := func(rev int64) {
		if !opts.WriteState {
			return
		}
		mu.Lock()
		wd := watchedCount
		mu.Unlock()
		state := State{
			PID:         os.Getpid(),
			RootDir:     st.RootDir,
			DBPath:      st.DBPath,
			StartedAt:   startedAt,
			LastSyncAt:  time.Now().UTC().Format(time.RFC3339),
			Rev:         rev,
			WatchedDirs: wd,
			Alive:       true,
		}
		if b, err := json.MarshalIndent(state, "", "  "); err == nil {
			_ = os.WriteFile(StatePath(st), b, 0o644)
		}
	}

	writeStateFile(initStats.Rev)
	if opts.WriteState {
		defer func() {
			// Only remove daemon.json if it still belongs to our PID
			if cur, ok := ReadState(st); ok && cur.PID == os.Getpid() {
				_ = os.Remove(StatePath(st))
			}
		}()
	}

	if opts.OnReady != nil {
		opts.OnReady(watchedCount, initStats.Rev)
	}

	var timer *time.Timer
	var timerCh <-chan time.Time
	triggerSync := func() {
		if timer == nil {
			timer = time.NewTimer(debounce)
			timerCh = timer.C
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(debounce)
		}
	}

	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return nil

		case ev, ok := <-fw.Events:
			if !ok {
				return nil
			}
			if ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename) == 0 {
				continue
			}
			base := filepath.Base(ev.Name)
			if store.IsSkippedDir(base) || filepath.Ext(base) == ".tmp" {
				continue
			}
			// Dynamically watch newly created subdirectories
			if ev.Op&fsnotify.Create != 0 {
				if info, serr := os.Stat(ev.Name); serr == nil && info.IsDir() {
					if !store.IsSkippedDir(info.Name()) {
						added := addDirRecursive(ev.Name)
						mu.Lock()
						watchedCount += added
						mu.Unlock()
					}
					triggerSync()
					continue
				}
			}
			if ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 || store.IsSupportedExt(filepath.Ext(ev.Name)) {
				triggerSync()
			}

		case watchErr, ok := <-fw.Errors:
			if !ok {
				return nil
			}
			if opts.OnSync != nil {
				opts.OnSync(nil, watchErr)
			}

		case <-timerCh:
			timerCh = nil
			timer = nil
			stats, serr := st.Sync(false)
			if serr == nil {
				writeStateFile(stats.Rev)
			}
			if opts.OnSync != nil {
				opts.OnSync(stats, serr)
			}
		}
	}
}

// ReadState reads daemon.json and checks live OS process status.
func ReadState(st *store.Store) (*State, bool) {
	b, err := os.ReadFile(StatePath(st))
	if err != nil {
		return nil, false
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, false
	}
	s.Alive = processAlive(s.PID)
	return &s, s.Alive
}

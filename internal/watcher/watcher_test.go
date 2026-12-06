package watcher

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/itconnect-ai/briefmap/internal/store"
)

func TestWatcherRealTimeSyncAndRevisionDiff(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "watch.db")
	doc := filepath.Join(root, "notes.md")
	if err := os.WriteFile(doc, []byte("---\nstatus: active\n---\n# Notes\n## Entry 1\nHello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(root, store.OpenOptions{ExplicitDB: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	readyCh := make(chan struct{}, 1)
	syncedRev2 := make(chan int64, 4)

	go func() {
		_ = Run(ctx, st, Options{
			Debounce:   80 * time.Millisecond,
			WriteState: true,
			OnReady: func(dirs int, rev int64) {
				readyCh <- struct{}{}
			},
			OnSync: func(stats *store.SyncStats, err error) {
				if err == nil && stats != nil && stats.Rev >= 2 {
					syncedRev2 <- stats.Rev
				}
			},
		})
	}()

	select {
	case <-readyCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("watcher failed to become ready")
	}

	// Modify file on disk while watcher is active
	time.Sleep(50 * time.Millisecond)
	if err := os.WriteFile(doc, []byte("---\nstatus: active\n---\n# Notes\n## Entry 1\nHello\n\n## Entry 2\nAdded live\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case rev := <-syncedRev2:
		if rev < 2 {
			t.Fatalf("expected rev >= 2, got %d", rev)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("watcher did not trigger sync after file edit")
	}

	// Verify revision captured exact new heading
	chg, err := st.Changes(1, 24, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if chg.Count != 1 {
		t.Fatalf("expected 1 changed file since rev 1, got %d", chg.Count)
	}
	found := false
	for _, h := range chg.Items[0].ChangedHeadings {
		if h == "+Entry 2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected +Entry 2 in changed headings, got %+v", chg.Items[0].ChangedHeadings)
	}
	cancel()
}

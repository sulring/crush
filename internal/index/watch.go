package index

import (
	"context"
	"log/slog"
	"os"
	"sync"

	"github.com/fsnotify/fsnotify"
)

// watcher feeds file system events for the indexed tree into the change
// queue. Directories are added as the scan walks them. When the kernel
// drops events (inotify queue overflow) or a watch cannot be added
// (inotify limits), the index falls back to periodic rescans.
type watcher struct {
	s  *Service
	w  *fsnotify.Watcher
	mu sync.Mutex
	// warned keeps a watch-limit warning to one per process.
	warned bool
}

func newWatcher(s *Service) (*watcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	return &watcher{s: s, w: w}, nil
}

func (w *watcher) add(dir string) {
	if err := w.w.Add(dir); err != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
		if !w.warned {
			w.warned = true
			slog.Warn("Index file watcher cannot watch every directory; relying on rescans", "error", err)
		}
		w.s.needRescan.Store(true)
	}
}

func (w *watcher) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-w.w.Events:
			if !ok {
				return
			}
			if ev.Op == fsnotify.Chmod {
				continue
			}
			if ev.Has(fsnotify.Create) {
				// New directories are watched and scanned by the next
				// rescan; applyChanges flags it.
				if info, err := os.Stat(ev.Name); err == nil && info.IsDir() {
					if rel, ok := w.s.rel(ev.Name); ok && !w.s.skipDir(ev.Name, rel) {
						w.add(ev.Name)
					}
				}
			}
			w.s.changes.add(ev.Name, 0)
		case err, ok := <-w.w.Errors:
			if !ok {
				return
			}
			slog.Debug("Index file watcher error; rescanning", "error", err)
			w.s.needRescan.Store(true)
		}
	}
}

func (w *watcher) close() {
	_ = w.w.Close()
}

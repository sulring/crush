// Package index keeps a local search index of a working directory: files
// split into structural chunks, a BM25 full-text index over them, and,
// when an embedding model is configured, a vector per chunk for semantic
// search. Searches merge both rankings.
//
// The index lives in an SQLite database outside the project. One process
// per index is the writer (scanner, file watcher, embedder); other Crush
// processes on the same directory only search, and take over when the
// writer exits.
package index

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/index/chunk"
	"github.com/charmbracelet/crush/internal/index/docs"
	"github.com/charmbracelet/crush/internal/index/xref"
	"github.com/charmbracelet/crush/internal/lock"
)

// Defaults for Options.
const (
	DefaultMaxFiles    = 50000
	DefaultMaxFileSize = 1 << 20
	DefaultBatchSize   = 32
	DefaultConcurrency = 2
)

// ErrUnsafeRoot is returned for working directories too broad to index,
// such as the home directory.
var ErrUnsafeRoot = errors.New("refusing to index the home or root directory")

// Options configures a Service.
type Options struct {
	// Root is the directory to index.
	Root string
	// Dir holds the index database and its lock.
	Dir         string
	MaxFiles    int
	MaxFileSize int64
	// Exclude lists globs, relative to Root, of paths to leave out.
	Exclude []string

	// Embedder is optional; without it the index is keyword-only.
	Embedder Embedder
	// EmbeddingID identifies the embedding setup (model, dimensions,
	// prefix). When it changes, every vector is recomputed.
	EmbeddingID string
	Dimensions  int
	QueryPrefix string
	BatchSize   int
	Concurrency int

	// Watch turns on the file watcher, for long-running processes.
	Watch bool

	// NoXref turns off cross-reference extraction.
	NoXref bool
	// Xref configures cross-reference extraction: disabled extractors
	// and custom rules.
	Xref xref.Options

	// Docs makes this the index of a documentation tree rather than a
	// project: Markdown and HTML pages, page bundles with metadata, and
	// their text attachments, converted to Markdown and searched with
	// their breadcrumbs.
	Docs bool
	// Name identifies a documentation source in results.
	Name string
	// ContentFiles overrides the files holding a page bundle's content.
	ContentFiles []string
}

func (o *Options) normalize() {
	if o.MaxFiles <= 0 {
		o.MaxFiles = DefaultMaxFiles
	}
	if o.MaxFileSize <= 0 {
		o.MaxFileSize = DefaultMaxFileSize
	}
	if o.BatchSize <= 0 {
		o.BatchSize = DefaultBatchSize
	}
	if o.Concurrency <= 0 {
		o.Concurrency = DefaultConcurrency
	}
}

// Service is the search index of one working directory.
type Service struct {
	opts   Options
	store  *store
	walker *fsext.FastGlobWalker

	vecs      atomic.Pointer[vectorSet]
	loadedGen atomic.Int64

	mu      sync.Mutex
	writer  bool
	release func()
	started bool
	watcher *watcher

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	scanMu     sync.Mutex
	scanning   atomic.Bool
	lastScan   atomic.Int64
	needRescan atomic.Bool
	tooMany    atomic.Bool

	wake    chan struct{}
	changes *changeQueue

	errMu     sync.Mutex
	embedErr  string
	skipEmbed map[string]bool

	modMu   sync.Mutex
	modules map[string]string

	graphMu  sync.Mutex
	graph    *xref.Graph
	graphGen int64

	layout *docs.Layout
}

// Open opens or creates the index for opts.Root. It does not scan; call
// Start to keep the index up to date in the background, or Sync to update
// it in the foreground.
func Open(ctx context.Context, opts Options) (*Service, error) {
	opts.normalize()
	root, err := filepath.Abs(opts.Root)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	opts.Root = root
	if opts.Docs {
		opts.NoXref = true
		if opts.Name == "" {
			opts.Name = filepath.Base(root)
		}
	}
	if unsafeRoot(root) {
		return nil, ErrUnsafeRoot
	}
	if err := os.MkdirAll(opts.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("create index directory: %w", err)
	}
	st, err := openStore(ctx, filepath.Join(opts.Dir, "index.db"))
	if err != nil {
		return nil, err
	}
	s := &Service{
		opts:      opts,
		store:     st,
		walker:    fsext.NewFastGlobWalker(root),
		wake:      make(chan struct{}, 1),
		skipEmbed: map[string]bool{},
		modules:   map[string]string{},
	}
	if opts.Docs {
		s.layout = docs.NewLayout(root, opts.ContentFiles)
	}
	s.vecs.Store(newVectorSet())
	s.changes = newChangeQueue(s.applyChanges)
	if release, err := lock.TryFile(s.lockPath()); err == nil {
		s.writer, s.release = true, release
		if err := s.claimWriter(ctx); err != nil {
			s.Close()
			return nil, err
		}
	} else if !errors.Is(err, lock.ErrContended) {
		st.close()
		return nil, err
	}
	s.reloadVectors(ctx)
	return s, nil
}

func unsafeRoot(root string) bool {
	if root == filepath.Dir(root) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil {
		if h, err := filepath.EvalSymlinks(home); err == nil {
			home = h
		}
		if root == filepath.Clean(home) {
			return true
		}
	}
	return false
}

func (s *Service) lockPath() string { return filepath.Join(s.opts.Dir, "index.lock") }

// DBPath returns the path of the index database.
func (s *Service) DBPath() string { return filepath.Join(s.opts.Dir, "index.db") }

// Root returns the indexed directory.
func (s *Service) Root() string { return s.opts.Root }

// Name returns the documentation source's name, or "code" for a
// project's index.
func (s *Service) Name() string {
	if s.opts.Docs {
		return s.opts.Name
	}
	return sourceCode
}

// IsDocs reports whether this is the index of a documentation source.
func (s *Service) IsDocs() bool { return s.opts.Docs }

// chunkerVersion identifies how files are turned into chunks.
func (s *Service) chunkerVersion() string {
	v := strconv.Itoa(chunk.Version)
	if s.opts.Docs {
		v += "/docs" + strconv.Itoa(docs.Version) + "/" + strings.Join(s.opts.ContentFiles, ",")
	}
	return v
}

// claimWriter brings the stored state in line with this process's
// chunker and embedding setup. Only the writer changes it.
func (s *Service) claimWriter(ctx context.Context) error {
	if v, _ := s.store.meta(ctx, metaChunker); v != s.chunkerVersion() {
		// Re-chunk every file on the next scan; vectors of unchanged
		// chunk texts are kept.
		s.store.writeMu.Lock()
		_, err := s.store.db.ExecContext(ctx, "UPDATE files SET hash = '', size = -1")
		s.store.writeMu.Unlock()
		if err != nil {
			return err
		}
		if err := s.store.setMeta(ctx, metaChunker, s.chunkerVersion()); err != nil {
			return err
		}
	}
	if v, _ := s.store.meta(ctx, metaXref); v != s.xrefVersion() {
		// Re-extract every file on the next scan.
		s.store.writeMu.Lock()
		_, err := s.store.db.ExecContext(ctx, "UPDATE files SET hash = '', size = -1")
		s.store.writeMu.Unlock()
		if err != nil {
			return err
		}
		if err := s.store.setMeta(ctx, metaXref, s.xrefVersion()); err != nil {
			return err
		}
	}
	if s.opts.Embedder != nil {
		if v, _ := s.store.meta(ctx, metaEmbedding); v != s.opts.EmbeddingID {
			if v != "" {
				slog.Info("Embedding setup changed; recomputing index vectors")
			}
			if err := s.store.clearVectors(ctx); err != nil {
				return err
			}
			if err := s.store.setMeta(ctx, metaEmbedding, s.opts.EmbeddingID); err != nil {
				return err
			}
			s.vecs.Store(newVectorSet())
		}
	}
	return nil
}

// semanticReady reports whether stored vectors were made by this
// process's embedding setup.
func (s *Service) semanticReady(ctx context.Context) bool {
	if s.opts.Embedder == nil {
		return false
	}
	v, _ := s.store.meta(ctx, metaEmbedding)
	return v == s.opts.EmbeddingID
}

// reloadVectors reads every vector from the database when another
// process changed it.
func (s *Service) reloadVectors(ctx context.Context) {
	if s.opts.Embedder == nil {
		return
	}
	gen := s.store.generation(ctx)
	if gen == s.loadedGen.Load() && s.vecs.Load().len() > 0 {
		return
	}
	if !s.semanticReady(ctx) {
		s.vecs.Store(newVectorSet())
		s.loadedGen.Store(gen)
		return
	}
	set := newVectorSet()
	if err := s.store.loadVectors(ctx, set.add); err != nil {
		slog.Warn("Failed to load index vectors", "error", err)
		return
	}
	s.vecs.Store(set)
	s.loadedGen.Store(gen)
}

// Start keeps the index up to date in the background until Close: the
// writer scans, watches and embeds; a reader waits to take over.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return
	}
	s.started = true
	s.ctx, s.cancel = context.WithCancel(context.WithoutCancel(ctx))
	if s.writer {
		s.startWriterLocked()
		return
	}
	s.wg.Go(s.promoteLoop)
}

func (s *Service) startWriterLocked() {
	ctx := s.ctx
	if s.opts.Watch {
		w, err := newWatcher(s)
		if err != nil {
			slog.Warn("Index file watcher unavailable; changes are picked up by rescans", "error", err)
			s.needRescan.Store(true)
		} else {
			s.watcher = w
			s.wg.Go(func() { w.run(ctx) })
		}
	}
	s.wg.Go(func() {
		if err := s.scan(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("Index scan failed", "error", err)
		}
	})
	if s.opts.Embedder != nil {
		s.wg.Go(func() { s.embedLoop(ctx) })
	}
	s.wg.Go(func() { s.maintenanceLoop(ctx) })
}

// promoteLoop makes a reader the writer once the writer exits.
func (s *Service) promoteLoop() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		release, err := lock.TryFile(s.lockPath())
		if err != nil {
			continue
		}
		s.mu.Lock()
		s.writer, s.release = true, release
		if err := s.claimWriter(s.ctx); err != nil {
			slog.Warn("Failed to take over the search index", "error", err)
		}
		s.startWriterLocked()
		s.mu.Unlock()
		slog.Debug("Took over the search index", "root", s.opts.Root)
		return
	}
}

// maintenanceLoop rescans when the watcher lost events and drops vectors
// unused for a week.
func (s *Service) maintenanceLoop(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	lastGC := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if s.needRescan.Load() && time.Since(time.Unix(s.lastScan.Load(), 0)) > 30*time.Second {
			if err := s.scan(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("Index rescan failed", "error", err)
			}
		}
		if time.Since(lastGC) > time.Hour {
			lastGC = time.Now()
			if n, err := s.store.gcVectors(ctx, 7*24*time.Hour); err == nil && n > 0 {
				slog.Debug("Dropped unused index vectors", "count", n)
			}
		}
	}
}

func (s *Service) isWriter() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writer
}

// Close stops background work and closes the index.
func (s *Service) Close() error {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.changes.stop()
	if s.watcher != nil {
		s.watcher.close()
	}
	s.wg.Wait()
	err := s.store.close()
	s.mu.Lock()
	if s.release != nil {
		s.release()
		s.release = nil
	}
	s.mu.Unlock()
	return err
}

// Status describes the state of an index.
type Status struct {
	// Source is "code", or the name of a documentation source.
	Source    string
	Root      string
	DBPath    string
	Writer    bool
	Scanning  bool
	LastScan  time.Time
	Files     int64
	Chunks    int64
	Texts     int64
	Embedded  int64
	Semantic  bool
	EmbedErr  string
	TooMany   bool
	MaxFiles  int
	VectorsIn int
	// Facts counts cross-reference facts by kind.
	Facts map[string]int
}

// Status reports the index's size and progress.
func (s *Service) Status(ctx context.Context) (Status, error) {
	c, err := s.store.counts(ctx)
	if err != nil {
		return Status{}, err
	}
	st := Status{
		Source:    s.Name(),
		Root:      s.opts.Root,
		DBPath:    s.DBPath(),
		Writer:    s.isWriter(),
		Scanning:  s.scanning.Load(),
		Files:     c.Files,
		Chunks:    c.Chunks,
		Texts:     c.Texts,
		Embedded:  c.Embedded,
		Semantic:  s.opts.Embedder != nil,
		TooMany:   s.tooMany.Load(),
		MaxFiles:  s.opts.MaxFiles,
		VectorsIn: s.vecs.Load().len(),
	}
	if t := s.lastScan.Load(); t > 0 {
		st.LastScan = time.Unix(t, 0)
	}
	s.errMu.Lock()
	st.EmbedErr = s.embedErr
	s.errMu.Unlock()
	if !s.opts.NoXref {
		if g, err := s.graphFor(ctx); err == nil {
			st.Facts = g.Facts
		}
	}
	return st, nil
}

// NotifyChanged tells the index that files changed, typically because
// the agent edited them. They are re-indexed shortly, and their chunks
// are embedded before others.
func (s *Service) NotifyChanged(paths ...string) {
	if !s.isWriter() {
		return
	}
	for _, p := range paths {
		s.changes.add(p, 1)
	}
}

func (s *Service) wakeEmbedder() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// ErrBusy is returned by Sync when another process holds the index.
var ErrBusy = errors.New("another Crush process is updating this index")

// acquireWriter makes this process the writer, waiting up to wait.
func (s *Service) acquireWriter(ctx context.Context, wait time.Duration) error {
	if s.isWriter() {
		return nil
	}
	lctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	release, err := lock.File(lctx, s.lockPath())
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrBusy
	}
	s.mu.Lock()
	s.writer, s.release = true, release
	s.mu.Unlock()
	return s.claimWriter(ctx)
}

// Sync updates the index in the foreground: it scans the root, then
// embeds every pending chunk. progress, if set, is called after each
// embedding round. It waits up to wait for another process holding the
// index to let go.
func (s *Service) Sync(ctx context.Context, wait time.Duration, progress func(Status)) error {
	if err := s.acquireWriter(ctx, wait); err != nil {
		return err
	}
	if err := s.scan(ctx); err != nil {
		return err
	}
	if progress != nil {
		if st, err := s.Status(ctx); err == nil {
			progress(st)
		}
	}
	if s.opts.Embedder == nil {
		return nil
	}
	for {
		n, err := s.embedPending(ctx)
		if err != nil {
			return fmt.Errorf("embedding: %w", err)
		}
		if progress != nil {
			if st, err := s.Status(ctx); err == nil {
				progress(st)
			}
		}
		if n == 0 {
			return nil
		}
	}
}

// Rebuild drops the index, or only its vectors, and syncs it again.
func (s *Service) Rebuild(ctx context.Context, vectorsOnly bool, wait time.Duration, progress func(Status)) error {
	if err := s.acquireWriter(ctx, wait); err != nil {
		return err
	}
	var err error
	if vectorsOnly {
		err = s.store.clearVectors(ctx)
	} else {
		err = s.store.clearAll(ctx)
	}
	if err != nil {
		return err
	}
	s.vecs.Store(newVectorSet())
	return s.Sync(ctx, wait, progress)
}

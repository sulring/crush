package index

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/charmbracelet/crush/internal/index/chunk"
	"github.com/charmbracelet/crush/internal/index/docs"
	"github.com/charmbracelet/crush/internal/index/xref"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/zeebo/xxh3"
)

func hashBytes(b []byte) string {
	h := xxh3.Hash128(b).Bytes()
	return hex.EncodeToString(h[:])
}

func (s *Service) rel(abs string) (string, bool) {
	r, err := filepath.Rel(s.opts.Root, abs)
	if err != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(r), true
}

func (s *Service) excluded(rel string) bool {
	for _, pat := range s.opts.Exclude {
		pat = strings.TrimPrefix(filepath.ToSlash(pat), "./")
		if ok, _ := doublestar.Match(pat, rel); ok {
			return true
		}
		if ok, _ := doublestar.Match(strings.TrimSuffix(pat, "/")+"/**", rel); ok {
			return true
		}
	}
	return false
}

func (s *Service) skipDir(abs, rel string) bool {
	if abs == s.opts.Dir {
		return true
	}
	return hiddenDir(path.Base(rel)) || s.walker.ShouldSkipDir(abs) || s.excluded(rel)
}

func (s *Service) skipFile(abs, rel string) bool {
	return isCredentialFile(path.Base(rel)) || s.walker.ShouldSkip(abs) || s.excluded(rel)
}

// keptHiddenDirs are dot-directories worth searching: CI and dev
// environment definitions.
var keptHiddenDirs = map[string]bool{
	".github": true, ".gitlab": true, ".circleci": true, ".devcontainer": true,
	".buildkite": true, ".husky": true, ".mvn": true,
}

// hiddenDir reports whether a directory is skipped for being hidden, as
// grep (ripgrep) skips it: tool state, caches, editor settings and agent
// worktrees, which would bury the project's own files in copies.
func hiddenDir(name string) bool {
	return strings.HasPrefix(name, ".") && name != "." && !keptHiddenDirs[name]
}

// isCredentialFile reports whether a file name looks like it holds keys
// or passwords. Such files are never indexed: the index text would end up
// in search results, and in the embedding service.
func isCredentialFile(name string) bool {
	lower := strings.ToLower(name)
	switch lower {
	case ".netrc", ".pgpass", ".npmrc", ".pypirc", "credentials", "credentials.json",
		"secrets.json", "secrets.yaml", "secrets.yml", ".htpasswd", "id_rsa", "id_dsa",
		"id_ecdsa", "id_ed25519":
		return true
	}
	if lower == ".env" || strings.HasPrefix(lower, ".env.") {
		switch lower {
		case ".env.example", ".env.sample", ".env.template", ".env.dist":
			return false
		}
		return true
	}
	switch filepath.Ext(lower) {
	case ".pem", ".key", ".p12", ".pfx", ".keystore", ".jks", ".kdbx", ".gpg", ".asc", ".ppk":
		return true
	}
	return false
}

// indexable reports whether content is worth indexing: text, not
// minified.
func indexable(data []byte) bool {
	if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
		return false
	}
	if len(data) > 4000 {
		lines := bytes.Count(data, []byte{'\n'}) + 1
		if len(data)/lines > 300 {
			return false
		}
	}
	return true
}

// scan walks the root and brings the index in line with it.
func (s *Service) scan(ctx context.Context) error {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	s.scanning.Store(true)
	defer s.scanning.Store(false)
	s.needRescan.Store(false)
	s.resetModules()
	if s.layout != nil {
		s.layout.Reset()
	}

	known, err := s.store.files(ctx)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(known))
	count := 0
	tooMany := false
	start := time.Now()
	changed := 0

	err = filepath.WalkDir(s.opts.Root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if p == s.opts.Root {
			s.watch(p)
			return nil
		}
		rel, ok := s.rel(p)
		if !ok {
			return nil
		}
		if d.IsDir() {
			if s.skipDir(p, rel) {
				return filepath.SkipDir
			}
			s.watch(p)
			return nil
		}
		if !d.Type().IsRegular() || s.skipFile(p, rel) {
			return nil
		}
		if s.layout != nil && s.layout.Classify(p) == docs.Skip {
			return nil
		}
		count++
		if count > s.opts.MaxFiles {
			tooMany = true
			return filepath.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		seen[rel] = true
		// A doc page also depends on its metadata and the titles above
		// it, so its stat alone does not tell; indexDoc compares hashes.
		if f, ok := known[rel]; ok && !s.opts.Docs && f.Size == info.Size() && f.MtimeNS == info.ModTime().UnixNano() {
			return nil
		}
		changed++
		if err := s.indexFile(ctx, p, rel, info, 0); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Debug("Failed to index file", "path", rel, "error", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.tooMany.Store(tooMany)
	if tooMany {
		slog.Warn("Search index stopped: too many files; set options.index.max_files or exclude paths",
			"root", s.opts.Root, "max_files", s.opts.MaxFiles)
	} else {
		var gone []string
		for p := range known {
			if !seen[p] {
				gone = append(gone, p)
			}
		}
		if err := s.store.deleteFiles(ctx, gone); err != nil {
			return err
		}
	}
	s.lastScan.Store(time.Now().Unix())
	slog.Debug("Index scan done", "root", s.opts.Root, "files", count, "changed", changed, "took", time.Since(start))
	s.wakeEmbedder()
	return nil
}

func (s *Service) watch(dir string) {
	if s.watcher != nil {
		s.watcher.add(dir)
	}
}

// indexFile re-indexes one file if its content changed.
func (s *Service) indexFile(ctx context.Context, abs, rel string, info fs.FileInfo, priority int) error {
	if s.opts.Docs {
		return s.indexDoc(ctx, abs, rel, info, priority)
	}
	if info.Size() > s.opts.MaxFileSize {
		return s.store.deleteFiles(ctx, []string{rel})
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return err
	}
	if !indexable(data) {
		return s.store.deleteFiles(ctx, []string{rel})
	}
	row := fileRow{
		Path:     rel,
		Size:     info.Size(),
		MtimeNS:  info.ModTime().UnixNano(),
		Hash:     hashBytes(data),
		Priority: priority,
	}
	if f, ok, err := s.store.file(ctx, rel); err != nil {
		return err
	} else if ok && f.Hash == row.Hash {
		return s.store.touchFile(ctx, row)
	}

	row.Module = s.moduleOf(rel)
	chunks := chunk.Split(rel, data)
	refs := s.extractRefs(rel, data, chunks)
	rows := make([]chunkRow, len(chunks))
	for i, c := range chunks {
		et := chunk.EmbeddingText(rel, c)
		rows[i] = chunkRow{
			StartLine:   c.StartLine,
			EndLine:     c.EndLine,
			Symbol:      c.Symbol,
			Kind:        string(c.Kind),
			ContentHash: hashBytes([]byte(et)),
			EmbedText:   et,
			Body:        c.Text + "\n" + expandIdentifiers(c.Symbol+"\n"+c.Text),
		}
	}
	return s.store.replaceFile(ctx, row, rows, refs, nil)
}

// indexDoc re-indexes a documentation page or attachment if anything it
// is built from changed. Credentials in its text are masked before it is
// stored or embedded.
func (s *Service) indexDoc(ctx context.Context, abs, rel string, info fs.FileInfo, priority int) error {
	if info.Size() > s.opts.MaxFileSize {
		return s.store.deleteFiles(ctx, []string{rel})
	}
	page, fp, err := s.layout.Load(abs, s.opts.MaxFileSize)
	if err != nil {
		return s.store.deleteFiles(ctx, []string{rel})
	}
	row := fileRow{
		Path:     rel,
		Size:     info.Size(),
		MtimeNS:  info.ModTime().UnixNano(),
		Hash:     hashBytes(fp),
		Priority: priority,
		Source:   sourceDocs,
		Label:    page.Label(),
	}
	if f, ok, err := s.store.file(ctx, rel); err != nil {
		return err
	} else if ok && f.Hash == row.Hash {
		return s.store.touchFile(ctx, row)
	}
	text := redact.MaskPatterns(page.Markdown)
	if page.Kind == docs.KindAttachment && !indexable([]byte(text)) {
		return s.store.deleteFiles(ctx, []string{rel})
	}
	parent := ""
	if page.Parent != "" {
		parent, _ = s.rel(page.Parent)
	}
	chunks := chunk.Split(page.TextName, []byte(text))
	label := page.Label()
	rows := make([]chunkRow, len(chunks))
	for i, c := range chunks {
		et := chunk.EmbeddingText(label, c)
		rows[i] = chunkRow{
			StartLine:   c.StartLine,
			EndLine:     c.EndLine,
			Symbol:      c.Symbol,
			Kind:        string(c.Kind),
			ContentHash: hashBytes([]byte(et)),
			EmbedText:   et,
			Body:        c.Text + "\n" + expandIdentifiers(c.Symbol+"\n"+c.Text),
		}
	}
	return s.store.replaceFile(ctx, row, rows, xref.Result{}, &pageRow{
		Path: rel, Kind: page.Kind, PageID: page.ID, Title: page.Title, Breadcrumbs: page.Breadcrumbs,
		URL: page.URL, Version: page.Version, Updated: page.Updated, Space: page.Space, Labels: page.Labels,
		Markdown: text, Links: page.Links, Attachments: page.Attachments, Parent: parent,
	})
}

// applyChanges re-indexes changed paths, absolute or relative to the
// root.
func (s *Service) applyChanges(changes map[string]int) {
	ctx := s.ctx
	if ctx == nil || ctx.Err() != nil {
		return
	}
	var gone []string
	for p, priority := range changes {
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(s.opts.Root, p)
		}
		rel, ok := s.rel(abs)
		if !ok {
			continue
		}
		info, err := os.Stat(abs)
		if errors.Is(err, fs.ErrNotExist) {
			gone = append(gone, rel)
			continue
		}
		if err != nil {
			continue
		}
		if info.IsDir() {
			// A new or moved directory: pick up its files with the next
			// scan.
			s.needRescan.Store(true)
			continue
		}
		if !info.Mode().IsRegular() || s.skipFile(abs, rel) || s.excludedDir(rel) {
			continue
		}
		if err := s.indexFile(ctx, abs, rel, info, priority); err != nil && ctx.Err() == nil {
			slog.Debug("Failed to re-index file", "path", rel, "error", err)
		}
	}
	if len(gone) > 0 {
		if err := s.store.deleteFiles(ctx, gone); err != nil {
			slog.Debug("Failed to drop deleted files from the index", "error", err)
		}
		// A removed directory reports only itself.
		s.needRescan.Store(true)
	}
	s.wakeEmbedder()
}

// excludedDir reports whether any directory above rel is skipped, for
// paths that come from events rather than from a walk.
func (s *Service) excludedDir(rel string) bool {
	dir := path.Dir(rel)
	for dir != "." && dir != "/" {
		if s.skipDir(filepath.Join(s.opts.Root, filepath.FromSlash(dir)), dir) {
			return true
		}
		dir = path.Dir(dir)
	}
	return false
}

// changeQueue collects changed paths and applies them in batches after a
// short quiet period, since one edit often produces several events.
type changeQueue struct {
	mu      sync.Mutex
	pending map[string]int
	timer   *time.Timer
	apply   func(map[string]int)
	stopped bool
	running sync.WaitGroup
}

const changeDelay = 400 * time.Millisecond

func newChangeQueue(apply func(map[string]int)) *changeQueue {
	return &changeQueue{pending: map[string]int{}, apply: apply}
}

func (q *changeQueue) add(path string, priority int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.stopped {
		return
	}
	q.pending[path] = max(q.pending[path], priority)
	if q.timer == nil {
		q.timer = time.AfterFunc(changeDelay, q.flush)
	} else {
		q.timer.Reset(changeDelay)
	}
}

func (q *changeQueue) flush() {
	q.mu.Lock()
	if q.stopped {
		q.mu.Unlock()
		return
	}
	batch := q.pending
	q.pending = map[string]int{}
	q.timer = nil
	q.running.Add(1)
	q.mu.Unlock()
	defer q.running.Done()
	q.apply(batch)
}

func (q *changeQueue) stop() {
	q.mu.Lock()
	q.stopped = true
	if q.timer != nil {
		q.timer.Stop()
	}
	q.mu.Unlock()
	q.running.Wait()
}

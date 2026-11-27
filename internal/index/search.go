package index

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/charmbracelet/crush/internal/index/xref"
)

// Query is a search request.
type Query struct {
	Text string
	// Path limits results to files matching a glob relative to the root
	// ("api/**/*.groovy"), or under a directory ("client/src").
	Path  string
	Limit int
	// Source picks what to search, across Sources: "code", "docs" (every
	// documentation source), a documentation source's name, or "all"
	// (the default).
	Source string
}

// Hit is one search result.
type Hit struct {
	Path      string
	StartLine int
	EndLine   int
	Symbol    string
	// Snippet holds the first lines of the chunk, read from disk.
	Snippet string
	// Keyword and Semantic report which rankings found the chunk.
	Keyword  bool
	Semantic bool
	// Refs summarizes the cross-service connections in the chunk: the
	// endpoint it serves and how many call it, the queue it feeds.
	Refs []string
	// Page describes the documentation page a hit of a documentation
	// source comes from.
	Page *PageRef
	// Version and Updated tell how current that page is.
	Version int
	Updated string
}

// Result is the outcome of a search.
type Result struct {
	Hits []Hit
	// Semantic reports whether vector search took part.
	Semantic bool
	// SemanticErr explains why it did not, when it should have.
	SemanticErr string
	Status      Status
}

const (
	defaultLimit = 10
	maxLimit     = 30
	candidates   = 50
	perFile      = 2
	snippetLines = 15
	rrfK         = 60
)

// Search runs a hybrid search: BM25 over chunk text and, when an
// embedding model is configured, cosine similarity over chunk vectors,
// merged by reciprocal rank fusion.
func (s *Service) Search(ctx context.Context, q Query) (Result, error) {
	return s.search(ctx, q, true)
}

func (s *Service) search(ctx context.Context, q Query, refresh bool) (Result, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)
	pool := candidates
	if q.Path != "" {
		// Filtering happens after ranking; look further down the lists.
		pool = 500
	}

	if !s.isWriter() {
		s.reloadVectors(ctx)
	}

	var res Result
	keyword, err := s.store.searchText(ctx, ftsQuery(q.Text), pool)
	if err != nil {
		return res, err
	}
	keyword = filterPath(keyword, q.Path)

	var semantic []hit
	if s.opts.Embedder != nil {
		semantic, err = s.searchVectors(ctx, q.Text, pool)
		switch {
		case err != nil:
			res.SemanticErr = err.Error()
		case s.vecs.Load().len() > 0:
			res.Semantic = true
		}
		semantic = filterPath(semantic, q.Path)
	}

	hits := fuse(keyword, semantic)
	if !s.opts.Docs && !mentionsTests(q.Text) {
		demoteTests(hits)
	}
	hits = capPerFile(hits, perFile)
	if len(hits) > limit {
		hits = hits[:limit]
	}

	// The index may lag behind the files, for a file changed outside the
	// watcher's view. Re-index stale files and search again, once.
	if refresh && s.isWriter() {
		var stale bool
		for _, h := range hits {
			if s.refreshIfStale(ctx, h.hit) {
				stale = true
			}
		}
		if stale {
			return s.search(ctx, q, false)
		}
	}

	if s.opts.Docs {
		res.Hits = s.docHits(ctx, hits)
		res.Status, _ = s.Status(ctx)
		return res, nil
	}
	for _, h := range hits {
		snippet, ok := readLines(filepath.Join(s.opts.Root, filepath.FromSlash(h.Path)), h.StartLine, min(h.EndLine, h.StartLine+snippetLines-1))
		if !ok {
			continue
		}
		res.Hits = append(res.Hits, Hit{
			Path:      h.Path,
			StartLine: h.StartLine,
			EndLine:   h.EndLine,
			Symbol:    h.Symbol,
			Snippet:   snippet,
			Keyword:   h.keyword,
			Semantic:  h.semantic,
			Refs:      refSummaries(s.flowsAt(ctx, h.Path, h.StartLine, h.EndLine)),
		})
	}
	res.Status, _ = s.Status(ctx)
	return res, nil
}

// docHits turns hits of a documentation source into results, with
// snippets from the stored page text: the files themselves hold HTML.
func (s *Service) docHits(ctx context.Context, hits []fused) []Hit {
	pages := map[string]*pageRow{}
	var out []Hit
	for _, h := range hits {
		p, ok := pages[h.Path]
		if !ok {
			row, found, err := s.store.page(ctx, h.Path, true)
			if err != nil || !found {
				pages[h.Path] = nil
				continue
			}
			p = &row
			pages[h.Path] = p
		}
		if p == nil {
			continue
		}
		ref := s.ref(*p)
		out = append(out, Hit{
			Path:      h.Path,
			StartLine: h.StartLine,
			EndLine:   h.EndLine,
			Symbol:    h.Symbol,
			Snippet:   pageLines(p.Markdown, h.StartLine, min(h.EndLine, h.StartLine+snippetLines-1)),
			Keyword:   h.keyword,
			Semantic:  h.semantic,
			Page:      &ref,
			Version:   p.Version,
			Updated:   p.Updated,
		})
	}
	return out
}

func (s *Service) searchVectors(ctx context.Context, text string, k int) ([]hit, error) {
	set := s.vecs.Load()
	if set.len() == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	vecs, err := s.opts.Embedder.Embed(ctx, []string{s.opts.QueryPrefix + text})
	if err != nil {
		return nil, err
	}
	top := set.search(prepareVector(vecs[0], s.opts.Dimensions), k)
	if len(top) == 0 {
		return nil, nil
	}
	hashes := make([]string, len(top))
	rank := make(map[string]int, len(top))
	for i, t := range top {
		hashes[i] = t.hash
		rank[t.hash] = i
	}
	hits, err := s.store.chunksByHash(ctx, hashes)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return rank[a.ContentHash] - rank[b.ContentHash] })
	return hits, nil
}

// refreshIfStale re-indexes the file of h when it changed since it was
// indexed, and reports whether it did.
func (s *Service) refreshIfStale(ctx context.Context, h hit) bool {
	abs := filepath.Join(s.opts.Root, filepath.FromSlash(h.Path))
	info, err := os.Stat(abs)
	if err != nil {
		_ = s.store.deleteFiles(ctx, []string{h.Path})
		return true
	}
	if info.Size() == h.Size && info.ModTime().UnixNano() == h.MtimeNS {
		return false
	}
	if err := s.indexFile(ctx, abs, h.Path, info, 0); err != nil {
		return false
	}
	s.wakeEmbedder()
	return true
}

func filterPath(hits []hit, pattern string) []hit {
	pattern = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(pattern)), "./")
	if pattern == "" || pattern == "." {
		return hits
	}
	match := func(p string) bool {
		if !strings.ContainsAny(pattern, "*?[{") {
			dir := strings.TrimSuffix(pattern, "/")
			return p == dir || strings.HasPrefix(p, dir+"/")
		}
		ok, _ := doublestar.Match(pattern, p)
		return ok
	}
	out := hits[:0:0]
	for _, h := range hits {
		if match(h.Path) {
			out = append(out, h)
		}
	}
	return out
}

type fused struct {
	hit
	score             float64
	keyword, semantic bool
}

// fuse merges rankings by reciprocal rank fusion: a chunk scores
// 1/(k+rank) in every list it appears in. It needs no score
// normalization, which BM25 and cosine scores do not share.
func fuse(keyword, semantic []hit) []fused {
	byID := map[int64]*fused{}
	var order []int64
	add := func(list []hit, sem bool) {
		for rank, h := range list {
			f, ok := byID[h.ChunkID]
			if !ok {
				f = &fused{hit: h}
				byID[h.ChunkID] = f
				order = append(order, h.ChunkID)
			}
			f.score += 1 / float64(rrfK+rank+1)
			if sem {
				f.semantic = true
			} else {
				f.keyword = true
			}
		}
	}
	add(keyword, false)
	add(semantic, true)
	out := make([]fused, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	sortFused(out)
	return out
}

var testPathRE = regexp.MustCompile(`(?i)(^|/)(tests?|__tests__|spec|testdata|fixtures?)/|_test\.\w+$|\.(test|spec)\.\w+$|(Test|Tests|Spec|IT)\.(java|groovy|kt|scala|cs)$|(^|/)test_[^/]*\.py$`)

func mentionsTests(q string) bool {
	q = strings.ToLower(q)
	return strings.Contains(q, "test") || strings.Contains(q, "spec")
}

// demoteTests ranks tests below the code they test: a question about how
// something works is answered by the code, and tests matching the same
// words would otherwise crowd it out. Queries that mention tests keep
// them as ranked.
func demoteTests(hits []fused) {
	const factor = 0.7
	changed := false
	for i := range hits {
		if testPathRE.MatchString(hits[i].Path) {
			hits[i].score *= factor
			changed = true
		}
	}
	if changed {
		sortFused(hits)
	}
}

func sortFused(hits []fused) {
	slices.SortStableFunc(hits, func(a, b fused) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		}
		return 0
	})
}

func capPerFile(hits []fused, n int) []fused {
	count := map[string]int{}
	out := hits[:0:0]
	for _, h := range hits {
		if count[h.Path] >= n {
			continue
		}
		count[h.Path]++
		out = append(out, h)
	}
	return out
}

// readLines returns lines [from, to] (1-based) of a file.
func readLines(path string, from, to int) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var b strings.Builder
	for n := 1; sc.Scan(); n++ {
		if n < from {
			continue
		}
		if n > to {
			break
		}
		const maxLine = 300
		line := sc.Text()
		if len(line) > maxLine {
			line = line[:maxLine] + "…"
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n"), true
}

// refSummaries describes flows in a line each: "GET /api/x (2 callers)",
// "queue q (1 publisher, 2 consumers)".
func refSummaries(flows []xref.Flow) []string {
	var out []string
	for _, f := range flows {
		counts := map[string]int{}
		for _, m := range f.Members {
			counts[m.Role]++
		}
		var parts []string
		add := func(role, one, many string) {
			if n := counts[role]; n == 1 {
				parts = append(parts, "1 "+one)
			} else if n > 1 {
				parts = append(parts, fmt.Sprintf("%d %s", n, many))
			}
		}
		add(xref.RoleServer, "server", "servers")
		add(xref.RoleClient, "caller", "callers")
		add(xref.RolePublish, "publisher", "publishers")
		add(xref.RoleConsume, "consumer", "consumers")
		add(xref.RoleProvider, "provider", "providers")
		add(xref.RoleConsumer, "consumer", "consumers")
		line := f.Title
		if len(parts) > 0 {
			line += " (" + strings.Join(parts, ", ") + ")"
		}
		if len(f.Issues) > 0 {
			line += " — " + f.Issues[0]
		}
		out = append(out, line)
		if len(out) == 3 {
			break
		}
	}
	return out
}

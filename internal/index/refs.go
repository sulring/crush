package index

import (
	"context"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/charmbracelet/crush/internal/index/chunk"
	"github.com/charmbracelet/crush/internal/index/xref"
)

// buildMarkers are the files that make a directory a module: an
// application or library with its own build.
var buildMarkers = []string{
	"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts",
	"package.json", "go.mod", "pyproject.toml", "setup.py", "requirements.txt", "Cargo.toml",
	"composer.json", "Gemfile", "build.sbt", "mix.exs",
}

// xrefVersion identifies the extraction rules and configuration, so a
// change to either re-extracts every file.
func (s *Service) xrefVersion() string {
	if s.opts.NoXref {
		return "off"
	}
	b, _ := json.Marshal(s.opts.Xref)
	return strconv.Itoa(xref.Version) + ":" + hashBytes(b)
}

// moduleOf returns the module a file belongs to: the nearest directory
// above it holding a build file, relative to the root ("" for the root).
func (s *Service) moduleOf(rel string) string {
	dir := path.Dir(rel)
	s.modMu.Lock()
	defer s.modMu.Unlock()
	var visited []string
	module := ""
	for {
		if m, ok := s.modules[dir]; ok {
			module = m
			break
		}
		visited = append(visited, dir)
		if hasMarker(filepath.Join(s.opts.Root, filepath.FromSlash(dir))) {
			module = dir
			break
		}
		if dir == "." || dir == "/" || dir == "" {
			module = ""
			break
		}
		dir = path.Dir(dir)
	}
	if module == "." {
		module = ""
	}
	for _, v := range visited {
		s.modules[v] = module
	}
	return module
}

func hasMarker(dir string) bool {
	for _, m := range buildMarkers {
		if _, err := os.Stat(filepath.Join(dir, m)); err == nil {
			return true
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "*.csproj")); len(matches) > 0 {
		return true
	}
	return false
}

func (s *Service) resetModules() {
	s.modMu.Lock()
	s.modules = map[string]string{}
	s.modMu.Unlock()
}

// extractRefs extracts a file's cross-reference facts, naming each by the
// chunk it is in.
func (s *Service) extractRefs(rel string, data []byte, chunks []chunk.Chunk) xref.Result {
	if s.opts.NoXref {
		return xref.Result{}
	}
	r := xref.Extract(rel, data, s.opts.Xref)
	for i := range r.Facts {
		r.Facts[i].Symbol = symbolAt(chunks, r.Facts[i].Line)
	}
	return r
}

func symbolAt(chunks []chunk.Chunk, line int) string {
	for _, c := range chunks {
		if line >= c.StartLine && line <= c.EndLine {
			sym := c.Symbol
			if i := strings.Index(sym, " | "); i >= 0 {
				// A merged chunk lists several symbols; the fact's line
				// tells which, but not cheaply. Keep the first.
				sym = sym[:i]
			}
			return sym
		}
	}
	return ""
}

// graph returns the project's cross-reference graph, rebuilt when the
// index changed.
func (s *Service) graphFor(ctx context.Context) (*xref.Graph, error) {
	gen := s.store.generation(ctx)
	s.graphMu.Lock()
	defer s.graphMu.Unlock()
	if s.graph != nil && s.graphGen == gen {
		return s.graph, nil
	}
	files, err := s.store.xrefFiles(ctx)
	if err != nil {
		return nil, err
	}
	s.graph = xref.Build(files)
	s.graphGen = gen
	return s.graph, nil
}

// XrefQuery asks for the connections a name, route or location is part
// of, or, with Check, for the problems found.
type XrefQuery struct {
	Text string
	Kind string
	// Check returns flows with problems instead of those matching Text.
	Check bool
	// Unused, with Check, includes endpoints and queues nothing in the
	// project uses.
	Unused bool
	// All lists every flow.
	All bool
}

// XrefResult holds the flows a query selected.
type XrefResult struct {
	Flows       []xref.Flow
	Facts       map[string]int
	Approximate int
	Disabled    bool
	// Docs lists, for the first flows, the documentation pages that
	// mention them.
	Docs [][]PageRef
}

// Xref answers a cross-reference query.
func (s *Service) Xref(ctx context.Context, q XrefQuery) (XrefResult, error) {
	if s.opts.NoXref {
		return XrefResult{Disabled: true}, nil
	}
	g, err := s.graphFor(ctx)
	if err != nil {
		return XrefResult{}, err
	}
	res := XrefResult{Facts: g.Facts, Approximate: g.Approximate}
	switch {
	case q.Check:
		for _, f := range g.Check(q.Unused) {
			if q.Kind == "" || f.Kind == q.Kind {
				res.Flows = append(res.Flows, f)
			}
		}
	case q.All:
		for _, f := range g.Flows {
			if q.Kind == "" || f.Kind == q.Kind {
				res.Flows = append(res.Flows, f)
			}
		}
	default:
		res.Flows = g.Select(q.Text, q.Kind)
	}
	return res, nil
}

// flowsAt returns the flows with a member in path between two lines, for
// annotating search results.
func (s *Service) flowsAt(ctx context.Context, p string, from, to int) []xref.Flow {
	if s.opts.NoXref {
		return nil
	}
	g, err := s.graphFor(ctx)
	if err != nil {
		return nil
	}
	var out []xref.Flow
	for _, f := range g.Flows {
		for _, m := range f.Members {
			if m.Path == p && m.Line >= from && m.Line <= to && m.Role != xref.RoleBind {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

package index

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/charmbracelet/crush/internal/index/docs"
	"github.com/charmbracelet/crush/internal/index/xref"
)

// Sources are the indexes a session searches: the project's code and any
// number of documentation sources. Either may be missing.
type Sources struct {
	Code *Service
	Docs []*Service
}

// Empty reports whether there is nothing to search.
func (s *Sources) Empty() bool { return s == nil || (s.Code == nil && len(s.Docs) == 0) }

// DocNames returns the names of the documentation sources.
func (s *Sources) DocNames() []string {
	if s == nil {
		return nil
	}
	names := make([]string, len(s.Docs))
	for i, d := range s.Docs {
		names[i] = d.Name()
	}
	return names
}

// All returns every index.
func (s *Sources) All() []*Service {
	if s == nil {
		return nil
	}
	var out []*Service
	if s.Code != nil {
		out = append(out, s.Code)
	}
	return append(out, s.Docs...)
}

// Close closes every index.
func (s *Sources) Close() error {
	var errs []error
	for _, svc := range s.All() {
		errs = append(errs, svc.Close())
	}
	return errors.Join(errs...)
}

// Select returns the indexes a source name picks: "" or "all" for every
// index, "code", "docs" for every documentation source, or a source's
// name.
func (s *Sources) Select(source string) ([]*Service, error) {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "", "all":
		return s.All(), nil
	case sourceCode:
		if s.Code == nil {
			return nil, errors.New("the project is not indexed")
		}
		return []*Service{s.Code}, nil
	case sourceDocs:
		if len(s.Docs) == 0 {
			return nil, errors.New("no documentation sources are configured")
		}
		return s.Docs, nil
	}
	for _, d := range s.Docs {
		if strings.EqualFold(d.Name(), source) {
			return []*Service{d}, nil
		}
	}
	return nil, fmt.Errorf("unknown source %q; known: %s", source, strings.Join(append([]string{sourceCode, sourceDocs}, s.DocNames()...), ", "))
}

// Section is the results of one index.
type Section struct {
	Source string
	Result
	Err error
}

// Search searches the selected indexes. Their results come back side by
// side: rankings of different indexes are not comparable. When code and
// docs are searched together, each documentation source returns half as
// many results as the code.
func (s *Sources) Search(ctx context.Context, q Query) ([]Section, error) {
	svcs, err := s.Select(q.Source)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	mixed := len(svcs) > 1 && slices.Contains(svcs, s.Code)
	out := make([]Section, len(svcs))
	var wg sync.WaitGroup
	for i, svc := range svcs {
		sq := q
		sq.Limit = limit
		if mixed && svc.IsDocs() {
			sq.Limit = (limit + 1) / 2
		}
		wg.Go(func() {
			res, err := svc.Search(ctx, sq)
			out[i] = Section{Source: svc.Name(), Result: res, Err: err}
		})
	}
	wg.Wait()
	return out, nil
}

// Page finds a documentation page in any documentation source. A
// reference may name its source ("handbook:Deploy").
func (s *Sources) Page(ctx context.Context, ref string) (PageLookup, error) {
	if s == nil || len(s.Docs) == 0 {
		return PageLookup{}, errors.New("no documentation sources are configured")
	}
	svcs := s.Docs
	if name, rest, ok := strings.Cut(ref, ":"); ok && !strings.Contains(name, " ") {
		for _, d := range s.Docs {
			if strings.EqualFold(d.Name(), name) {
				svcs, ref = []*Service{d}, rest
				break
			}
		}
	}
	var out PageLookup
	for _, d := range svcs {
		res, err := d.Page(ctx, ref)
		if err != nil {
			return PageLookup{}, err
		}
		if res.Page != nil {
			if out.Page == nil {
				out.Page = res.Page
			} else {
				out.Candidates = append(out.Candidates, res.Page.PageRef)
			}
		}
		out.Candidates = append(out.Candidates, res.Candidates...)
	}
	if out.Page != nil && len(out.Candidates) > 0 {
		// Found in several sources: let the caller choose.
		out.Candidates = append([]PageRef{out.Page.PageRef}, out.Candidates...)
		out.Page = nil
	}
	if out.Page != nil {
		out.Page.RelatedCode = s.RelatedCode(ctx, out.Page)
	}
	return out, nil
}

// Related-code limits: a term found in more files than maxTermFiles is
// too common to tell anything.
const (
	maxTermFiles   = 8
	maxRelated     = 5
	maxPageTerms   = 40
	maxXrefDocs    = 3
	maxXrefDocFlow = 25
)

// RelatedCode finds the code files naming what a page describes: its
// title if it is an identifier, identifiers and routes in its text, and
// the queues, exchanges and routes of the project it mentions.
func (s *Sources) RelatedCode(ctx context.Context, p *DocPage) []RelatedFile {
	if s.Code == nil || p == nil {
		return nil
	}
	terms := docs.CodeTerms(p.Title, p.Markdown)
	terms = append(terms, s.flowKeysIn(ctx, p.Markdown)...)
	if len(terms) > maxPageTerms {
		terms = terms[:maxPageTerms]
	}
	byFile := map[string][]string{}
	for _, t := range terms {
		files, err := s.Code.Mentions(ctx, t, maxTermFiles+1)
		if err != nil || len(files) == 0 || len(files) > maxTermFiles {
			continue
		}
		for _, f := range files {
			if !slices.Contains(byFile[f], t) {
				byFile[f] = append(byFile[f], t)
			}
		}
	}
	out := make([]RelatedFile, 0, len(byFile))
	for f, ts := range byFile {
		out = append(out, RelatedFile{Path: f, Terms: ts})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if len(a.Terms) != len(b.Terms) {
			return len(a.Terms) > len(b.Terms)
		}
		ta, tb := testPathRE.MatchString(a.Path), testPathRE.MatchString(b.Path)
		if ta != tb {
			return tb
		}
		return a.Path < b.Path
	})
	if len(out) > maxRelated {
		out = out[:maxRelated]
	}
	return out
}

// flowKeysIn returns the names of queues, exchanges and topics of the
// project that a text mentions.
func (s *Sources) flowKeysIn(ctx context.Context, text string) []string {
	if s.Code == nil || s.Code.opts.NoXref {
		return nil
	}
	g, err := s.Code.graphFor(ctx)
	if err != nil {
		return nil
	}
	var out []string
	for _, f := range g.Flows {
		for _, k := range flowKeys(f) {
			if len(k) >= 5 && strings.Contains(text, k) && !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
	}
	return out
}

// flowKeys returns what documentation would call a flow by: its route,
// queue or topic, its payload types and handler classes.
func flowKeys(f xref.Flow) []string {
	var keys []string
	add := func(k string) {
		k = strings.TrimSpace(k)
		if len(k) >= 4 && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	_, rest, _ := strings.Cut(f.Title, " ")
	switch f.Kind {
	case xref.KindHTTP:
		add(routeTerm(rest))
	case xref.KindAMQP:
		if strings.HasPrefix(f.Title, "queue ") {
			add(rest)
		}
	default:
		add(rest)
	}
	for _, m := range f.Members {
		for _, t := range []string{m.Payload, m.Request, m.Response} {
			if t != "" && t != "void" && unicode.IsUpper(rune(t[0])) && !commonTypes[t] {
				add(t)
			}
		}
		if cls, _, ok := strings.Cut(m.Handler, "."); ok && cls != "" && unicode.IsUpper(rune(cls[0])) {
			add(cls)
		}
	}
	return keys
}

var commonTypes = map[string]bool{
	"String": true, "Object": true, "Map": true, "List": true, "Integer": true, "Long": true,
	"Boolean": true, "Void": true, "ResponseEntity": true, "Mono": true, "Flux": true,
	"Observable": true, "Promise": true, "Message": true, "JsonNode": true, "Any": true,
}

// routeTerm is the literal part of a route, up to its first variable
// segment, when that is specific enough to look for: two segments or
// more.
func routeTerm(route string) string {
	var keep []string
	for seg := range strings.SplitSeq(strings.Trim(route, "/"), "/") {
		if seg == "" || strings.ContainsAny(seg, "{}?*") {
			break
		}
		keep = append(keep, seg)
	}
	if len(keep) < 2 {
		return ""
	}
	return "/" + strings.Join(keep, "/")
}

// Xref answers a cross-reference query on the code, and lists the
// documentation pages that mention each flow.
func (s *Sources) Xref(ctx context.Context, q XrefQuery) (XrefResult, error) {
	if s == nil || s.Code == nil {
		return XrefResult{Disabled: true}, nil
	}
	res, err := s.Code.Xref(ctx, q)
	if err != nil || len(s.Docs) == 0 {
		return res, err
	}
	n := min(len(res.Flows), maxXrefDocFlow)
	res.Docs = make([][]PageRef, n)
	for i := range n {
		res.Docs[i] = s.docsMentioning(ctx, flowKeys(res.Flows[i]))
	}
	return res, nil
}

// docsMentioning returns the pages mentioning the most of the given
// terms.
func (s *Sources) docsMentioning(ctx context.Context, terms []string) []PageRef {
	type scored struct {
		ref   PageRef
		count int
	}
	var all []scored
	for _, d := range s.Docs {
		counts := map[string]int{}
		var order []string
		for _, t := range terms {
			files, err := d.Mentions(ctx, t, 20)
			if err != nil {
				continue
			}
			for _, f := range files {
				if counts[f] == 0 {
					order = append(order, f)
				}
				counts[f]++
			}
		}
		for _, ref := range d.pageRefs(ctx, order) {
			all = append(all, scored{ref, counts[ref.Path]})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].count > all[j].count })
	var out []PageRef
	for _, sc := range all {
		if len(out) == maxXrefDocs {
			break
		}
		out = append(out, sc.ref)
	}
	return out
}

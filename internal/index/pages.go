package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/index/docs"
)

// Sources of indexed files.
const (
	sourceCode = "code"
	sourceDocs = "docs"
)

// pageRow is a documentation page as stored.
type pageRow struct {
	Path        string
	Kind        string
	PageID      string
	Title       string
	Breadcrumbs []string
	URL         string
	Version     int
	Updated     string
	Space       string
	Labels      []string
	Markdown    string
	Links       []docs.Link
	Attachments []docs.Attachment
	// Parent is the path of the page above, relative to the root.
	Parent string
}

func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return "[]"
	}
	return string(b)
}

func storePage(ctx context.Context, tx *sql.Tx, fileID int64, p *pageRow) error {
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO pages(file_id, kind, page_id, title, breadcrumbs, url,
		version, updated, space, labels, markdown, links, attachments, parent)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		fileID, p.Kind, p.PageID, p.Title, jsonText(p.Breadcrumbs), p.URL, p.Version, p.Updated, p.Space,
		jsonText(p.Labels), p.Markdown, jsonText(p.Links), jsonText(p.Attachments), p.Parent)
	if err != nil {
		return fmt.Errorf("store page: %w", err)
	}
	return nil
}

const pageColumns = `f.path, p.kind, p.page_id, p.title, p.breadcrumbs, p.url, p.version, p.updated,
	p.space, p.labels, p.links, p.attachments, p.parent`

func scanPage(row interface{ Scan(...any) error }, withText bool) (pageRow, error) {
	var p pageRow
	var crumbs, labels, links, atts string
	dest := []any{
		&p.Path, &p.Kind, &p.PageID, &p.Title, &crumbs, &p.URL, &p.Version, &p.Updated,
		&p.Space, &labels, &links, &atts, &p.Parent,
	}
	if withText {
		dest = append(dest, &p.Markdown)
	}
	if err := row.Scan(dest...); err != nil {
		return p, err
	}
	_ = json.Unmarshal([]byte(crumbs), &p.Breadcrumbs)
	_ = json.Unmarshal([]byte(labels), &p.Labels)
	_ = json.Unmarshal([]byte(links), &p.Links)
	_ = json.Unmarshal([]byte(atts), &p.Attachments)
	return p, nil
}

// page returns the page stored for a file, with or without its text.
func (s *store) page(ctx context.Context, path string, withText bool) (pageRow, bool, error) {
	cols := pageColumns
	if withText {
		cols += ", p.markdown"
	}
	p, err := scanPage(s.db.QueryRowContext(ctx, `SELECT `+cols+`
		FROM pages p JOIN files f ON f.id = p.file_id WHERE f.path = ?`, path), withText)
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	return p, err == nil, err
}

// pages returns the pages matching a condition on p (pages) and f
// (files), without their text.
func (s *store) pages(ctx context.Context, where string, limit int, args ...any) ([]pageRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+pageColumns+`
		FROM pages p JOIN files f ON f.id = p.file_id WHERE `+where+` ORDER BY p.title, f.path LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pageRow
	for rows.Next() {
		p, err := scanPage(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// mentions returns the files whose chunks contain a term as a phrase, in
// their symbols or text.
func (s *store) mentions(ctx context.Context, term string, limit int) ([]string, error) {
	words := identifiers(term)
	if len(words) == 0 {
		return nil, nil
	}
	for i, w := range words {
		words[i] = strings.ReplaceAll(w, `"`, `""`)
	}
	query := `{symbol body} : "` + strings.Join(words, " ") + `"`
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT f.path
		FROM chunks_fts JOIN chunks c ON c.id = chunks_fts.rowid JOIN files f ON f.id = c.file_id
		WHERE chunks_fts MATCH ? LIMIT ?`, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PageRef names a documentation page.
type PageRef struct {
	Source      string   `json:"source"`
	Path        string   `json:"path"`
	Kind        string   `json:"kind,omitempty"`
	ID          string   `json:"id,omitempty"`
	Title       string   `json:"title"`
	Breadcrumbs []string `json:"breadcrumbs,omitempty"`
	URL         string   `json:"url,omitempty"`
}

// Label is the page's breadcrumbs and title.
func (r PageRef) Label() string {
	return strings.Join(append(slices.Clone(r.Breadcrumbs), r.Title), " › ")
}

// DocPage is a documentation page with its text and neighbours.
type DocPage struct {
	PageRef
	Version     int               `json:"version,omitempty"`
	Updated     string            `json:"updated,omitempty"`
	Space       string            `json:"space,omitempty"`
	Labels      []string          `json:"labels,omitempty"`
	Markdown    string            `json:"markdown"`
	Links       []docs.Link       `json:"links,omitempty"`
	Attachments []docs.Attachment `json:"attachments,omitempty"`
	Parent      *PageRef          `json:"parent,omitempty"`
	Children    []PageRef         `json:"children,omitempty"`
	// RelatedCode lists code files naming what the page describes.
	RelatedCode []RelatedFile `json:"related_code,omitempty"`
}

// RelatedFile is a code file that mentions terms of a page.
type RelatedFile struct {
	Path  string   `json:"path"`
	Terms []string `json:"terms"`
}

// PageLookup is the outcome of finding a page: the page, or the
// candidates when the reference is ambiguous.
type PageLookup struct {
	Page       *DocPage  `json:"page,omitempty"`
	Candidates []PageRef `json:"candidates,omitempty"`
}

func (s *Service) ref(p pageRow) PageRef {
	return PageRef{
		Source: s.Name(), Path: p.Path, Kind: p.Kind, ID: p.PageID, Title: p.Title,
		Breadcrumbs: p.Breadcrumbs, URL: p.URL,
	}
}

// pageRefs returns references to the pages of the given files, keeping
// their order and skipping files that are not pages.
func (s *Service) pageRefs(ctx context.Context, paths []string) []PageRef {
	var out []PageRef
	for _, p := range paths {
		if row, ok, err := s.store.page(ctx, p, false); err == nil && ok {
			out = append(out, s.ref(row))
		}
	}
	return out
}

const maxCandidates = 20

// Page finds a page of a documentation source by ID, path, title, or a
// part of its title. A title may be given with its breadcrumbs ("Filters
// › date").
func (s *Service) Page(ctx context.Context, ref string) (PageLookup, error) {
	ref = strings.TrimSpace(ref)
	if !s.opts.Docs || ref == "" {
		return PageLookup{}, nil
	}
	title, parents := ref, []string(nil)
	for _, sep := range []string{"›", " > ", "/"} {
		if strings.Contains(ref, sep) && !strings.ContainsAny(ref, ".") {
			parts := strings.Split(ref, sep)
			for i := range parts {
				parts[i] = strings.TrimSpace(parts[i])
			}
			title, parents = parts[len(parts)-1], parts[:len(parts)-1]
			break
		}
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(title) + "%"
	steps := []struct {
		where string
		args  []any
	}{
		{"p.page_id = ?", []any{ref}},
		{"f.path = ?", []any{ref}},
		{"p.kind = 'page' AND lower(p.title) = lower(?)", []any{title}},
		{`p.kind = 'page' AND p.title LIKE ? ESCAPE '\'`, []any{like}},
	}
	for _, st := range steps {
		rows, err := s.store.pages(ctx, st.where, maxCandidates, st.args...)
		if err != nil {
			return PageLookup{}, err
		}
		rows = withParents(rows, parents)
		switch {
		case len(rows) == 1:
			p, err := s.loadPage(ctx, rows[0].Path)
			return PageLookup{Page: p}, err
		case len(rows) > 1:
			var out PageLookup
			for _, r := range rows {
				out.Candidates = append(out.Candidates, s.ref(r))
			}
			return out, nil
		}
	}
	return PageLookup{}, nil
}

// withParents keeps pages whose breadcrumbs end with the given titles.
func withParents(rows []pageRow, parents []string) []pageRow {
	if len(parents) == 0 {
		return rows
	}
	var out []pageRow
	for _, r := range rows {
		if len(r.Breadcrumbs) < len(parents) {
			continue
		}
		tail := r.Breadcrumbs[len(r.Breadcrumbs)-len(parents):]
		ok := true
		for i := range parents {
			if !strings.EqualFold(tail[i], parents[i]) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, r)
		}
	}
	return out
}

func (s *Service) loadPage(ctx context.Context, path string) (*DocPage, error) {
	row, ok, err := s.store.page(ctx, path, true)
	if err != nil || !ok {
		return nil, err
	}
	p := &DocPage{
		PageRef: s.ref(row), Version: row.Version, Updated: row.Updated, Space: row.Space,
		Labels: row.Labels, Markdown: row.Markdown, Links: row.Links, Attachments: row.Attachments,
	}
	if row.Parent != "" {
		if parent, ok, err := s.store.page(ctx, row.Parent, false); err == nil && ok {
			ref := s.ref(parent)
			p.Parent = &ref
		}
	}
	children, err := s.store.pages(ctx, "p.parent = ? AND p.kind = 'page'", 500, path)
	if err != nil {
		return nil, err
	}
	for _, c := range children {
		p.Children = append(p.Children, s.ref(c))
	}
	return p, nil
}

// Mentions returns the files whose text contains term as a phrase.
func (s *Service) Mentions(ctx context.Context, term string, limit int) ([]string, error) {
	return s.store.mentions(ctx, term, limit)
}

// pageLines returns lines [from, to] (1-based) of a stored page's text.
func pageLines(markdown string, from, to int) string {
	lines := strings.Split(markdown, "\n")
	from = max(from, 1)
	to = min(to, len(lines))
	if from > to {
		return ""
	}
	out := lines[from-1 : to]
	const maxLine = 300
	for i, l := range out {
		if len(l) > maxLine {
			out[i] = l[:maxLine] + "…"
		}
	}
	return strings.Join(out, "\n")
}

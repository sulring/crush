package index

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// copyWiki copies the page-bundle fixture to a temporary directory.
func copyWiki(t *testing.T) string {
	t.Helper()
	src := filepath.Join("docs", "testdata", "wiki")
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	require.NoError(t, err)
	return dst
}

func newDocsService(t *testing.T, root string, emb Embedder) *Service {
	t.Helper()
	opts := Options{Root: root, Dir: filepath.Join(t.TempDir(), "idx"), Docs: true, Name: "wiki"}
	if emb != nil {
		opts.Embedder = emb
		opts.EmbeddingID = "fake"
		opts.QueryPrefix = "Q:"
	}
	s, err := Open(t.Context(), opts)
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}

func TestDocsSourceIndexesPagesAndAttachments(t *testing.T) {
	root := copyWiki(t)
	emb := &fakeEmbedder{}
	s := newDocsService(t, root, emb)
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))

	st, err := s.Status(t.Context())
	require.NoError(t, err)
	require.Equal(t, "wiki", st.Source)
	// Four pages, a JSON attachment and a diagram; no metadata, images
	// or second renderings.
	require.EqualValues(t, 6, st.Files)

	res, err := s.Search(t.Context(), Query{Text: "Standard-Zeitzone UTC"})
	require.NoError(t, err)
	require.NotEmpty(t, res.Hits)
	h := res.Hits[0]
	require.NotNil(t, h.Page)
	require.Equal(t, "Guides › dateFilter", h.Page.Label())
	require.Equal(t, "101", h.Page.ID)
	require.Equal(t, 7, h.Version)
	require.Contains(t, h.Snippet, "Standard-Zeitzone", "snippets come from the converted text, not the HTML")
	require.NotContains(t, h.Snippet, "<div")

	// The breadcrumbs are searchable.
	res, err = s.Search(t.Context(), Query{Text: "Ops Deploy"})
	require.NoError(t, err)
	require.Equal(t, "Guides › Ops › Deploy", res.Hits[0].Page.Label())

	// Attachments are found as part of their page.
	res, err = s.Search(t.Context(), Query{Text: "access.url logs"})
	require.NoError(t, err)
	require.Equal(t, "Guides › Ops › attachment: Ops Dashboard.json", res.Hits[0].Page.Label())

	// Credentials are masked before storing and embedding; references
	// to them are kept.
	look, err := s.Page(t.Context(), "102")
	require.NoError(t, err)
	require.NotNil(t, look.Page)
	require.Contains(t, look.Page.Markdown, "password: [masked]")
	require.Contains(t, look.Page.Markdown, "${DB_PASSWORD}")
	emb.mu.Lock()
	for _, text := range emb.texts {
		require.NotContains(t, text, "hunter2secret")
	}
	emb.mu.Unlock()

	// A sync with nothing changed converts and embeds nothing again.
	before := emb.count()
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	require.Equal(t, before, emb.count())
}

func TestDocsPageLookup(t *testing.T) {
	root := copyWiki(t)
	s := newDocsService(t, root, nil)
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	ctx := t.Context()

	look, err := s.Page(ctx, "100")
	require.NoError(t, err)
	require.NotNil(t, look.Page)
	require.Equal(t, "Guides", look.Page.Title)
	require.Nil(t, look.Page.Parent)
	var children []string
	for _, c := range look.Page.Children {
		children = append(children, c.Title)
	}
	require.Equal(t, []string{"Ops", "dateFilter"}, children)

	look, err = s.Page(ctx, "datefilter")
	require.NoError(t, err)
	require.NotNil(t, look.Page, "titles match regardless of case")
	require.Equal(t, "Guides", look.Page.Parent.Title)
	require.Equal(t, "https://wiki.example.org/pages/viewpage.action?pageId=101", look.Page.URL)

	look, err = s.Page(ctx, "Ops › Deploy")
	require.NoError(t, err)
	require.NotNil(t, look.Page)
	require.Equal(t, "103", look.Page.ID)

	look, err = s.Page(ctx, "Guides_100/children/Ops_102/content_view.html")
	require.NoError(t, err)
	require.NotNil(t, look.Page)
	require.Equal(t, "Ops", look.Page.Title)

	// A fragment matching several titles returns the candidates.
	look, err = s.Page(ctx, "e")
	require.NoError(t, err)
	require.Nil(t, look.Page)
	require.GreaterOrEqual(t, len(look.Candidates), 2)

	look, err = s.Page(ctx, "no such page")
	require.NoError(t, err)
	require.Nil(t, look.Page)
	require.Empty(t, look.Candidates)
}

func TestDocsFollowRenamesAndDeletions(t *testing.T) {
	root := copyWiki(t)
	s := newDocsService(t, root, nil)
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))

	// Renaming a page renames the breadcrumbs of the pages below it,
	// although their files did not change.
	writeFile(t, root, "Guides_100/metadata.json", `{"id":"100","title":"Handbook"}`)
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	look, err := s.Page(t.Context(), "103")
	require.NoError(t, err)
	require.Equal(t, "Handbook › Ops › Deploy", look.Page.Label())

	require.NoError(t, os.RemoveAll(filepath.Join(root, "Guides_100/children/Ops_102/children/Deploy_103")))
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	look, err = s.Page(t.Context(), "103")
	require.NoError(t, err)
	require.Nil(t, look.Page)
}

func TestSourcesLinkDocsAndCode(t *testing.T) {
	project := copyProject(t)
	writeFile(t, project, "playout/src/main/groovy/com/example/playout/Filters.groovy", `package com.example.playout

class TemplateFilters {
    Map filters() {
        [dateFilter: new ZonedDateFilter()]
    }
}
`)
	code := newTestService(t, project, nil)
	require.NoError(t, code.Sync(t.Context(), time.Second, nil))
	wiki := newDocsService(t, copyWiki(t), nil)
	require.NoError(t, wiki.Sync(t.Context(), time.Second, nil))
	src := &Sources{Code: code, Docs: []*Service{wiki}}
	ctx := t.Context()

	// A page names the code it describes.
	look, err := src.Page(ctx, "wiki:dateFilter")
	require.NoError(t, err)
	require.NotNil(t, look.Page)
	require.NotEmpty(t, look.Page.RelatedCode)
	require.Equal(t, "playout/src/main/groovy/com/example/playout/Filters.groovy", look.Page.RelatedCode[0].Path)
	require.Contains(t, look.Page.RelatedCode[0].Terms, "dateFilter")

	// A page mentioning a queue of the project lists the code around it.
	look, err = src.Page(ctx, "Ops")
	require.NoError(t, err)
	var related []string
	for _, r := range look.Page.RelatedCode {
		related = append(related, strings.Join(r.Terms, ","))
	}
	require.Contains(t, strings.Join(related, " "), "playout.schedule")

	// And the queue's flow lists the page.
	res, err := src.Xref(ctx, XrefQuery{Text: "playout.schedule", Kind: "amqp"})
	require.NoError(t, err)
	require.NotEmpty(t, res.Flows)
	require.NotEmpty(t, res.Docs)
	require.Equal(t, "Guides › Ops", res.Docs[0][0].Label())

	// Searching everything returns code and docs side by side, docs
	// with half the results.
	sections, err := src.Search(ctx, Query{Text: "date filter time zone", Limit: 4})
	require.NoError(t, err)
	require.Len(t, sections, 2)
	require.Equal(t, "code", sections[0].Source)
	require.Equal(t, "wiki", sections[1].Source)
	require.LessOrEqual(t, len(sections[1].Hits), 2)

	sections, err = src.Search(ctx, Query{Text: "date filter", Source: "docs"})
	require.NoError(t, err)
	require.Len(t, sections, 1)
	require.Equal(t, "wiki", sections[0].Source)

	_, err = src.Search(ctx, Query{Text: "x", Source: "confluence"})
	require.ErrorContains(t, err, "unknown source")
}

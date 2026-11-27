package docs

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func wikiLayout(t *testing.T) (*Layout, string) {
	t.Helper()
	root, err := filepath.Abs("testdata/wiki")
	require.NoError(t, err)
	return NewLayout(root, nil), root
}

func TestClassify(t *testing.T) {
	t.Parallel()
	l, root := wikiLayout(t)
	at := func(p string) string { return filepath.Join(root, filepath.FromSlash(p)) }

	require.Equal(t, PageFile, l.Classify(at("Guides_100/content_view.html")))
	// The storage rendering is the fallback, not a second page.
	require.Equal(t, Skip, l.Classify(at("Guides_100/content_storage.html")))
	require.Equal(t, Skip, l.Classify(at("Guides_100/metadata.json")))
	require.Equal(t, PageFile, l.Classify(at("Guides_100/children/Ops_102/children/Deploy_103/content_storage.html")))
	require.Equal(t, AttachmentFile, l.Classify(at("Guides_100/children/Ops_102/attachments/Ops_Dashboard.json")))
	// A draw.io diagram without an extension is recognized by content.
	require.Equal(t, AttachmentFile, l.Classify(at("Guides_100/children/Ops_102/attachments/flow")))
	require.Equal(t, Skip, l.Classify(at("Guides_100/children/Ops_102/attachments/Screen_Shot_1.png")))
}

func TestLoadConfluenceView(t *testing.T) {
	t.Parallel()
	l, root := wikiLayout(t)
	p, fp, err := l.Load(filepath.Join(root, "Guides_100/children/dateFilter_101/content_view.html"), 1<<20)
	require.NoError(t, err)
	require.NotEmpty(t, fp)

	require.Equal(t, KindPage, p.Kind)
	require.Equal(t, "101", p.ID)
	require.Equal(t, "dateFilter", p.Title)
	require.Equal(t, 7, p.Version)
	require.Equal(t, []string{"Guides"}, p.Breadcrumbs)
	require.Equal(t, "Guides › dateFilter", p.Label())
	require.Equal(t, filepath.Join(root, "Guides_100/content_view.html"), p.Parent)
	require.Equal(t, []Link{{ID: "200", Title: "now"}}, p.Links)

	md := p.Markdown
	require.True(t, strings.HasPrefix(md, "# dateFilter\n"))
	require.Contains(t, md, "> **Info:**\n>\n> Die Standard-Zeitzone ist _UTC_.")
	require.Contains(t, md, "## Syntax\n\n```\n{{ value | dateFilter(\"yyyy-MM-dd\", timeZone=\"GMT\") }}\n{{ a > b }}\n```")
	require.Contains(t, md, "| format | Das Zielformat.<br>Optionaler Parameter |")
	require.Contains(t, md, "[image: shot.png]")
	require.Contains(t, md, "mit der now Funktion")
	require.NotContains(t, md, "brush")
	require.NotContains(t, md, "aui-icon")
}

func TestLoadConfluenceStorageMatchesView(t *testing.T) {
	t.Parallel()
	dir, err := filepath.Abs("testdata/wiki/Guides_100/children/dateFilter_101")
	require.NoError(t, err)
	view, err := os.ReadFile(filepath.Join(dir, "content_view.html"))
	require.NoError(t, err)
	storage, err := os.ReadFile(filepath.Join(dir, "content_storage.html"))
	require.NoError(t, err)

	v, s := ConvertHTML(view), ConvertHTML(storage)
	require.Equal(t, v.Markdown, s.Markdown)
	require.Equal(t, []Link{{Title: "now"}}, s.Links)
}

func TestLoadStorageMacros(t *testing.T) {
	t.Parallel()
	l, root := wikiLayout(t)
	p, _, err := l.Load(filepath.Join(root, "Guides_100/children/Ops_102/children/Deploy_103/content_storage.html"), 1<<20)
	require.NoError(t, err)
	require.Equal(t, "103", p.ID)
	require.Equal(t, 4, p.Version)
	require.Equal(t, "2026-10-01T10:00:00Z", p.Updated)
	require.Equal(t, []string{"ops"}, p.Labels)
	require.Equal(t, []string{"Guides", "Ops"}, p.Breadcrumbs)
	// A self-closing macro does not swallow what follows it.
	require.Contains(t, p.Markdown, "## Steps\n\nRun the pipeline.")
	require.Contains(t, p.Markdown, "> **Warning: Careful**\n>\n> Never on Fridays.")
	require.Contains(t, p.Markdown, "OPS-42")
}

func TestChildrenMacroDropped(t *testing.T) {
	t.Parallel()
	l, root := wikiLayout(t)
	p, _, err := l.Load(filepath.Join(root, "Guides_100/content_view.html"), 1<<20)
	require.NoError(t, err)
	require.Equal(t, "# Guides\n\nCustom template filters available in the _Feeds_ system.\n", p.Markdown)
	require.Empty(t, p.Breadcrumbs)
	require.Empty(t, p.Parent)
}

func TestAttachments(t *testing.T) {
	t.Parallel()
	l, root := wikiLayout(t)
	ops := filepath.Join(root, "Guides_100/children/Ops_102")

	p, _, err := l.Load(filepath.Join(ops, "content_view.html"), 1<<20)
	require.NoError(t, err)
	// Saved file names differ from the titles in metadata.
	require.Equal(t, []Attachment{
		{Title: "Ops Dashboard.json", File: "attachments/Ops_Dashboard.json", MediaType: "application/octet-stream", FileSize: 120},
		{Title: "Screen Shot 1.png", File: "attachments/Screen_Shot_1.png", MediaType: "image/png", FileSize: 10},
		{Title: "flow", File: "attachments/flow", MediaType: "application/vnd.jgraph.mxfile", FileSize: 300},
	}, p.Attachments)

	a, _, err := l.Load(filepath.Join(ops, "attachments/Ops_Dashboard.json"), 1<<20)
	require.NoError(t, err)
	require.Equal(t, KindAttachment, a.Kind)
	require.Equal(t, "Guides › Ops › attachment: Ops Dashboard.json", a.Label())
	require.Equal(t, filepath.Join(ops, "content_view.html"), a.Parent)
	require.Equal(t, "Ops_Dashboard.json", a.TextName)
	require.Contains(t, a.Markdown, `access.url LIKE`)

	d, _, err := l.Load(filepath.Join(ops, "attachments/flow"), 1<<20)
	require.NoError(t, err)
	require.Equal(t, "## Diagram: Overview\n\n- api\n- playout service\n- schedule.updated", d.Markdown)

	_, _, err = l.Load(filepath.Join(ops, "attachments/Ops_Dashboard.json"), 10)
	require.Error(t, err, "attachments over the size limit are skipped")
}

func TestDrawioCompressed(t *testing.T) {
	t.Parallel()
	model := `<mxGraphModel><root><mxCell id="2" value="Rabbit&lt;br&gt;exchange"/><UserObject label="Feed API" id="3"/></root></mxGraphModel>`
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.DefaultCompression)
	require.NoError(t, err)
	_, err = w.Write([]byte(url.QueryEscape(model)))
	require.NoError(t, err)
	require.NoError(t, w.Close())
	file := `<mxfile><diagram name="Flow">` + base64.StdEncoding.EncodeToString(buf.Bytes()) + `</diagram></mxfile>`
	require.Equal(t, "## Diagram: Flow\n\n- Rabbit exchange\n- Feed API", DrawioText([]byte(file)))
}

func TestFingerprintFollowsAncestors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	parent := filepath.Join(root, "Parent_1")
	child := filepath.Join(parent, "children", "Child_2")
	require.NoError(t, os.MkdirAll(child, 0o755))
	write := func(p, s string) { require.NoError(t, os.WriteFile(p, []byte(s), 0o644)) }
	write(filepath.Join(parent, MetadataFile), `{"id":"1","title":"Parent"}`)
	write(filepath.Join(parent, "content_view.html"), `<p>parent</p>`)
	write(filepath.Join(child, MetadataFile), `{"id":"2","title":"Child"}`)
	write(filepath.Join(child, "content_view.html"), `<p>child</p>`)

	l := NewLayout(root, nil)
	page := filepath.Join(child, "content_view.html")
	p1, fp1, err := l.Load(page, 1<<20)
	require.NoError(t, err)
	require.Equal(t, "Parent › Child", p1.Label())

	write(filepath.Join(parent, MetadataFile), `{"id":"1","title":"Renamed"}`)
	l.Reset()
	p2, fp2, err := l.Load(page, 1<<20)
	require.NoError(t, err)
	require.Equal(t, "Renamed › Child", p2.Label())
	require.NotEqual(t, fp1, fp2)
}

func TestPlainTrees(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("testdata/handbook")
	require.NoError(t, err)
	l := NewLayout(root, nil)

	p, _, err := l.Load(filepath.Join(root, "guides/install.md"), 1<<20)
	require.NoError(t, err)
	require.Equal(t, "Installing the client", p.Title)
	require.Equal(t, "2026-01-02", p.Updated)
	require.Equal(t, []string{"setup"}, p.Labels)
	require.Equal(t, []string{"guides"}, p.Breadcrumbs)
	require.Equal(t, "# Installing the client\n\nRun `npm ci` in `client/`.\n", p.Markdown)

	h, _, err := l.Load(filepath.Join(root, "guides/notes.html"), 1<<20)
	require.NoError(t, err)
	require.Equal(t, "Release notes", h.Title)
	// The page already starts with its title; navigation and footer go.
	require.Equal(t, "# Release notes\n\nVersion 2 adds **retries**.\n", h.Markdown)

	r, _, err := l.Load(filepath.Join(root, "README.md"), 1<<20)
	require.NoError(t, err)
	require.Equal(t, "Handbook", r.Title)
	require.Empty(t, r.Breadcrumbs)
}

func TestCodeTerms(t *testing.T) {
	t.Parallel()
	md := "# replacePlaceholders\n\nCalls `ScheduleService.update` and posts to /api/v1/schedules/{id}.\n" +
		"See _timeZone_ and the playout.events exchange, z.B. here, or index.html.\n" +
		"```\n{{ entry.contentDate | date }}\n```\n"
	terms := CodeTerms("replacePlaceholders", md)
	require.Equal(t, []string{
		"replacePlaceholders", "/api/v1/schedules", "ScheduleService.update", "timeZone",
		"playout.events", "entry.contentDate",
	}, terms)
	require.Empty(t, CodeTerms("Deployment guide", "Just prose here."))
}

func TestParseMetadataShapes(t *testing.T) {
	t.Parallel()
	// Fields flattened by a crawler.
	m := parseMetadata([]byte(`{
		"id": "7", "title": "Deploy", "version": 3, "when": "2026-11-20T09:00:00.000+01:00",
		"space_key": "DOC", "labels": ["ops", "howto"],
		"attachments": [{"title": "Shot 1.png", "filename": "Shot_1.png", "mediaType": "image/png", "fileSize": 12}]
	}`))
	require.Equal(t, "7", m.ID)
	require.Equal(t, 3, m.Version)
	require.Equal(t, "2026-11-20T09:00:00.000+01:00", m.Updated)
	require.Equal(t, "DOC", m.Space)
	require.Equal(t, []string{"ops", "howto"}, m.Labels)
	require.Equal(t, []Attachment{{Title: "Shot 1.png", File: "Shot_1.png", MediaType: "image/png", FileSize: 12}}, m.Attachments)

	// Confluence's REST shapes kept as they are.
	m = parseMetadata([]byte(`{
		"id": 8, "title": "Ops",
		"version": {"number": 9, "when": "2026-10-01T10:00:00.000Z"},
		"space": {"key": "OPS", "name": "Operations"},
		"metadata": {"labels": {"results": [{"prefix": "global", "name": "runbook"}]}},
		"attachments": {"results": [{"title": "a.json", "extensions": {"mediaType": "application/json", "fileSize": 5}}]}
	}`))
	require.Equal(t, "8", m.ID)
	require.Equal(t, 9, m.Version)
	require.Equal(t, "2026-10-01T10:00:00.000Z", m.Updated)
	require.Equal(t, "OPS", m.Space)
	require.Equal(t, []string{"runbook"}, m.Labels)
	require.Equal(t, []Attachment{{Title: "a.json", MediaType: "application/json", FileSize: 5}}, m.Attachments)

	// The fields as a crawler writes them from the REST API, with nulls
	// for what is missing.
	m = parseMetadata([]byte(`{
		"id": "9", "title": "Dash", "version": 2, "url": "https://wiki.example.org/x",
		"updated": "2026-10-28T11:32:04.123+01:00", "space": "CoDisHelp", "labels": [],
		"attachments": [
			{"title": "Shot 1.png", "mediaType": "image/png", "fileSize": 3, "file": "Shot_1.png"},
			{"title": "lost.json", "mediaType": "application/json", "fileSize": 4, "file": null}
		]
	}`))
	require.Equal(t, "2026-10-28T11:32:04.123+01:00", m.Updated)
	require.Equal(t, "CoDisHelp", m.Space)
	require.Empty(t, m.Labels)
	require.Equal(t, "Shot_1.png", m.Attachments[0].File)
	require.Empty(t, m.Attachments[1].File)
	m = parseMetadata([]byte(`{"id": "10", "version": 1, "updated": null, "space": null, "labels": []}`))
	require.Empty(t, m.Updated)
	require.Empty(t, m.Space)

	// Garbage is not an error, just no metadata.
	require.Equal(t, &metadata{}, parseMetadata([]byte(`not json`)))
}

func TestAttachmentFileNamedInMetadata(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, AttachmentsDir), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, AttachmentsDir, "x-1.png"), []byte("x"), 0o644))
	got := resolveAttachments(dir, []Attachment{
		{Title: "Diagram (final).png", File: "x-1.png"},
		{Title: "x 1.png", File: "missing.png"},
	})
	require.Equal(t, "attachments/x-1.png", got[0].File, "the saved name from metadata wins")
	require.Equal(t, "attachments/x-1.png", got[1].File, "a missing file falls back to matching the title")
}

// Package docs turns documentation trees into pages for the search index:
// Markdown and HTML files, and page bundles as wiki crawlers write them
// (a directory per page with metadata.json, the page content, an
// attachments directory and child page directories). Confluence markup,
// rendered or in storage format, is converted to clean Markdown.
package docs

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Version identifies the conversion rules. Bump it whenever a change
// would turn an unchanged page into different text, so indexes convert
// their pages again.
const Version = 1

// MetadataFile marks a page bundle directory.
const MetadataFile = "metadata.json"

// DefaultContentFiles are the files holding a bundle's content, in order
// of preference.
var DefaultContentFiles = []string{
	"content_view.html", "content_storage.html", "content.html", "content.md",
	"index.md", "index.html", "README.md",
}

// AttachmentsDir holds a bundle's attachments.
const AttachmentsDir = "attachments"

// Page kinds.
const (
	KindPage       = "page"
	KindAttachment = "attachment"
)

// Link is a reference from a page to another page of the same wiki.
type Link struct {
	ID    string `json:"id,omitempty"`
	Title string `json:"title,omitempty"`
}

// Attachment is a file attached to a page.
type Attachment struct {
	Title     string `json:"title"`
	File      string `json:"file,omitempty"`
	MediaType string `json:"mediaType,omitempty"`
	FileSize  int64  `json:"fileSize,omitempty"`
}

// Page is a documentation page, or a text attachment of one, ready to
// index.
type Page struct {
	Kind  string
	ID    string
	Title string
	URL   string
	// Version and Updated tell how current the page is, when known.
	Version int
	Updated string
	Space   string
	Labels  []string
	// Breadcrumbs are the titles of the pages above this one.
	Breadcrumbs []string
	// Markdown is the page's text: Markdown for pages, the file's text
	// for attachments.
	Markdown    string
	Links       []Link
	Attachments []Attachment
	// Parent is the file of the page above this one, or of the page an
	// attachment belongs to; empty at the top.
	Parent string
	// TextName is the name the text is chunked as: "page.md" for pages,
	// the file name for attachments, so their format is recognized.
	TextName string
}

// Label is the page's place in the documentation: its breadcrumbs and
// title.
func (p Page) Label() string {
	return strings.Join(append(slices.Clone(p.Breadcrumbs), p.Title), " › ")
}

// metadata is a bundle's metadata.json. Every field is optional.
type metadata struct {
	ID          flexString   `json:"id"`
	Title       string       `json:"title"`
	URL         string       `json:"url"`
	Version     flexInt      `json:"version"`
	Updated     string       `json:"updated"`
	Space       string       `json:"space"`
	Labels      []string     `json:"labels"`
	Breadcrumbs []string     `json:"breadcrumbs"`
	Attachments []Attachment `json:"attachments"`
}

// flexString accepts a JSON string or number.
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = flexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return nil //nolint:nilerr // Ignore values of other types.
	}
	*f = flexString(n.String())
	return nil
}

// flexInt accepts a JSON number, a numeric string, or an object with a
// number field ({"number": 7}, as Confluence returns versions).
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	var n int
	if err := json.Unmarshal(b, &n); err == nil {
		*f = flexInt(n)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		n, _ = strconv.Atoi(s)
		*f = flexInt(n)
		return nil
	}
	var obj struct {
		Number int `json:"number"`
	}
	_ = json.Unmarshal(b, &obj)
	*f = flexInt(obj.Number)
	return nil
}

// FileKind says what a file of a documentation tree is.
type FileKind int

const (
	// Skip is a file that is not indexed: metadata, alternative content
	// renderings, images.
	Skip FileKind = iota
	// PageFile holds a page.
	PageFile
	// AttachmentFile is a text attachment of a page.
	AttachmentFile
)

// Layout knows the structure of one documentation tree. It caches what
// it reads about directories; call Reset before a new scan.
type Layout struct {
	root         string
	contentFiles []string

	mu      sync.Mutex
	bundles map[string]string // directory → content file name, "" when not a bundle
	metas   map[string]*metadata
}

// NewLayout returns the layout of the tree at root. contentFiles
// overrides DefaultContentFiles.
func NewLayout(root string, contentFiles []string) *Layout {
	if len(contentFiles) == 0 {
		contentFiles = DefaultContentFiles
	}
	return &Layout{
		root:         filepath.Clean(root),
		contentFiles: contentFiles,
		bundles:      map[string]string{},
		metas:        map[string]*metadata{},
	}
}

// Reset forgets cached directory contents.
func (l *Layout) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.bundles = map[string]string{}
	l.metas = map[string]*metadata{}
}

// bundle returns the content file of a bundle directory, or "" when dir
// is not one. A bundle without content uses its metadata file.
func (l *Layout) bundle(dir string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if c, ok := l.bundles[dir]; ok {
		return c
	}
	content := ""
	if _, err := os.Stat(filepath.Join(dir, MetadataFile)); err == nil {
		content = MetadataFile
		for _, name := range l.contentFiles {
			if st, err := os.Stat(filepath.Join(dir, name)); err == nil && st.Mode().IsRegular() {
				content = name
				break
			}
		}
	}
	l.bundles[dir] = content
	return content
}

func (l *Layout) meta(dir string) *metadata {
	l.mu.Lock()
	if m, ok := l.metas[dir]; ok {
		l.mu.Unlock()
		return m
	}
	l.mu.Unlock()
	m := &metadata{}
	if b, err := os.ReadFile(filepath.Join(dir, MetadataFile)); err == nil {
		_ = json.Unmarshal(b, m)
	}
	l.mu.Lock()
	l.metas[dir] = m
	l.mu.Unlock()
	return m
}

func (l *Layout) inside(p string) bool {
	rel, err := filepath.Rel(l.root, p)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..")
}

// Classify says whether a file is a page, a text attachment, or neither.
func (l *Layout) Classify(abs string) FileKind {
	dir, name := filepath.Split(abs)
	dir = filepath.Clean(dir)
	if content := l.bundle(dir); content != "" {
		if name == content {
			return PageFile
		}
		return Skip
	}
	if filepath.Base(dir) == AttachmentsDir && l.bundle(filepath.Dir(dir)) != "" {
		if isTextAttachment(abs) {
			return AttachmentFile
		}
		return Skip
	}
	if isPageExt(name) {
		return PageFile
	}
	return Skip
}

func isPageExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown", ".html", ".htm":
		return true
	}
	return false
}

// isIndexFile reports whether a page file stands for its directory.
func isIndexFile(name string) bool {
	switch strings.ToLower(name) {
	case "index.md", "index.markdown", "index.html", "index.htm", "readme.md", "_index.md":
		return true
	}
	return false
}

// indexFileOf returns the file standing for dir in a plain tree, or "".
func indexFileOf(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() && isIndexFile(e.Name()) {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

// pageDir returns the directory a page file stands for: its bundle, or
// its directory for an index file; "" for other files.
func (l *Layout) pageDir(abs string) string {
	dir := filepath.Dir(abs)
	if l.bundle(dir) != "" || isIndexFile(filepath.Base(abs)) {
		return dir
	}
	return ""
}

// ancestors returns the titles of the pages above a page file, and the
// file of the nearest one.
func (l *Layout) ancestors(abs string) (crumbs []string, parent string) {
	start := filepath.Dir(abs)
	if d := l.pageDir(abs); d != "" {
		start = filepath.Dir(d)
	}
	for dir := start; l.inside(dir); dir = filepath.Dir(dir) {
		if content := l.bundle(dir); content != "" {
			crumbs = append(crumbs, l.bundleTitle(dir))
			if parent == "" {
				parent = filepath.Join(dir, content)
			}
			continue
		}
		if l.bundle(filepath.Dir(dir)) != "" {
			// A container inside a bundle, such as children/.
			continue
		}
		if idx := indexFileOf(dir); idx != "" && idx != abs {
			if parent == "" {
				parent = idx
			}
		}
		crumbs = append(crumbs, prettyName(filepath.Base(dir)))
	}
	slices.Reverse(crumbs)
	return crumbs, parent
}

func (l *Layout) bundleTitle(dir string) string {
	if t := strings.TrimSpace(l.meta(dir).Title); t != "" {
		return t
	}
	return titleFromDirName(filepath.Base(dir))
}

// titleFromDirName turns "Some_Page_123456" into "Some Page".
func titleFromDirName(name string) string {
	if i := strings.LastIndexByte(name, '_'); i > 0 && isDigits(name[i+1:]) {
		name = name[:i]
	}
	return prettyName(name)
}

func isDigits(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsDigit(r) }) < 0
}

func prettyName(name string) string {
	name = strings.TrimSuffix(name, filepath.Ext(name))
	return strings.TrimSpace(strings.NewReplacer("_", " ", "-", " ").Replace(name))
}

// Load reads a file Classify accepted. The fingerprint changes whenever
// anything the page is built from changes: its content, its metadata, or
// the titles above it.
func (l *Layout) Load(abs string, maxSize int64) (Page, []byte, error) {
	switch l.Classify(abs) {
	case PageFile:
		return l.loadPage(abs)
	case AttachmentFile:
		return l.loadAttachment(abs, maxSize)
	}
	return Page{}, nil, os.ErrNotExist
}

func (l *Layout) loadPage(abs string) (Page, []byte, error) {
	data, err := os.ReadFile(abs)
	if err != nil {
		return Page{}, nil, err
	}
	dir, name := filepath.Split(abs)
	dir = filepath.Clean(dir)
	p := Page{Kind: KindPage, TextName: "page.md"}
	var fp bytes.Buffer
	fp.Write(data)

	inBundle := l.bundle(dir) != ""
	if inBundle {
		raw, _ := os.ReadFile(filepath.Join(dir, MetadataFile))
		fp.Write(raw)
		m := l.meta(dir)
		p.ID, p.Title, p.URL = string(m.ID), strings.TrimSpace(m.Title), m.URL
		p.Version, p.Updated, p.Space, p.Labels = int(m.Version), m.Updated, m.Space, m.Labels
		p.Attachments = resolveAttachments(dir, m.Attachments)
	}

	var body, docTitle string
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html", ".htm":
		conv := ConvertHTML(data)
		body, docTitle, p.Links = conv.Markdown, conv.Title, conv.Links
	case ".md", ".markdown":
		var fm frontMatter
		fm, body = splitFrontMatter(string(data))
		if p.Title == "" {
			p.Title = fm.Title
		}
		if p.URL == "" {
			p.URL = fm.URL
		}
		if p.Updated == "" {
			p.Updated = fm.Updated
		}
		if p.ID == "" {
			p.ID = fm.ID
		}
		if len(p.Labels) == 0 {
			p.Labels = fm.Tags
		}
	}
	if p.Title == "" {
		p.Title = firstHeading(body)
	}
	if p.Title == "" {
		p.Title = docTitle
	}
	if p.Title == "" {
		if inBundle {
			p.Title = titleFromDirName(filepath.Base(dir))
		} else if isIndexFile(name) && l.inside(dir) {
			p.Title = prettyName(filepath.Base(dir))
		} else {
			p.Title = prettyName(name)
		}
	}

	p.Breadcrumbs, p.Parent = l.ancestors(abs)
	if inBundle {
		if m := l.meta(dir); len(m.Breadcrumbs) > 0 {
			p.Breadcrumbs = m.Breadcrumbs
		}
	}
	p.Markdown = withTitle(p.Title, body)
	fp.WriteString("\x00" + p.Label())
	return p, fp.Bytes(), nil
}

// withTitle puts the title on top of the page as its heading, so section
// paths start with it, unless the page already starts with it.
func withTitle(title, body string) string {
	body = strings.TrimSpace(body)
	if h := firstHeading(body); h != "" && strings.EqualFold(h, title) && strings.HasPrefix(body, "# ") {
		return body + "\n"
	}
	return "# " + title + "\n\n" + body + "\n"
}

func firstHeading(md string) string {
	inFence := false
	for line := range strings.SplitSeq(md, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inFence = !inFence
			continue
		}
		if !inFence && strings.HasPrefix(t, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(t, "# "))
		}
	}
	return ""
}

type frontMatter struct {
	ID      string   `yaml:"id"`
	Title   string   `yaml:"title"`
	URL     string   `yaml:"url"`
	Updated string   `yaml:"updated"`
	Tags    []string `yaml:"tags"`
}

func splitFrontMatter(s string) (frontMatter, string) {
	var fm frontMatter
	if !strings.HasPrefix(s, "---\n") && !strings.HasPrefix(s, "---\r\n") {
		return fm, s
	}
	rest := s[strings.IndexByte(s, '\n')+1:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return fm, s
	}
	raw := rest[:end]
	body := rest[end+4:]
	if i := strings.IndexByte(body, '\n'); i >= 0 {
		body = body[i+1:]
	} else {
		body = ""
	}
	var loose map[string]yaml.Node
	if yaml.Unmarshal([]byte(raw), &loose) != nil {
		return fm, s
	}
	// Scalars are taken as written: a date stays the date it was.
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := loose[k]; ok && v.Kind == yaml.ScalarNode {
				return v.Value
			}
		}
		return ""
	}
	fm.ID = str("id")
	fm.Title = str("title")
	fm.URL = str("url", "source", "source_url")
	fm.Updated = str("updated", "last_modified", "lastmod", "date")
	if tags, ok := loose["tags"]; ok && tags.Kind == yaml.SequenceNode {
		for _, t := range tags.Content {
			if t.Kind == yaml.ScalarNode {
				fm.Tags = append(fm.Tags, t.Value)
			}
		}
	}
	return fm, body
}

// resolveAttachments finds the saved file of each attachment. Crawlers
// often change file names (spaces to underscores), so names are compared
// by their letters and digits only, unless metadata names the file.
func resolveAttachments(dir string, atts []Attachment) []Attachment {
	if len(atts) == 0 {
		return nil
	}
	files := map[string]string{}
	if entries, err := os.ReadDir(filepath.Join(dir, AttachmentsDir)); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				files[normName(e.Name())] = e.Name()
			}
		}
	}
	out := make([]Attachment, len(atts))
	for i, a := range atts {
		out[i] = a
		if a.File == "" {
			a.File = files[normName(a.Title)]
		}
		if a.File != "" {
			out[i].File = filepath.ToSlash(filepath.Join(AttachmentsDir, filepath.Base(a.File)))
		}
	}
	return out
}

func normName(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

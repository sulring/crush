package docs

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"html"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// textAttachmentExts are attachments worth searching: data, config,
// scripts and diagrams, as opposed to images and office files.
var textAttachmentExts = map[string]bool{
	".json": true, ".xml": true, ".yaml": true, ".yml": true, ".txt": true,
	".csv": true, ".tsv": true, ".sql": true, ".md": true, ".properties": true,
	".drawio": true, ".conf": true, ".ini": true, ".toml": true, ".sh": true,
	".py": true, ".java": true, ".groovy": true, ".kt": true, ".ts": true,
	".js": true, ".log": true, ".graphql": true, ".proto": true, ".wsdl": true,
	".xsd": true, ".http": true,
}

func isTextAttachment(abs string) bool {
	ext := strings.ToLower(filepath.Ext(abs))
	if textAttachmentExts[ext] {
		return true
	}
	if ext != "" {
		return false
	}
	// draw.io diagrams are often attached without an extension.
	return isDrawio(abs)
}

func isDrawio(abs string) bool {
	f, err := os.Open(abs)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	return bytes.Contains(head[:n], []byte("<mxfile")) || bytes.Contains(head[:n], []byte("<mxGraphModel"))
}

func (l *Layout) loadAttachment(abs string, maxSize int64) (Page, []byte, error) {
	st, err := os.Stat(abs)
	if err != nil {
		return Page{}, nil, err
	}
	if maxSize > 0 && st.Size() > maxSize {
		return Page{}, nil, errors.New("attachment too large")
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return Page{}, nil, err
	}
	if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
		return Page{}, nil, errors.New("binary attachment")
	}
	bundleDir := filepath.Dir(filepath.Dir(abs))
	owner := filepath.Join(bundleDir, l.bundle(bundleDir))
	ownerTitle := l.bundleTitle(bundleDir)
	crumbs, _ := l.ancestors(owner)
	name := filepath.Base(abs)
	for _, a := range l.meta(bundleDir).Attachments {
		if normName(a.Title) == normName(name) || a.File == name {
			name = a.Title
			break
		}
	}

	p := Page{
		Kind:        KindAttachment,
		Title:       "attachment: " + name,
		Breadcrumbs: append(crumbs, ownerTitle),
		Parent:      owner,
		TextName:    filepath.Base(abs),
		Markdown:    string(data),
	}
	if strings.EqualFold(filepath.Ext(abs), ".drawio") || isDrawio(abs) {
		if text := DrawioText(data); text != "" {
			p.Markdown = text
			p.TextName = "diagram.md"
		}
	}
	fp := append(data, []byte("\x00"+p.Label())...)
	return p, fp, nil
}

var tagRE = regexp.MustCompile(`<[^>]*>`)

// DrawioText lists the labels of a draw.io diagram, page by page, as
// Markdown. Diagrams are stored plain or compressed (deflate, base64,
// URL-escaped).
func DrawioText(data []byte) string {
	type diagram struct {
		Name  string `xml:"name,attr"`
		Inner []byte `xml:",innerxml"`
	}
	var file struct {
		Diagrams []diagram `xml:"diagram"`
	}
	var pages []diagram
	if xml.Unmarshal(data, &file) == nil && len(file.Diagrams) > 0 {
		pages = file.Diagrams
	} else {
		pages = []diagram{{Inner: data}}
	}
	var b strings.Builder
	for i, d := range pages {
		model := bytes.TrimSpace(d.Inner)
		if !bytes.HasPrefix(model, []byte("<")) {
			model = inflateDiagram(string(model))
		}
		labels := diagramLabels(model)
		if len(labels) == 0 {
			continue
		}
		name := d.Name
		if name == "" {
			name = "Page " + strconv.Itoa(i+1)
		}
		b.WriteString("## Diagram: " + name + "\n\n")
		for _, l := range labels {
			b.WriteString("- " + l + "\n")
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

func inflateDiagram(s string) []byte {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil
	}
	out, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(raw)), 16<<20))
	if err != nil && len(out) == 0 {
		return nil
	}
	if u, err := url.QueryUnescape(string(out)); err == nil {
		return []byte(u)
	}
	return out
}

// diagramLabels returns the distinct texts of a diagram's shapes and
// edges, in order.
func diagramLabels(model []byte) []string {
	dec := xml.NewDecoder(bytes.NewReader(model))
	dec.Strict = false
	seen := map[string]bool{}
	var out []string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		el, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		for _, a := range el.Attr {
			if a.Name.Local != "value" && a.Name.Local != "label" {
				continue
			}
			text := strings.Join(strings.Fields(html.UnescapeString(tagRE.ReplaceAllString(
				strings.NewReplacer("<br>", " ", "<br/>", " ", "<div>", " ").Replace(a.Value), " "))), " ")
			if text == "" || seen[text] {
				continue
			}
			seen[text] = true
			out = append(out, text)
		}
	}
	return out
}

package docs

import (
	"html"
	"regexp"
	"slices"
	"strings"

	md "github.com/JohannesKaufmann/html-to-markdown"
	"github.com/JohannesKaufmann/html-to-markdown/plugin"
	"github.com/PuerkitoBio/goquery"
)

// Converted is an HTML page as Markdown.
type Converted struct {
	Title    string
	Markdown string
	// Links lists links to other pages of the same wiki.
	Links []Link
}

var (
	cdataRE     = regexp.MustCompile(`(?s)<!\[CDATA\[(.*?)\]\]>`)
	selfCloseRE = regexp.MustCompile(`<((?:ac|ri):[A-Za-z0-9_-]+)((?:\s[^<>]*?)?)\s*/>`)
	blankRunRE  = regexp.MustCompile(`\n{3,}`)
	// Links to a wiki page by ID: Confluence's /pages/123/Title,
	// viewpage.action?pageId=123, and the like.
	pageIDLinkRE = regexp.MustCompile(`(?:/pages/|[?&]pageId=)(\d+)`)
)

// noise is markup that is never content.
const noise = "script, style, nav, header, footer, aside, noscript, iframe, svg, colgroup, " +
	".aui-icon, .confluence-information-macro-icon, .expand-control-icon, #comments-section, " +
	"#likes-and-labels-container, .page-metadata, #breadcrumb-section, .hidden"

// navMacros are Confluence macros that list other pages or the page's
// own headings: navigation, already known from the tree.
var navMacros = []string{
	"children", "toc", "pagetree", "pagetreesearch", "recently-updated",
	"contentbylabel", "content-report-table", "attachments", "livesearch",
	"create-from-template", "create-space-button", "listlabels", "popular-labels",
	"related-labels", "blog-posts", "space-details", "spaces", "navmap",
}

// panelLabels names Confluence's panel macros.
var panelLabels = map[string]string{
	"info": "Info", "information": "Info", "note": "Note", "warning": "Warning",
	"tip": "Tip", "success": "Tip", "error": "Warning", "panel": "",
}

// ConvertHTML turns an HTML page into Markdown. Confluence pages are
// recognized, rendered (body.view) or in storage format (body.storage),
// and their macros turned into plain Markdown: code blocks, panels as
// quotes, navigation macros dropped. Other pages keep their main
// content.
func ConvertHTML(src []byte) Converted {
	s := string(src)
	storage := strings.Contains(s, "<ac:") || strings.Contains(s, "<ri:")
	if storage {
		s = cdataRE.ReplaceAllStringFunc(s, func(m string) string {
			return html.EscapeString(cdataRE.FindStringSubmatch(m)[1])
		})
		s = selfCloseRE.ReplaceAllString(s, "<$1$2></$1>")
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(s))
	if err != nil {
		return Converted{Markdown: s}
	}
	var out Converted
	out.Title = strings.TrimSpace(doc.Find("title").First().Text())

	root := mainContent(doc)
	if storage {
		convertStorage(root, &out)
	}
	convertView(root, &out)

	conv := md.NewConverter("", true, &md.Options{
		HeadingStyle:   "atx",
		CodeBlockStyle: "fenced",
		Fence:          "```",
		EscapeMode:     "disabled",
	})
	conv.Use(plugin.Table(), plugin.Strikethrough(""))
	out.Markdown = cleanMarkdown(conv.Convert(root))
	return out
}

// mainContent picks the element holding the page's content.
func mainContent(doc *goquery.Document) *goquery.Selection {
	for _, sel := range []string{"#main-content", ".wiki-content", "main", "article", "[role=main]", "#content"} {
		if s := doc.Find(sel).First(); s.Length() > 0 {
			return s
		}
	}
	if b := doc.Find("body"); b.Length() > 0 {
		return b
	}
	return doc.Selection
}

// convertView rewrites rendered Confluence markup, and generic HTML,
// into plain elements the Markdown converter handles well.
func convertView(root *goquery.Selection, out *Converted) {
	root.Find(noise).Remove()
	for _, name := range navMacros {
		root.Find(`[data-macro-name="` + name + `"]`).Remove()
	}
	root.Find(".childpages-macro, .plugin_pagetree, .toc-macro").Remove()
	root.Find("img.emoticon").Remove()

	// Code blocks: Confluence wraps a <pre> in panels; keep the text.
	root.Find(`[data-macro-name="code"], [data-macro-name="noformat"], div.code.panel, div.preformatted.panel`).Each(func(_ int, s *goquery.Selection) {
		pre := s.Find("pre").First()
		if pre.Length() == 0 {
			return
		}
		replaceWithCode(s, pre.Text())
	})
	// Code blocks get no language: Confluence fills in a default one,
	// often wrong.
	root.Find("pre").Each(func(_ int, s *goquery.Selection) {
		if s.Find("code").Length() == 0 {
			replaceWithCode(s, s.Text())
		}
	})

	// Panels: a quote with a label.
	root.Find(".confluence-information-macro, .panel").Each(func(_ int, s *goquery.Selection) {
		label := ""
		for key, l := range panelLabels {
			if s.HasClass("confluence-information-macro-"+key) || s.AttrOr("data-macro-name", "") == key {
				label = l
				break
			}
		}
		body := s.Find(".confluence-information-macro-body, .panelContent").First()
		if body.Length() == 0 {
			body = s
		}
		title := strings.TrimSpace(s.Find(".title, .panelHeader").First().Text())
		inner, _ := body.Html()
		replaceWithQuote(s, label, title, inner)
	})

	// Expand sections: their title and body.
	root.Find(`[data-macro-name="expand"], .expand-container`).Each(func(_ int, s *goquery.Selection) {
		title := strings.TrimSpace(s.Find(".expand-control-text").First().Text())
		body := s.Find(".expand-content").First()
		if body.Length() == 0 {
			return
		}
		inner, _ := body.Html()
		head := ""
		if title != "" {
			head = "<p><strong>" + html.EscapeString(title) + "</strong></p>"
		}
		s.ReplaceWithHtml(head + inner)
	})

	// Jira issues: the key, which is what people search for.
	root.Find(`[data-macro-name="jira"], .jira-issue`).Each(func(_ int, s *goquery.Selection) {
		key := s.AttrOr("data-jira-key", "")
		if key == "" {
			key = strings.TrimSpace(s.Find(".jira-issue-key").First().Text())
		}
		if key == "" {
			key = strings.Join(strings.Fields(s.Text()), " ")
		}
		s.ReplaceWithHtml("<span>" + html.EscapeString(key) + "</span>")
	})

	// Images: their name; the picture itself is not searchable.
	root.Find("img").Each(func(_ int, s *goquery.Selection) {
		name := s.AttrOr("data-linked-resource-default-alias", "")
		if name == "" {
			name = s.AttrOr("alt", "")
		}
		if name == "" {
			src := s.AttrOr("src", "")
			if i := strings.IndexAny(src, "?#"); i >= 0 {
				src = src[:i]
			}
			name = src[strings.LastIndexByte(src, '/')+1:]
		}
		if name == "" {
			s.Remove()
			return
		}
		s.ReplaceWithHtml("<span>[image: " + html.EscapeString(name) + "]</span>")
	})

	// Links to other wiki pages: their title, recorded as a link. External
	// links stay.
	root.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
		href := s.AttrOr("href", "")
		text := strings.TrimSpace(s.Text())
		if m := pageIDLinkRE.FindStringSubmatch(href); m != nil {
			addLink(out, Link{ID: m[1], Title: text})
			s.ReplaceWithHtml(html.EscapeString(s.Text()))
			return
		}
		if strings.HasPrefix(href, "#") || strings.HasPrefix(href, "/") || href == text {
			// Anchors and server-relative links point nowhere useful
			// outside the wiki; a link whose text is its address says it
			// once.
			s.ReplaceWithHtml(html.EscapeString(s.Text()))
		}
	})
	root.Find("a.confluence-userlink, a.user-mention").Each(func(_ int, s *goquery.Selection) {
		s.ReplaceWithHtml(html.EscapeString(s.Text()))
	})

	// Table cells holding paragraphs: keep them on one line.
	root.Find("td p, th p").Each(func(_ int, s *goquery.Selection) {
		inner, _ := s.Html()
		if s.Next().Length() > 0 {
			inner += "<br>"
		}
		s.ReplaceWithHtml(inner)
	})
}

// convertStorage rewrites Confluence storage format (ac: and ri:
// elements) into plain HTML. Macros are handled innermost first.
func convertStorage(root *goquery.Selection, out *Converted) {
	macros := root.Find(`ac\:structured-macro, ac\:macro`)
	nodes := slices.Clone(macros.Nodes)
	slices.Reverse(nodes)
	for _, n := range nodes {
		s := goquery.NewDocumentFromNode(n).Selection
		name := s.AttrOr("ac:name", "")
		param := func(key string) string {
			var v string
			s.ChildrenFiltered(`ac\:parameter`).EachWithBreak(func(_ int, p *goquery.Selection) bool {
				if p.AttrOr("ac:name", "") == key {
					v = strings.TrimSpace(p.Text())
					return false
				}
				return true
			})
			return v
		}
		richBody := func() string {
			inner, _ := s.ChildrenFiltered(`ac\:rich-text-body`).First().Html()
			return inner
		}
		switch {
		case name == "code" || name == "noformat":
			replaceWithCode(s, s.ChildrenFiltered(`ac\:plain-text-body`).First().Text())
		case slices.Contains(navMacros, name):
			s.Remove()
		case name == "jira":
			s.ReplaceWithHtml("<span>" + html.EscapeString(param("key")) + "</span>")
		case name == "status":
			s.ReplaceWithHtml("<span>[" + html.EscapeString(param("title")) + "]</span>")
		case name == "expand":
			head := ""
			if t := param("title"); t != "" {
				head = "<p><strong>" + html.EscapeString(t) + "</strong></p>"
			}
			s.ReplaceWithHtml(head + richBody())
		default:
			if label, ok := panelLabels[name]; ok {
				replaceWithQuote(s, label, param("title"), richBody())
				continue
			}
			if body := richBody(); body != "" {
				s.ReplaceWithHtml(body)
			} else if body := s.ChildrenFiltered(`ac\:plain-text-body`).First().Text(); body != "" {
				replaceWithCode(s, body)
			} else {
				s.Remove()
			}
		}
	}

	root.Find(`ac\:link`).Each(func(_ int, s *goquery.Selection) {
		text := strings.TrimSpace(s.Find(`ac\:plain-text-link-body, ac\:link-body`).First().Text())
		var target string
		if p := s.Find(`ri\:page, ri\:blog-post`).First(); p.Length() > 0 {
			target = p.AttrOr("ri:content-title", "")
			addLink(out, Link{Title: target})
		} else if a := s.Find(`ri\:attachment`).First(); a.Length() > 0 {
			target = a.AttrOr("ri:filename", "")
		} else if u := s.Find(`ri\:user`).First(); u.Length() > 0 {
			target = "@" + u.AttrOr("ri:username", "user")
		}
		if text == "" {
			text = target
		}
		if anchor := s.AttrOr("ac:anchor", ""); text == "" {
			text = anchor
		}
		s.ReplaceWithHtml(html.EscapeString(text))
	})
	root.Find(`ac\:image`).Each(func(_ int, s *goquery.Selection) {
		name := s.Find(`ri\:attachment`).First().AttrOr("ri:filename", "")
		if name == "" {
			name = s.Find(`ri\:url`).First().AttrOr("ri:value", "")
		}
		s.ReplaceWithHtml("<span>[image: " + html.EscapeString(name) + "]</span>")
	})
	root.Find(`ac\:task-list`).Each(func(_ int, s *goquery.Selection) {
		var items strings.Builder
		s.Find(`ac\:task`).Each(func(_ int, t *goquery.Selection) {
			done := strings.TrimSpace(t.Find(`ac\:task-status`).Text()) == "complete"
			box := "[ ] "
			if done {
				box = "[x] "
			}
			body, _ := t.Find(`ac\:task-body`).Html()
			items.WriteString("<li>" + box + body + "</li>")
		})
		s.ReplaceWithHtml("<ul>" + items.String() + "</ul>")
	})
	root.Find(`ac\:emoticon, ac\:placeholder, ac\:parameter`).Remove()
}

func replaceWithCode(s *goquery.Selection, text string) {
	text = strings.Trim(text, "\n")
	s.ReplaceWithHtml("<pre><code>" + html.EscapeString(text) + "</code></pre>")
}

func replaceWithQuote(s *goquery.Selection, label, title, inner string) {
	head := label
	if title != "" {
		if head != "" {
			head += ": "
		}
		head += title
	}
	if head != "" {
		if title == "" {
			head += ":"
		}
		inner = "<p><strong>" + html.EscapeString(head) + "</strong></p>" + inner
	}
	s.ReplaceWithHtml("<blockquote>" + inner + "</blockquote>")
}

func addLink(out *Converted, l Link) {
	if l.ID == "" && l.Title == "" {
		return
	}
	for _, have := range out.Links {
		if have == l {
			return
		}
	}
	out.Links = append(out.Links, l)
}

func cleanMarkdown(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(strings.ReplaceAll(l, " ", " "), " \t")
	}
	s = strings.Join(lines, "\n")
	s = blankRunRE.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

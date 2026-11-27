package tools

import (
	"context"
	_ "embed"
	"fmt"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/index"
)

//go:embed doc_page.md
var docPageDescription string

const DocPageToolName = "doc_page"

type DocPageParams struct {
	Page   string `json:"page" description:"The page: its ID, title, breadcrumb path (Parent › Title) or path, optionally prefixed with the source name (wiki:12345)"`
	Offset int    `json:"offset,omitempty" description:"Line to start from (1-based); for long pages, or to jump to the lines a search result named"`
	Limit  int    `json:"limit,omitempty" description:"Number of lines to return (default 400)"`
}

// DocPageResponseMetadata summarizes a page lookup.
type DocPageResponseMetadata struct {
	Page       string `json:"page"`
	Found      bool   `json:"found"`
	Candidates int    `json:"candidates,omitempty"`
}

const defaultDocPageLines = 400

// NewDocPageTool returns the tool reading a page of the documentation
// sources.
func NewDocPageTool(src *index.Sources) fantasy.AgentTool {
	desc := docPageDescription
	if names := src.DocNames(); len(names) > 0 {
		desc += "\nDocumentation sources: " + strings.Join(names, ", ") + ".\n"
	}
	return fantasy.NewParallelAgentTool(
		DocPageToolName,
		desc,
		func(ctx context.Context, params DocPageParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			ref := strings.TrimSpace(params.Page)
			if ref == "" {
				return fantasy.NewTextErrorResponse("page is required"), nil
			}
			res, err := src.Page(ctx, ref)
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("page lookup failed: %v", err)), nil
			}
			meta := DocPageResponseMetadata{Page: ref, Found: res.Page != nil, Candidates: len(res.Candidates)}
			return fantasy.WithResponseMetadata(fantasy.NewTextResponse(FormatDocPage(res, params.Offset, params.Limit)), meta), nil
		},
	)
}

// FormatDocPage renders a page lookup for the agent and the CLI.
func FormatDocPage(res index.PageLookup, offset, limit int) string {
	var b strings.Builder
	if res.Page == nil {
		if len(res.Candidates) == 0 {
			return "No such page. Search with codebase_search (source: docs) to find it."
		}
		b.WriteString("Several pages match; ask again with one of these:\n")
		for _, c := range res.Candidates {
			fmt.Fprintf(&b, "- %s:%s  %s\n", c.Source, docRef(&c), c.Label())
		}
		return strings.TrimRight(b.String(), "\n")
	}
	p := res.Page
	fmt.Fprintf(&b, "[%s] %s\n", p.Source, p.Label())
	if p.ID != "" {
		fmt.Fprintf(&b, "ID: %s\n", p.ID)
	}
	if p.URL != "" {
		fmt.Fprintf(&b, "URL: %s\n", p.URL)
	}
	var about []string
	if p.Version > 0 {
		about = append(about, fmt.Sprintf("version %d", p.Version))
	}
	if p.Updated != "" {
		about = append(about, "updated "+p.Updated)
	}
	if p.Space != "" {
		about = append(about, "space "+p.Space)
	}
	if len(p.Labels) > 0 {
		about = append(about, "labels "+strings.Join(p.Labels, ", "))
	}
	if len(about) > 0 {
		fmt.Fprintf(&b, "About: %s\n", strings.Join(about, "; "))
	}
	if p.Parent != nil {
		fmt.Fprintf(&b, "Parent: %s (%s)\n", p.Parent.Title, docRef(p.Parent))
	}

	lines := strings.Split(strings.TrimRight(p.Markdown, "\n"), "\n")
	if limit <= 0 {
		limit = defaultDocPageLines
	}
	start := max(offset, 1)
	end := min(start+limit-1, len(lines))
	fmt.Fprintf(&b, "\n<content lines=\"%d-%d\" of=\"%d\">\n", start, end, len(lines))
	if start <= end {
		b.WriteString(strings.Join(lines[start-1:end], "\n"))
	}
	b.WriteString("\n</content>\n")
	if end < len(lines) {
		fmt.Fprintf(&b, "(%d more lines; continue with offset %d)\n", len(lines)-end, end+1)
	}

	if len(p.Children) > 0 {
		b.WriteString("\nChild pages:\n")
		for _, c := range p.Children {
			fmt.Fprintf(&b, "- %s (%s)\n", c.Title, docRef(&c))
		}
	}
	var files []string
	for _, a := range p.Attachments {
		files = append(files, a.Title)
	}
	if len(files) > 0 {
		fmt.Fprintf(&b, "\nAttachments: %s\n", strings.Join(files, ", "))
	}
	if len(p.Links) > 0 {
		var links []string
		for _, l := range p.Links {
			s := l.Title
			if l.ID != "" {
				s += " (" + l.ID + ")"
			}
			links = append(links, s)
		}
		fmt.Fprintf(&b, "\nLinks to: %s\n", strings.Join(links, ", "))
	}
	if len(p.RelatedCode) > 0 {
		b.WriteString("\nRelated code (files naming what this page describes; verify before relying on it):\n")
		for _, r := range p.RelatedCode {
			fmt.Fprintf(&b, "- %s  (%s)\n", r.Path, strings.Join(r.Terms, ", "))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

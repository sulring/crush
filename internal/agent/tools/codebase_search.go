package tools

import (
	"context"
	_ "embed"
	"fmt"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/index"
)

//go:embed codebase_search.md
var codebaseSearchDescription string

const CodebaseSearchToolName = "codebase_search"

type CodebaseSearchParams struct {
	Query  string `json:"query" description:"What to look for, as a question or a description of the code; include likely names if known"`
	Path   string `json:"path,omitempty" description:"Optional directory or glob, relative to the working directory, to search within (e.g. api, client/src, **/*.groovy)"`
	Source string `json:"source,omitempty" description:"What to search: all (default), code, docs, or the name of one documentation source"`
	Limit  int    `json:"limit,omitempty" description:"Maximum number of results (default 10, max 30)"`
}

// CodebaseSearchResponseMetadata summarizes a search for the transcript.
type CodebaseSearchResponseMetadata struct {
	Query    string `json:"query"`
	Results  int    `json:"results"`
	Semantic bool   `json:"semantic"`
}

// NewCodebaseSearchTool returns the tool searching the project's local
// index and the documentation sources. It only reads indexes of files
// the agent could read anyway, so it asks no permission.
func NewCodebaseSearchTool(src *index.Sources) fantasy.AgentTool {
	desc := codebaseSearchDescription
	if names := src.DocNames(); len(names) > 0 {
		desc += "\n<documentation_sources>\nDocumentation indexed next to the code: " + strings.Join(names, ", ") +
			". Doc results show where the page sits (breadcrumbs), its version or date, and its path; read a whole page with doc_page.\n</documentation_sources>\n"
	}
	return fantasy.NewParallelAgentTool(
		CodebaseSearchToolName,
		desc,
		func(ctx context.Context, params CodebaseSearchParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			q := strings.TrimSpace(params.Query)
			if q == "" {
				return fantasy.NewTextErrorResponse("query is required"), nil
			}
			sections, err := src.Search(ctx, index.Query{Text: q, Path: params.Path, Limit: params.Limit, Source: params.Source})
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("search failed: %v", err)), nil
			}
			meta := CodebaseSearchResponseMetadata{Query: q}
			for _, sec := range sections {
				meta.Results += len(sec.Hits)
				meta.Semantic = meta.Semantic || sec.Semantic
			}
			return fantasy.WithResponseMetadata(fantasy.NewTextResponse(FormatSearch(sections)), meta), nil
		},
	)
}

// FormatSearch renders search results for the agent: one section per
// index when there are several.
func FormatSearch(sections []index.Section) string {
	if len(sections) == 1 && sections[0].Err == nil {
		return formatSearchResult(sections[0].Result)
	}
	var b strings.Builder
	for i, sec := range sections {
		if i > 0 {
			b.WriteString("\n\n")
		}
		title := "Code"
		if sec.Source != "code" {
			title = "Docs: " + sec.Source
		}
		b.WriteString("## " + title + "\n\n")
		if sec.Err != nil {
			fmt.Fprintf(&b, "Search failed: %v", sec.Err)
			continue
		}
		b.WriteString(formatSearchResult(sec.Result))
	}
	return b.String()
}

func formatSearchResult(res index.Result) string {
	var b strings.Builder
	if len(res.Hits) == 0 {
		b.WriteString("No results.")
	}
	for i, h := range res.Hits {
		if i > 0 {
			b.WriteString("\n\n")
		}
		if h.Page != nil {
			formatDocHit(&b, h)
			continue
		}
		fmt.Fprintf(&b, "%s:%d-%d", h.Path, h.StartLine, h.EndLine)
		if h.Symbol != "" {
			fmt.Fprintf(&b, "  %s", h.Symbol)
		}
		for _, r := range h.Refs {
			fmt.Fprintf(&b, "\n  ↔ %s", r)
		}
		b.WriteString("\n```\n")
		b.WriteString(h.Snippet)
		if h.EndLine-h.StartLine+1 > strings.Count(h.Snippet, "\n")+1 {
			b.WriteString("\n…")
		}
		b.WriteString("\n```")
	}
	if note := searchNote(res); note != "" {
		b.WriteString("\n\n")
		b.WriteString(note)
	}
	return b.String()
}

// formatDocHit renders a documentation result: where the page sits, how
// current it is, the section, and its text.
func formatDocHit(b *strings.Builder, h index.Hit) {
	p := h.Page
	fmt.Fprintf(b, "[%s] %s", p.Source, p.Label())
	var about []string
	if p.ID != "" {
		about = append(about, "id "+p.ID)
	}
	if h.Version > 0 {
		about = append(about, fmt.Sprintf("v%d", h.Version))
	}
	if h.Updated != "" {
		about = append(about, "updated "+h.Updated)
	}
	if len(about) > 0 {
		fmt.Fprintf(b, "  (%s)", strings.Join(about, ", "))
	}
	if section := docSection(h.Symbol, p.Title); section != "" {
		fmt.Fprintf(b, "\n  section: %s", section)
	}
	fmt.Fprintf(b, "\n  doc_page: %s:%s, lines %d-%d", p.Source, docRef(p), h.StartLine, h.EndLine)
	b.WriteString("\n```markdown\n")
	b.WriteString(h.Snippet)
	if h.EndLine-h.StartLine+1 > strings.Count(h.Snippet, "\n")+1 {
		b.WriteString("\n…")
	}
	b.WriteString("\n```")
}

// docSection is a chunk's heading path without the page title it starts
// with.
func docSection(symbol, title string) string {
	symbol = strings.TrimPrefix(symbol, title)
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(symbol), ">"))
}

// docRef is how doc_page finds a page again: its ID, or its path.
func docRef(p *index.PageRef) string {
	if p.ID != "" {
		return p.ID
	}
	return p.Path
}

// searchNote tells the agent how complete the search was.
func searchNote(res index.Result) string {
	st := res.Status
	var notes []string
	if st.Scanning && st.Files == 0 {
		notes = append(notes, "The index is still being built; results are incomplete.")
	}
	if st.TooMany {
		notes = append(notes, fmt.Sprintf("The working directory has more than %d files; only part of it is indexed.", st.MaxFiles))
	}
	switch {
	case !st.Semantic:
		notes = append(notes, "Keyword search only (no embedding model configured).")
	case res.SemanticErr != "":
		notes = append(notes, "Keyword search only: the embedding model is unavailable.")
	case st.Texts > 0 && st.Embedded < st.Texts:
		notes = append(notes, fmt.Sprintf("Semantic search covers %d%% of the index so far; the rest matched by keywords only.", st.Embedded*100/st.Texts))
	}
	if len(notes) == 0 {
		return ""
	}
	return "Note: " + strings.Join(notes, " ")
}

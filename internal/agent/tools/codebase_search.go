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
	Query string `json:"query" description:"What to look for, as a question or a description of the code; include likely names if known"`
	Path  string `json:"path,omitempty" description:"Optional directory or glob, relative to the working directory, to search within (e.g. api, client/src, **/*.groovy)"`
	Limit int    `json:"limit,omitempty" description:"Maximum number of results (default 10, max 30)"`
}

// CodebaseSearchResponseMetadata summarizes a search for the transcript.
type CodebaseSearchResponseMetadata struct {
	Query    string `json:"query"`
	Results  int    `json:"results"`
	Semantic bool   `json:"semantic"`
}

// NewCodebaseSearchTool returns the tool searching the project's local
// index. It only reads the index and files the agent could read anyway,
// so it asks no permission.
func NewCodebaseSearchTool(svc *index.Service) fantasy.AgentTool {
	return fantasy.NewParallelAgentTool(
		CodebaseSearchToolName,
		codebaseSearchDescription,
		func(ctx context.Context, params CodebaseSearchParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			q := strings.TrimSpace(params.Query)
			if q == "" {
				return fantasy.NewTextErrorResponse("query is required"), nil
			}
			res, err := svc.Search(ctx, index.Query{Text: q, Path: params.Path, Limit: params.Limit})
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("search failed: %v", err)), nil
			}
			meta := CodebaseSearchResponseMetadata{Query: q, Results: len(res.Hits), Semantic: res.Semantic}
			return fantasy.WithResponseMetadata(fantasy.NewTextResponse(formatSearchResult(res)), meta), nil
		},
	)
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

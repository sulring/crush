package tools

import (
	"context"
	_ "embed"
	"fmt"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/index"
)

//go:embed xref.md
var xrefDescription string

const XrefToolName = "xref"

type XrefParams struct {
	Query string `json:"query,omitempty" description:"A route, queue/exchange/topic name, class or handler name, or file[:line]"`
	Kind  string `json:"kind,omitempty" description:"Optional: http, amqp, kafka, stream, or a custom kind"`
	Check bool   `json:"check,omitempty" description:"List problems across the project instead: unmatched calls and messages, payload drift"`
}

// XrefResponseMetadata summarizes a cross-reference lookup.
type XrefResponseMetadata struct {
	Query string `json:"query,omitempty"`
	Flows int    `json:"flows"`
	Check bool   `json:"check,omitempty"`
}

const maxXrefFlows = 25

// NewXrefTool returns the tool answering cross-reference queries from the
// project's index.
func NewXrefTool(src *index.Sources) fantasy.AgentTool {
	return fantasy.NewParallelAgentTool(
		XrefToolName,
		xrefDescription,
		func(ctx context.Context, params XrefParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			q := strings.TrimSpace(params.Query)
			if q == "" && !params.Check {
				return fantasy.NewTextErrorResponse("query is required unless check is true"), nil
			}
			res, err := src.Xref(ctx, index.XrefQuery{Text: q, Kind: params.Kind, Check: params.Check})
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("cross-reference lookup failed: %v", err)), nil
			}
			meta := XrefResponseMetadata{Query: q, Flows: len(res.Flows), Check: params.Check}
			return fantasy.WithResponseMetadata(fantasy.NewTextResponse(FormatXref(res, maxXrefFlows)), meta), nil
		},
	)
}

// FormatXref renders flows for the agent and the CLI.
func FormatXref(res index.XrefResult, limit int) string {
	if res.Disabled {
		return "Cross-references are turned off (options.index.xref.enabled)."
	}
	if len(res.Flows) == 0 {
		total := 0
		for _, n := range res.Facts {
			total += n
		}
		if total == 0 {
			return "No connections found: the index has no endpoints, calls or messages yet (still indexing, or no supported framework in this project)."
		}
		return "No matching connections."
	}
	var b strings.Builder
	for i, f := range res.Flows {
		if limit > 0 && i == limit {
			fmt.Fprintf(&b, "\n… %d more; narrow the query or the kind.", len(res.Flows)-limit)
			break
		}
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(f.Title)
		if f.Unmatched {
			b.WriteString("  [unmatched]")
		}
		b.WriteByte('\n')
		for _, m := range f.Members {
			fmt.Fprintf(&b, "  %-8s %s:%d", m.Role, m.Path, m.Line)
			switch {
			case m.Handler != "":
				fmt.Fprintf(&b, "  %s", m.Handler)
			case m.Symbol != "":
				fmt.Fprintf(&b, "  %s", m.Symbol)
			}
			var extra []string
			if m.Detail != "" && m.Detail != f.Title {
				extra = append(extra, m.Detail)
			}
			for _, kv := range [][2]string{{"payload", m.Payload}, {"request", m.Request}, {"response", m.Response}} {
				if kv[1] != "" && kv[1] != "void" {
					extra = append(extra, kv[0]+" "+kv[1])
				}
			}
			if m.Approx != "" {
				extra = append(extra, "approximate: "+m.Approx)
			}
			if len(extra) > 0 {
				fmt.Fprintf(&b, "  (%s)", strings.Join(extra, "; "))
			}
			b.WriteByte('\n')
		}
		for _, issue := range f.Issues {
			fmt.Fprintf(&b, "  ! %s\n", issue)
		}
		if i < len(res.Docs) {
			for _, d := range res.Docs[i] {
				fmt.Fprintf(&b, "  %-8s [%s] %s (doc_page %s:%s)\n", "docs", d.Source, d.Label(), d.Source, docRef(&d))
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

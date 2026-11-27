package chunk

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// requireCoverage checks that chunks are ordered, do not overlap, and
// cover every non-blank line.
func requireCoverage(t *testing.T, content string, chunks []Chunk) {
	t.Helper()
	lines := strings.Split(content, "\n")
	covered := make([]bool, len(lines)+1)
	prevEnd := 0
	for _, c := range chunks {
		require.Greater(t, c.StartLine, prevEnd, "chunks must be ordered and disjoint: %+v", c)
		require.LessOrEqual(t, c.StartLine, c.EndLine)
		require.Equal(t, strings.Join(lines[c.StartLine-1:c.EndLine], "\n"), c.Text)
		for l := c.StartLine; l <= c.EndLine; l++ {
			covered[l] = true
		}
		prevEnd = c.EndLine
	}
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			require.True(t, covered[i+1], "line %d not covered: %q", i+1, l)
		}
	}
}

func symbols(chunks []Chunk) []string {
	out := make([]string, len(chunks))
	for i, c := range chunks {
		out[i] = c.Symbol
	}
	return out
}

// bigMethod returns a method body long enough to keep its own chunk.
func bigMethod(indent, sig string, n int) string {
	var b strings.Builder
	b.WriteString(indent + sig + " {\n")
	for i := range n {
		fmt.Fprintf(&b, "%s    int v%d = compute(\"{\", '}', %d); // }\n", indent, i, i)
	}
	b.WriteString(indent + "}\n")
	return b.String()
}

func TestSplitJavaClassIntoMembers(t *testing.T) {
	t.Parallel()
	src := "package com.example;\n\nimport java.util.List;\n\n" +
		"/** Schedules things. */\n@Service\npublic class ScheduleService {\n" +
		"    private final Repo repo;\n\n" +
		"    /* finds { conflicts */\n    @Transactional\n" +
		bigMethod("    ", "public List<Slot> findConflicts(Slot s)", 50) + "\n" +
		bigMethod("    ", "void update(Slot s)", 50) +
		"}\n"
	chunks := Split("ScheduleService.java", []byte(src))
	requireCoverage(t, src, chunks)

	syms := symbols(chunks)
	require.Contains(t, syms, "ScheduleService > public List<Slot> findConflicts(Slot s)")
	require.Contains(t, syms, "ScheduleService > void update(Slot s)")
	for _, c := range chunks {
		if strings.Contains(c.Symbol, "findConflicts") {
			require.Contains(t, c.Text, "@Transactional", "annotations stay with their method")
			require.Contains(t, c.Text, "/* finds { conflicts */")
		}
	}
}

func TestSplitSmallFileStaysTogether(t *testing.T) {
	t.Parallel()
	src := "import { Injectable } from '@angular/core';\n\n@Injectable({ providedIn: 'root' })\nexport class PlaylistService {\n  constructor(private http: HttpClient) {}\n\n  load(id: string) {\n    return this.http.get(`${this.base}/playlists/${id}`);\n  }\n}\n"
	chunks := Split("playlist.service.ts", []byte(src))
	requireCoverage(t, src, chunks)
	require.Len(t, chunks, 1)
}

func TestSplitTemplateStringsAndGroovy(t *testing.T) {
	t.Parallel()
	src := "class Job {\n" +
		bigMethod("  ", "def run()", 70) +
		"  def msg = \"\"\"\n  { not a brace\n  \"\"\"\n" +
		"  def tpl = `${a}{`\n" +
		bigMethod("  ", "def stop()", 70) +
		"}\n"
	chunks := Split("Job.groovy", []byte(src))
	requireCoverage(t, src, chunks)
	require.Contains(t, symbols(chunks), "Job > def stop()")
}

func TestSplitLongMethodKeepsSymbol(t *testing.T) {
	t.Parallel()
	src := bigMethod("", "func process(items []Item) error", 300)
	chunks := Split("x.go", []byte(src))
	requireCoverage(t, src, chunks)
	require.Greater(t, len(chunks), 2)
	for _, c := range chunks {
		require.Equal(t, "func process(items []Item) error", c.Symbol)
		require.LessOrEqual(t, c.EndLine-c.StartLine+1, maxLines)
	}
}

func TestSplitYAMLKeyPaths(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("# app config\nspring:\n  datasource:\n    url: jdbc:x\n")
	for i := range 130 {
		fmt.Fprintf(&b, "  key%d: v\n", i)
	}
	b.WriteString("playout:\n  buffer: 5s\n")
	src := b.String()
	chunks := Split("application.yml", []byte(src))
	requireCoverage(t, src, chunks)
	all := strings.Join(symbols(chunks), "\n")
	require.Contains(t, all, "spring.datasource")
	require.Contains(t, all, "spring.key56")
}

func TestSplitMarkdownHeadingPaths(t *testing.T) {
	t.Parallel()
	src := "intro\n\n# Install\n\ntext\n\n## Linux\n\n```sh\n# not a heading\n```\n\nArch\n----\n\nmore\n"
	chunks := Split("README.md", []byte(src))
	requireCoverage(t, src, chunks)
	// Small sections are merged; the heading text is still in the chunk.
	require.Contains(t, chunks[0].Text, "intro")
	all := strings.Join(symbols(chunks), "|")
	require.NotContains(t, all, "not a heading")
}

func TestSplitUnknownUsesWindows(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i := range 200 {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	chunks := Split("data.xyz", []byte(b.String()))
	require.Greater(t, len(chunks), 3)
	require.Equal(t, KindWindow, chunks[0].Kind)
}

func TestEmbeddingText(t *testing.T) {
	t.Parallel()
	got := EmbeddingText("a/b.go", Chunk{Symbol: "func f()", Text: "body"})
	require.Equal(t, "a/b.go\nfunc f()\n\nbody", got)
}

func TestSplitWideTablesRepeatHeader(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("# Params\n\nIntro.\n\n| Name | Description |\n| --- | --- |\n")
	for i := range 12 {
		fmt.Fprintf(&b, "| param%d | %s |\n", i, strings.Repeat("long text ", 50))
	}
	b.WriteString("\nAfter the table.\n")
	chunks := Split("page.md", []byte(b.String()))
	require.Greater(t, len(chunks), 2)
	for i, c := range chunks {
		require.Equal(t, "Params", c.Symbol)
		if i > 0 && strings.Contains(c.Text, "| param") {
			require.True(t, strings.HasPrefix(c.Text, "| Name | Description |\n| --- | --- |\n"), c.Text[:40])
		}
	}
	// Every row is in exactly one chunk.
	var rows int
	for _, c := range chunks {
		rows += strings.Count(c.Text, "| param")
	}
	require.Equal(t, 12, rows)
	require.Contains(t, chunks[len(chunks)-1].Text, "After the table.")
}

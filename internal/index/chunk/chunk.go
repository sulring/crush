// Package chunk splits source files and documents into search chunks that
// follow their structure: declarations and members for brace languages,
// indentation blocks for Python and YAML, heading sections for prose. It
// is language-agnostic by design: no grammar per language, just a few
// structural scanners that cover most source code, and a window fallback
// for everything else.
package chunk

import (
	"path/filepath"
	"strings"
)

// Version identifies the chunking rules. Bump it whenever a change would
// split an unchanged file differently, so indexes re-chunk their files.
const Version = 2

// Target sizes of a chunk. Small siblings are merged up to these; larger
// blocks are split.
const (
	targetLines = 60
	targetChars = 2400
	maxLines    = 120
)

// Kind classifies a chunk.
type Kind string

const (
	// KindDecl is a declaration: a function, a method, a type.
	KindDecl Kind = "decl"
	// KindHeader is the part of a type outside its members: annotations,
	// signature, fields.
	KindHeader Kind = "header"
	// KindSection is a prose or config section.
	KindSection Kind = "section"
	// KindWindow is a fixed window of lines from a file with no structure
	// Crush recognizes.
	KindWindow Kind = "window"
)

// Chunk is one searchable piece of a file. Lines are 1-based and
// inclusive.
type Chunk struct {
	StartLine int
	EndLine   int
	// Symbol names the chunk: a declaration's signature, a heading path
	// or a YAML key path. It may be empty.
	Symbol string
	Kind   Kind
	Text   string
}

// Split chunks content according to the file's type.
func Split(path string, content []byte) []Chunk {
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var chunks []Chunk
	switch languageOf(path) {
	case langBrace:
		chunks = splitBrace(lines)
	case langIndent:
		chunks = splitIndent(lines, isKeyValueFile(path))
	case langMarkdown:
		chunks = splitMarkdown(lines)
	case langHTML:
		chunks = splitHTML(lines)
	}
	if len(chunks) == 0 {
		chunks = splitWindow(lines)
	}
	return chunks
}

// EmbeddingText is what gets embedded for a chunk: its path and symbol
// give the model context the body alone lacks.
func EmbeddingText(path string, c Chunk) string {
	const maxChars = 8000
	var b strings.Builder
	b.WriteString(filepath.ToSlash(path))
	b.WriteByte('\n')
	if c.Symbol != "" {
		b.WriteString(c.Symbol)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.WriteString(c.Text)
	s := b.String()
	if len(s) > maxChars {
		s = s[:maxChars]
	}
	return s
}

type language int

const (
	langOther language = iota
	langBrace
	langIndent
	langMarkdown
	langHTML
)

var extLanguages = map[string]language{
	".java": langBrace, ".groovy": langBrace, ".gradle": langBrace,
	".kt": langBrace, ".kts": langBrace, ".scala": langBrace,
	".ts": langBrace, ".tsx": langBrace, ".mts": langBrace, ".cts": langBrace,
	".js": langBrace, ".jsx": langBrace, ".mjs": langBrace, ".cjs": langBrace,
	".go": langBrace, ".cs": langBrace, ".rs": langBrace, ".swift": langBrace,
	".php": langBrace, ".c": langBrace, ".h": langBrace, ".cc": langBrace,
	".cpp": langBrace, ".hpp": langBrace, ".cxx": langBrace, ".dart": langBrace,
	".css": langBrace, ".scss": langBrace, ".less": langBrace, ".proto": langBrace,
	".json": langBrace, ".zig": langBrace,

	".py": langIndent, ".yaml": langIndent, ".yml": langIndent,
	".toml": langIndent, ".properties": langIndent, ".ini": langIndent,
	".cfg": langIndent, ".conf": langIndent, ".env": langIndent,

	".md": langMarkdown, ".mdx": langMarkdown, ".markdown": langMarkdown,
	".rst": langMarkdown, ".adoc": langMarkdown, ".txt": langMarkdown,

	".html": langHTML, ".htm": langHTML,
}

func languageOf(path string) language {
	return extLanguages[strings.ToLower(filepath.Ext(path))]
}

func isKeyValueFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml", ".toml", ".properties", ".ini", ".cfg", ".conf", ".env":
		return true
	}
	return false
}

// block is a range of lines [start, end) with a symbol, before it becomes
// a chunk.
type block struct {
	start, end int
	symbol     string
	kind       Kind
	// prefix is text put before the block's lines, such as the header
	// of a table the block continues.
	prefix string
}

func (b block) lines() int { return b.end - b.start }

func chars(lines []string, start, end int) int {
	n := 0
	for _, l := range lines[start:end] {
		n += len(l) + 1
	}
	return n
}

// mergeSmall merges runs of adjacent small blocks up to the target size,
// cAST style: a chunk of several tiny getters beats a chunk per getter.
// A merged block lists the symbols of its first few parts.
func mergeSmall(lines []string, blocks []block) []block {
	const maxSymbols = 3
	var out []block
	var parts []int // Symbols merged into the last block so far.
	for _, b := range blocks {
		if n := len(out); n > 0 {
			prev := &out[n-1]
			if prev.end == b.start && b.end-prev.start <= targetLines &&
				chars(lines, prev.start, b.end) <= targetChars {
				prev.end = b.end
				if b.kind == KindDecl {
					prev.kind = KindDecl
				}
				switch {
				case b.symbol == "" || strings.Contains(prev.symbol, b.symbol):
				case prev.symbol == "":
					prev.symbol = b.symbol
					parts[n-1] = 1
				case parts[n-1] < maxSymbols:
					prev.symbol += " | " + b.symbol
					parts[n-1]++
				case parts[n-1] == maxSymbols:
					prev.symbol += " | …"
					parts[n-1]++
				}
				continue
			}
		}
		out = append(out, b)
		parts = append(parts, 1)
	}
	return out
}

// splitLarge breaks blocks over maxLines at blank lines, falling back to
// hard cuts. Every piece keeps the block's symbol, so a piece from the
// middle of a long method still says which method it is from.
func splitLarge(lines []string, blocks []block) []block {
	var out []block
	for _, b := range blocks {
		if b.lines() <= maxLines {
			out = append(out, b)
			continue
		}
		start := b.start
		for start < b.end {
			end := min(start+targetLines, b.end)
			if end < b.end {
				// Look ahead a little for a blank line to cut at.
				cut := -1
				for i := end; i < min(end+targetLines/2, b.end); i++ {
					if strings.TrimSpace(lines[i]) == "" {
						cut = i + 1
						break
					}
				}
				if cut > 0 {
					end = cut
				}
				if b.end-end < targetLines/4 {
					end = b.end
				}
			}
			out = append(out, block{start: start, end: end, symbol: b.symbol, kind: b.kind})
			start = end
		}
	}
	return out
}

// toChunks trims blank edge lines and renders blocks as chunks.
func toChunks(lines []string, blocks []block) []Chunk {
	chunks := make([]Chunk, 0, len(blocks))
	for _, b := range blocks {
		start, end := b.start, b.end
		for start < end && strings.TrimSpace(lines[start]) == "" {
			start++
		}
		for end > start && strings.TrimSpace(lines[end-1]) == "" {
			end--
		}
		if start >= end {
			continue
		}
		chunks = append(chunks, Chunk{
			StartLine: start + 1,
			EndLine:   end,
			Symbol:    b.symbol,
			Kind:      b.kind,
			Text:      b.prefix + strings.Join(lines[start:end], "\n"),
		})
	}
	return chunks
}

func splitWindow(lines []string) []Chunk {
	const overlap = 10
	var blocks []block
	for start := 0; start < len(lines); {
		end := min(start+targetLines, len(lines))
		blocks = append(blocks, block{start: start, end: end, kind: KindWindow})
		if end == len(lines) {
			break
		}
		start = end - overlap
	}
	return toChunks(lines, blocks)
}

// symbolOf shortens a signature line to a symbol.
func symbolOf(line string) string {
	s := strings.TrimSpace(line)
	if i := strings.IndexByte(s, '{'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	s = strings.TrimSuffix(s, "=>")
	s = strings.TrimSpace(s)
	const maxLen = 160
	if len(s) > maxLen {
		s = s[:maxLen]
	}
	return s
}

package chunk

import (
	"regexp"
	"strings"
)

// indentOf returns the indentation width of a line, counting a tab as
// four columns.
func indentOf(line string) int {
	n := 0
	for _, c := range line {
		switch c {
		case ' ':
			n++
		case '\t':
			n += 4
		default:
			return n
		}
	}
	return n
}

func isBlank(line string) bool { return strings.TrimSpace(line) == "" }

func isHashComment(line string) bool {
	s := strings.TrimSpace(line)
	return strings.HasPrefix(s, "#") || strings.HasPrefix(s, ";") || strings.HasPrefix(s, "!")
}

var sectionHeaderRE = regexp.MustCompile(`^\s*\[\[?[^\]]+\]\]?\s*$`)

// splitIndent chunks indentation-structured files: Python, YAML, TOML,
// INI and properties files. keyValue selects key-path symbols
// ("spring.datasource.url") over signature symbols ("def handle(req)").
func splitIndent(lines []string, keyValue bool) []Chunk {
	blocks := partitionIndent(lines, 0, len(lines), "", keyValue)
	blocks = mergeSmall(lines, blocks)
	blocks = splitLarge(lines, blocks)
	return toChunks(lines, blocks)
}

func partitionIndent(lines []string, s, e int, parent string, keyValue bool) []block {
	// The level of this range is the indentation of its first structural
	// line.
	level := -1
	for i := s; i < e; i++ {
		if !isBlank(lines[i]) && !isHashComment(lines[i]) {
			level = indentOf(lines[i])
			break
		}
	}
	if level < 0 {
		return []block{{start: s, end: e, symbol: parent, kind: KindSection}}
	}

	var out []block
	pendingStart := -1 // Comments and blank lines waiting for a block.
	for i := s; i < e; {
		line := lines[i]
		if isBlank(line) || isHashComment(line) || indentOf(line) > level {
			if pendingStart < 0 {
				pendingStart = i
			}
			i++
			continue
		}
		// A structural line at this level starts a block that runs until
		// the next one.
		end := i + 1
		section := keyValue && sectionHeaderRE.MatchString(line)
		for end < e {
			l := lines[end]
			if !isBlank(l) && !isHashComment(l) {
				if section {
					if sectionHeaderRE.MatchString(l) && indentOf(l) <= level {
						break
					}
				} else if indentOf(l) <= level {
					break
				}
			}
			end++
		}
		// Trailing comments belong to the next block.
		for end > i+1 && (isBlank(lines[end-1]) || isHashComment(lines[end-1])) && end < e {
			end--
		}
		start := i
		if pendingStart >= 0 {
			start = pendingStart
			pendingStart = -1
		}

		symbol := indentSymbol(line, parent, keyValue)
		if end-start > targetLines && !section {
			children := partitionIndent(lines, i+1, end, symbol, keyValue)
			out = append(out, block{start: start, end: i + 1, symbol: symbol, kind: KindSection})
			out = append(out, children...)
		} else {
			out = append(out, block{start: start, end: end, symbol: symbol, kind: KindSection})
		}
		i = end
	}
	if pendingStart >= 0 {
		if n := len(out); n > 0 && out[n-1].end == pendingStart {
			out[n-1].end = e
		} else {
			out = append(out, block{start: pendingStart, end: e, symbol: parent, kind: KindSection})
		}
	}
	return out
}

func indentSymbol(line, parent string, keyValue bool) string {
	s := strings.TrimSpace(line)
	if !keyValue {
		s = strings.TrimSuffix(symbolOf(s), ":")
		if parent != "" {
			return parent + " > " + s
		}
		return s
	}
	if sectionHeaderRE.MatchString(s) {
		return strings.Trim(s, "[] ")
	}
	s = strings.TrimPrefix(s, "- ")
	if i := strings.IndexAny(s, ":="); i >= 0 {
		s = s[:i]
	}
	s = strings.Trim(strings.TrimSpace(s), `"'`)
	if parent != "" && s != "" {
		return parent + "." + s
	}
	if s == "" {
		return parent
	}
	return s
}

// splitHTML chunks HTML: small files, such as component templates, stay
// whole; larger ones are split by element nesting, which their
// indentation follows in practice.
func splitHTML(lines []string) []Chunk {
	const wholeFile = 150
	if len(lines) <= wholeFile {
		return toChunks(lines, []block{{start: 0, end: len(lines), symbol: htmlTitle(lines), kind: KindSection}})
	}
	blocks := partitionIndent(lines, 0, len(lines), htmlTitle(lines), false)
	blocks = mergeSmall(lines, blocks)
	blocks = splitLarge(lines, blocks)
	return toChunks(lines, blocks)
}

var htmlTitleRE = regexp.MustCompile(`(?is)<(?:title|h1)[^>]*>(.*?)</(?:title|h1)>`)

func htmlTitle(lines []string) string {
	head := strings.Join(lines[:min(len(lines), 200)], "\n")
	if m := htmlTitleRE.FindStringSubmatch(head); m != nil {
		return symbolOf(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(m[1], ""))
	}
	return ""
}

package chunk

import (
	"regexp"
	"strings"
)

var (
	atxHeadingRE  = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*#*\s*$`)
	adocHeadingRE = regexp.MustCompile(`^(={1,6})\s+(.+?)\s*$`)
	setextRE      = regexp.MustCompile(`^\s*(=+|-+)\s*$`)
	fenceRE       = regexp.MustCompile("^\\s*(```|~~~)")
)

// splitMarkdown chunks prose at headings. Each section's symbol is its
// heading path ("Install > Linux > Arch"). Returns nil when the text has
// no headings, leaving it to the window splitter.
func splitMarkdown(lines []string) []Chunk {
	type heading struct {
		line  int
		level int
		title string
	}
	var headings []heading
	inFence := false
	for i, line := range lines {
		if fenceRE.MatchString(line) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if m := atxHeadingRE.FindStringSubmatch(line); m != nil {
			headings = append(headings, heading{i, len(m[1]), m[2]})
			continue
		}
		if m := adocHeadingRE.FindStringSubmatch(line); m != nil {
			headings = append(headings, heading{i, len(m[1]), m[2]})
			continue
		}
		// Setext: a text line underlined with === or ---.
		if i > 0 && setextRE.MatchString(line) && !isBlank(lines[i-1]) &&
			(len(headings) == 0 || headings[len(headings)-1].line != i-1) {
			level := 2
			if strings.Contains(line, "=") {
				level = 1
			}
			headings = append(headings, heading{i - 1, level, strings.TrimSpace(lines[i-1])})
		}
	}
	if len(headings) == 0 {
		return nil
	}

	var blocks []block
	if headings[0].line > 0 {
		blocks = append(blocks, block{start: 0, end: headings[0].line, kind: KindSection})
	}
	var path []heading
	for i, h := range headings {
		for len(path) > 0 && path[len(path)-1].level >= h.level {
			path = path[:len(path)-1]
		}
		path = append(path, h)
		titles := make([]string, len(path))
		for j, p := range path {
			titles[j] = p.title
		}
		end := len(lines)
		if i+1 < len(headings) {
			end = headings[i+1].line
		}
		blocks = append(blocks, block{start: h.line, end: end, symbol: strings.Join(titles, " > "), kind: KindSection})
	}
	blocks = mergeSmall(lines, blocks)
	blocks = splitLarge(lines, blocks)
	blocks = splitWide(lines, blocks)
	return toChunks(lines, blocks)
}

var tableSepRE = regexp.MustCompile(`^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$`)

// splitWide breaks sections with many characters on few lines, typically
// tables whose cells hold whole paragraphs, at row or paragraph
// boundaries. A piece that continues a table repeats its header, so the
// rows keep their column names.
func splitWide(lines []string, blocks []block) []block {
	var out []block
	for _, b := range blocks {
		if chars(lines, b.start, b.end) <= targetChars*3/2 {
			out = append(out, b)
			continue
		}
		header := ""
		start, size, prefix := b.start, 0, b.prefix
		for i := b.start; i < b.end; i++ {
			line := lines[i]
			isRow := strings.HasPrefix(strings.TrimSpace(line), "|")
			isSep := tableSepRE.MatchString(line)
			switch {
			case isRow && !isSep && i+1 < b.end && tableSepRE.MatchString(lines[i+1]):
				// A table starts: remember its header and separator.
				header = line + "\n" + lines[i+1] + "\n"
			case !isRow:
				header = ""
			}
			bodyRow := isRow && !isSep && header != "" && i > b.start && !strings.HasPrefix(header, line+"\n")
			if i > start && size >= targetChars && (bodyRow || strings.TrimSpace(lines[i-1]) == "") {
				out = append(out, block{start: start, end: i, symbol: b.symbol, kind: b.kind, prefix: prefix})
				start, size, prefix = i, 0, ""
				if bodyRow {
					prefix = header
				}
			}
			size += len(line) + 1
		}
		out = append(out, block{start: start, end: b.end, symbol: b.symbol, kind: b.kind, prefix: prefix})
	}
	return out
}

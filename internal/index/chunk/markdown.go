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
	return toChunks(lines, blocks)
}

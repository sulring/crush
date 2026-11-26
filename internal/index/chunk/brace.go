package chunk

import (
	"regexp"
	"strings"
)

// lineDepth is the brace depth at the start and end of a line, ignoring
// braces inside strings and comments.
type lineDepth struct {
	start, end int
}

// scanDepths lexes brace-language source just enough to track brace
// depth: line and block comments, single-line strings, triple-quoted
// strings (Groovy, Kotlin, Scala, Python-ish) and template strings with
// ${...} interpolation (JS, TS, Groovy GStrings use "..." with ${} too,
// but their braces balance anyway).
func scanDepths(lines []string) []lineDepth {
	const (
		stCode = iota
		stBlockComment
		stTriple
		stTemplate
	)
	state := stCode
	var tripleQuote string
	depth := 0
	// templateStack holds, for each open ${ inside a template string, the
	// depth at which its closing brace returns to the template.
	var templateStack []int
	out := make([]lineDepth, len(lines))

	for li, line := range lines {
		ld := lineDepth{start: depth}
		for i := 0; i < len(line); i++ {
			c := line[i]
			switch state {
			case stBlockComment:
				if c == '*' && i+1 < len(line) && line[i+1] == '/' {
					state = stCode
					i++
				}
				continue
			case stTriple:
				if strings.HasPrefix(line[i:], tripleQuote) {
					state = stCode
					i += len(tripleQuote) - 1
				} else if c == '\\' {
					i++
				}
				continue
			case stTemplate:
				switch {
				case c == '\\':
					i++
				case c == '`':
					state = stCode
				case c == '$' && i+1 < len(line) && line[i+1] == '{':
					templateStack = append(templateStack, depth)
					state = stCode
					i++
				}
				continue
			}

			// Code.
			switch c {
			case '/':
				if i+1 < len(line) {
					switch line[i+1] {
					case '/':
						i = len(line)
						continue
					case '*':
						state = stBlockComment
						i++
						continue
					}
				}
			case '"', '\'':
				if q := line[i : i+1]; strings.HasPrefix(line[i:], q+q+q) {
					tripleQuote = q + q + q
					rest := line[i+3:]
					if j := strings.Index(rest, tripleQuote); j >= 0 {
						i += 3 + j + 2
					} else {
						state = stTriple
						i = len(line)
					}
					continue
				}
				if j := closingQuote(line, i); j > 0 {
					i = j
				}
				// An unmatched quote (a Rust lifetime, an apostrophe) is
				// just a character.
			case '`':
				state = stTemplate
			case '{':
				depth++
			case '}':
				if n := len(templateStack); n > 0 && templateStack[n-1] == depth {
					templateStack = templateStack[:n-1]
					state = stTemplate
					continue
				}
				if depth > 0 {
					depth--
				}
			}
		}
		ld.end = depth
		// A template string spanning lines keeps its state; a block
		// comment too. Single-line strings never do.
		out[li] = ld
	}
	return out
}

// closingQuote returns the index of the quote closing the string that
// starts at line[i], or -1 when the line has none.
func closingQuote(line string, i int) int {
	q := line[i]
	for j := i + 1; j < len(line); j++ {
		switch line[j] {
		case '\\':
			j++
		case q:
			return j
		}
	}
	return -1
}

// isLeading reports whether a line belongs to the declaration below it:
// a comment, an annotation, a decorator or an attribute.
func isLeading(line string) bool {
	s := strings.TrimSpace(line)
	return strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/*") ||
		strings.HasPrefix(s, "*") || strings.HasPrefix(s, "@") ||
		strings.HasPrefix(s, "#[") || strings.HasPrefix(s, "#!") ||
		(strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]"))
}

func splitBrace(lines []string) []Chunk {
	depths := scanDepths(lines)
	units := partition(lines, depths, 0, len(lines), 0, "")
	units = mergeSmall(lines, units)
	units = splitLarge(lines, units)
	return toChunks(lines, units)
}

// partition splits lines [s, e), whose brace depth is at least level,
// into declaration blocks at that level and the loose lines between them.
// Large containers (classes, namespaces, objects) are split further into
// their members.
func partition(lines []string, depths []lineDepth, s, e, level int, parent string) []block {
	var out []block
	looseStart := -1
	flushLoose := func(end int) {
		if looseStart >= 0 && looseStart < end {
			out = append(out, block{start: looseStart, end: end, symbol: parent, kind: KindHeader})
		}
		looseStart = -1
	}

	for i := s; i < e; {
		d := depths[i]
		opensHere := d.start == level && d.end > level
		// Allman style: the signature line is followed by a line that
		// only opens the brace.
		allman := d.start == level && d.end == level && i+1 < e &&
			strings.TrimSpace(lines[i+1]) == "{" && strings.TrimSpace(lines[i]) != ""
		if !opensHere && !allman {
			if looseStart < 0 {
				looseStart = i
			}
			i++
			continue
		}

		sigLine := i
		openLine := i
		if allman {
			openLine = i + 1
		}
		// The block ends on the first line, from its opening line on,
		// that returns to this level.
		end := openLine
		for end < e && depths[end].end > level {
			end++
		}
		if end >= e {
			end = e - 1
		}
		blockEnd := end + 1

		// A signature may span lines ("func f(\n a int,\n) error {");
		// take its earlier lines back from the loose lines, then the
		// comments and annotations above it.
		sigStart := sigLine
		for looseStart >= 0 && sigStart-1 >= looseStart && continues(lines[sigStart-1], lines[sigStart]) {
			sigStart--
		}
		start := sigStart
		for looseStart >= 0 && start-1 >= looseStart && isLeading(lines[start-1]) {
			start--
		}
		flushLoose(start)

		symbol := symbolOf(joinSignature(lines[sigStart : sigLine+1]))
		if parent != "" {
			symbol = parent + " > " + symbol
		}
		inner := openLine + 1
		innerEnd := end // The closing line stays with the last member.
		if blockEnd-start > targetLines && innerEnd > inner && isContainer(lines[sigStart:sigLine+1]) &&
			hasMembers(depths, inner, innerEnd, level+1) {
			members := partition(lines, depths, inner, innerEnd, level+1, containerName(joinSignature(lines[sigStart:sigLine+1]), parent))
			// The opening lines head the container.
			out = append(out, block{start: start, end: inner, symbol: symbol, kind: KindHeader})
			if n := len(members); n > 0 {
				members[n-1].end = blockEnd
			}
			out = append(out, members...)
		} else {
			out = append(out, block{start: start, end: blockEnd, symbol: symbol, kind: KindDecl})
		}
		i = blockEnd
	}
	flushLoose(e)
	return out
}

// hasMembers reports whether lines [s, e) open at least two blocks at
// level, which makes their enclosing block a container worth splitting.
func hasMembers(depths []lineDepth, s, e, level int) bool {
	n := 0
	for i := s; i < e; i++ {
		if depths[i].start == level && depths[i].end > level {
			n++
			if n >= 2 {
				return true
			}
		}
	}
	return false
}

var containerNameRE = regexp.MustCompile(`\b(?:class|interface|enum|record|object|trait|struct|impl|module|namespace|extension|protocol|type)\s+([A-Za-z_$][\w$]*(?:\s+for\s+[A-Za-z_$][\w$]*)?)`)

// containerName names a container for its members' symbols: the type name
// when the signature declares one, the whole signature otherwise.
func containerName(sig, parent string) string {
	name := symbolOf(sig)
	if m := containerNameRE.FindStringSubmatch(sig); m != nil {
		name = m[1]
	}
	if parent != "" {
		return parent + " > " + name
	}
	return name
}

// continues reports whether line prev is an earlier line of the same
// signature as next.
func continues(prev, next string) bool {
	p, n := strings.TrimSpace(prev), strings.TrimSpace(next)
	if p == "" || isLeading(p) {
		return false
	}
	for _, suf := range []string{"(", ",", "=>", "->", "<", "&&", "||", "+", ":"} {
		if strings.HasSuffix(p, suf) {
			return true
		}
	}
	for _, pre := range []string{")", ".", "extends ", "implements ", "throws ", "where ", ": ", "with ", ">"} {
		if strings.HasPrefix(n, pre) {
			return true
		}
	}
	return false
}

var spaceRE = regexp.MustCompile(`\s+`)

func joinSignature(lines []string) string {
	return spaceRE.ReplaceAllString(strings.TrimSpace(strings.Join(lines, " ")), " ")
}

var containerRE = regexp.MustCompile(`\b(?:class|interface|enum|record|object|trait|impl|module|namespace|extension|protocol)\b|\bstruct\s*\{|\binterface\s*\{`)

// isContainer reports whether a signature declares a type or namespace,
// whose members are worth their own chunks. A long function is split by
// size instead.
func isContainer(sig []string) bool {
	return containerRE.MatchString(joinSignature(sig))
}

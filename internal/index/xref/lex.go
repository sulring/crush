package xref

import (
	"sort"
	"strings"
)

// lang is the source language of a file, as far as extraction cares.
type lang int

const (
	langNone lang = iota
	langJava
	langGroovy
	langKotlin
	langTS // TypeScript and JavaScript.
	langPython
	langGo
)

// interpolates reports whether double-quoted strings interpolate ${...}
// expressions in the language. Template literals always do in TS.
func (l lang) interpolates() bool { return l == langGroovy || l == langKotlin }

// jvm reports whether the language is a JVM language, whose strings hold
// Spring property placeholders.
func (l lang) jvm() bool { return l == langJava || l == langGroovy || l == langKotlin }

// source is a file prepared for extraction: the code, and a skeleton of
// the same length where comments and string contents are blanked, so
// structure (parens, braces, keywords) can be found without being fooled
// by text.
type source struct {
	lang lang
	code string
	skel string
	nl   []int // Offsets of newlines.
}

func newSource(code string, l lang) *source {
	s := &source{lang: l, code: code, skel: mask(code, l)}
	for i := 0; i < len(code); i++ {
		if code[i] == '\n' {
			s.nl = append(s.nl, i)
		}
	}
	return s
}

// line returns the 1-based line of an offset.
func (s *source) line(off int) int {
	return sort.SearchInts(s.nl, off) + 1
}

// mask blanks comments and the contents of string literals, keeping
// newlines and the quote characters, so offsets stay valid.
func mask(code string, l lang) string {
	b := []byte(code)
	blank := func(from, to int) {
		for i := from; i < to && i < len(b); i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}
	n := len(code)
	for i := 0; i < n; {
		c := code[i]
		switch {
		case c == '/' && i+1 < n && code[i+1] == '/' && l != langPython:
			end := strings.IndexByte(code[i:], '\n')
			if end < 0 {
				end = n - i
			}
			blank(i, i+end)
			i += end
		case c == '/' && i+1 < n && code[i+1] == '*' && l != langPython:
			end := strings.Index(code[i+2:], "*/")
			if end < 0 {
				end = n - i - 2
			}
			blank(i, i+2+end+2)
			i += 2 + end + 2
		case c == '#' && l == langPython:
			end := strings.IndexByte(code[i:], '\n')
			if end < 0 {
				end = n - i
			}
			blank(i, i+end)
			i += end
		case c == '"' || c == '\'' || (c == '`' && (l == langTS || l == langGo)):
			end := stringEnd(code, i, l)
			q := quoteLen(code, i, l)
			blank(i+q, end-q)
			i = end
		default:
			i++
		}
	}
	return string(b)
}

// quoteLen returns the length of the quote opening a string at i: 3 for
// triple quotes, 1 otherwise.
func quoteLen(code string, i int, l lang) int {
	c := code[i]
	if c != '`' && (l == langGroovy || l == langKotlin || l == langPython || (l == langJava && c == '"')) &&
		strings.HasPrefix(code[i:], strings.Repeat(string(c), 3)) {
		return 3
	}
	return 1
}

// stringEnd returns the offset just past the string literal starting at
// i. Unterminated single-line strings end at the line's end.
func stringEnd(code string, i int, l lang) int {
	q := quoteLen(code, i, l)
	quote := code[i : i+q]
	multiline := q == 3 || code[i] == '`'
	depth := 0 // ${...} nesting inside template literals.
	for j := i + q; j < len(code); j++ {
		c := code[j]
		switch {
		case c == '\\' && (code[i] != '`' || l != langGo):
			j++
		case c == '\n' && !multiline:
			return j
		case code[i] == '`' && l == langTS && c == '$' && j+1 < len(code) && code[j+1] == '{':
			depth++
			j++
		case depth > 0 && c == '}':
			depth--
		case depth == 0 && strings.HasPrefix(code[j:], quote):
			return j + q
		}
	}
	return len(code)
}

// matching returns the offset of the bracket closing the one at open, or
// -1. It reads the skeleton, so brackets in strings and comments do not
// count.
func (s *source) matching(open int) int {
	if open < 0 || open >= len(s.skel) {
		return -1
	}
	var closer byte
	switch s.skel[open] {
	case '(':
		closer = ')'
	case '[':
		closer = ']'
	case '{':
		closer = '}'
	default:
		return -1
	}
	opener := s.skel[open]
	depth := 0
	for i := open; i < len(s.skel); i++ {
		switch s.skel[i] {
		case opener:
			depth++
		case closer:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// span is a [start, end) range of a source.
type span struct{ start, end int }

func (s *source) text(sp span) string { return s.code[sp.start:sp.end] }

// splitTop splits [start, end) at sep characters outside brackets.
func (s *source) splitTop(start, end int, sep byte) []span {
	var out []span
	depth := 0
	from := start
	for i := start; i < end; i++ {
		switch s.skel[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case sep:
			if depth == 0 {
				out = append(out, trimSpan(s.code, span{from, i}))
				from = i + 1
			}
		}
	}
	if last := trimSpan(s.code, span{from, end}); last.end > last.start || len(out) > 0 {
		out = append(out, last)
	}
	return out
}

func trimSpan(code string, sp span) span {
	for sp.start < sp.end && isSpace(code[sp.start]) {
		sp.start++
	}
	for sp.end > sp.start && isSpace(code[sp.end-1]) {
		sp.end--
	}
	return sp
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func isIdentStart(c byte) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdent(c byte) bool { return isIdentStart(c) || (c >= '0' && c <= '9') }

// skipSpace returns the first non-space offset at or after i.
func (s *source) skipSpace(i int) int {
	for i < len(s.skel) && isSpace(s.skel[i]) {
		i++
	}
	return i
}

// identBefore returns the identifier ending just before i (skipping
// spaces), and where it starts.
func (s *source) identBefore(i int) (string, int) {
	j := i
	for j > 0 && isSpace(s.skel[j-1]) {
		j--
	}
	end := j
	for j > 0 && isIdent(s.skel[j-1]) {
		j--
	}
	return s.skel[j:end], j
}

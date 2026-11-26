package index

import (
	"strings"
	"unicode"
)

// splitIdentifier splits a compound identifier into lowercase words:
// "ScheduleConflictService" → schedule conflict service, "max_file_size"
// → max file size, "HTTPClient2" → http client 2. Plain words come back
// as themselves.
func splitIdentifier(id string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(id)
	for i, r := range rs {
		switch {
		case r == '_' || r == '$' || r == '-':
			flush()
			continue
		case unicode.IsUpper(r):
			// A new word starts at an upper-case letter after a lower-case
			// one or a digit ("fooBar"), and at the last upper-case letter
			// of an acronym followed by a lower-case one ("HTTPClient").
			if i > 0 {
				prev := rs[i-1]
				next := rune(0)
				if i+1 < len(rs) {
					next = rs[i+1]
				}
				if unicode.IsLower(prev) || unicode.IsDigit(prev) ||
					(unicode.IsUpper(prev) && unicode.IsLower(next)) {
					flush()
				}
			}
		case unicode.IsDigit(r):
			if i > 0 && !unicode.IsDigit(rs[i-1]) {
				flush()
			}
		default:
			if i > 0 && unicode.IsDigit(rs[i-1]) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

func isIdentRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}

// identifiers returns the identifier-like tokens of text, in order, with
// duplicates.
func identifiers(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return !isIdentRune(r) })
}

// expandIdentifiers returns the words of the compound identifiers in
// text, deduplicated, for the full-text index: the tokenizer sees
// "ScheduleConflictService" as one token, so a search for "schedule
// conflict" would otherwise miss it.
func expandIdentifiers(text string) string {
	seen := map[string]bool{}
	var out []string
	for _, id := range identifiers(text) {
		words := splitIdentifier(id)
		if len(words) < 2 {
			continue
		}
		for _, w := range words {
			if len(w) < 2 || seen[w] {
				continue
			}
			seen[w] = true
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

var stopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true,
	"be": true, "by": true, "do": true, "does": true, "for": true, "from": true,
	"how": true, "i": true, "in": true, "is": true, "it": true, "of": true,
	"on": true, "or": true, "the": true, "this": true, "to": true, "we": true,
	"what": true, "where": true, "which": true, "who": true, "why": true,
	"with": true, "when": true, "code": true, "find": true, "get": true,
}

// ftsQuery turns a free-form query into an FTS5 expression: every word
// and identifier part, OR'ed, so BM25 ranks chunks by how many of them
// they hold and how rare they are. Longer terms also match as prefixes
// ("schedul" finds "scheduler").
func ftsQuery(q string) string {
	seen := map[string]bool{}
	var terms []string
	add := func(w string) {
		w = strings.ToLower(w)
		if len(w) < 2 || stopWords[w] || seen[w] {
			return
		}
		seen[w] = true
		term := `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
		if len(w) >= 4 {
			term += "*"
		}
		terms = append(terms, term)
	}
	for _, id := range identifiers(q) {
		add(id)
		if words := splitIdentifier(id); len(words) > 1 {
			for _, w := range words {
				add(w)
			}
		}
	}
	return strings.Join(terms, " OR ")
}

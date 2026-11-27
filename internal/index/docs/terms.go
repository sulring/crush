package docs

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	inlineCodeRE = regexp.MustCompile("`([^`\n]{3,80})`")
	emphasisRE   = regexp.MustCompile(`(?:^|[\s(])[_*]{1,2}([^_*\s][^_*\n]{1,60}?)[_*]{1,2}`)
	routeRE      = regexp.MustCompile(`(?:^|[\s"'(=])(/[A-Za-z][A-Za-z0-9._-]*(?:/[A-Za-z0-9._{}:*-]+)+)`)
	wordRE       = regexp.MustCompile(`[A-Za-z_$][A-Za-z0-9_$.]*[A-Za-z0-9_$]`)
)

// CodeTerms returns the words of a page likely to name things in code:
// a title that is an identifier, identifiers in inline code or emphasis,
// identifiers written in compound form anywhere (camelCase, snake_case,
// dotted names), and routes. Ordinary words are left out; whether a term
// is distinctive is for the code index to say.
func CodeTerms(title, markdown string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(t string) {
		t = strings.Trim(t, ".:,;()[]\"'_*")
		if len(t) < 4 || seen[strings.ToLower(t)] {
			return
		}
		seen[strings.ToLower(t)] = true
		out = append(out, t)
	}
	if t := strings.TrimSpace(title); !strings.ContainsAny(t, " \t") && wordRE.MatchString(t) {
		add(t)
	}
	text := stripFences(markdown)
	for _, m := range routeRE.FindAllStringSubmatch(text, -1) {
		add(routeLiteral(m[1]))
	}
	for _, re := range []*regexp.Regexp{inlineCodeRE, emphasisRE} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			for _, w := range wordRE.FindAllString(m[1], -1) {
				if Identifier(w) {
					add(w)
				}
			}
		}
	}
	// Compound names count anywhere, examples in code blocks included.
	for _, w := range wordRE.FindAllString(markdown, -1) {
		if Compound(w) {
			add(w)
		}
	}
	return out
}

// routeLiteral returns a route up to its first variable part.
func routeLiteral(r string) string {
	var keep []string
	for seg := range strings.SplitSeq(strings.Trim(r, "/"), "/") {
		if seg == "" || strings.ContainsAny(seg, "{}:*") {
			break
		}
		keep = append(keep, seg)
	}
	if len(keep) < 2 {
		return ""
	}
	return "/" + strings.Join(keep, "/")
}

// Identifier reports whether a word could name something in code: a
// compound name, or a single word written like one in code text.
func Identifier(w string) bool {
	if Compound(w) {
		return true
	}
	if len(w) < 4 {
		return false
	}
	for _, r := range w {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return true
}

// Compound reports whether a word is a compound identifier: camelCase or
// PascalCase with an inner capital, snake_case, or a dotted name like
// playout.events.
func Compound(w string) bool {
	if len(w) < 5 || strings.HasSuffix(w, ".") {
		return false
	}
	if strings.Contains(w, ".") {
		parts := strings.Split(w, ".")
		if len(parts) < 2 {
			return false
		}
		for _, p := range parts {
			if p == "" || unicode.IsDigit(rune(p[0])) {
				return false
			}
		}
		// Abbreviations (z.B., e.g.) and file names (x.html) are not
		// names in code; a dotted name has longer parts.
		return len(parts[0]) >= 3 && len(parts[len(parts)-1]) >= 3 && !commonExt[strings.ToLower(parts[len(parts)-1])]
	}
	if strings.Contains(strings.Trim(w, "_"), "_") {
		return true
	}
	rs := []rune(w)
	for i := 1; i < len(rs); i++ {
		if unicode.IsUpper(rs[i]) && unicode.IsLower(rs[i-1]) {
			return true
		}
	}
	return false
}

var commonExt = map[string]bool{
	"html": true, "htm": true, "pdf": true, "png": true, "jpg": true, "jpeg": true,
	"gif": true, "svg": true, "doc": true, "docx": true, "xlsx": true, "txt": true,
	"com": true, "org": true, "net": true, "de": true,
}

func stripFences(md string) string {
	var b strings.Builder
	inFence := false
	for line := range strings.SplitSeq(md, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inFence = !inFence
			continue
		}
		if !inFence {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

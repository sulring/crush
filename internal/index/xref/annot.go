package xref

import (
	"regexp"
	"strings"
)

// annotation is an @Name or @Name(...) in code: a Java/Groovy/Kotlin
// annotation, a TypeScript or Python decorator.
type annotation struct {
	name       string // Simple name: "GetMapping" for @org.x.GetMapping.
	start, end int    // From '@' to just past the name or ')'.
	args       span   // Inside the parentheses.
	hasArgs    bool
}

// annotationAt parses an annotation starting at off ('@').
func (s *source) annotationAt(off int) (annotation, bool) {
	if off >= len(s.skel) || s.skel[off] != '@' || off+1 >= len(s.skel) || !isIdentStart(s.skel[off+1]) {
		return annotation{}, false
	}
	if off > 0 && (isIdent(s.skel[off-1]) || s.skel[off-1] == '.') {
		return annotation{}, false
	}
	j := off + 1
	for j < len(s.skel) && (isIdent(s.skel[j]) || (s.skel[j] == '.' && j+1 < len(s.skel) && isIdentStart(s.skel[j+1]))) {
		j++
	}
	full := s.skel[off+1 : j]
	a := annotation{name: full[strings.LastIndexByte(full, '.')+1:], start: off, end: j}
	k := s.skipSpace(j)
	if k < len(s.skel) && s.skel[k] == '(' {
		if close := s.matching(k); close > 0 {
			a.args = span{k + 1, close}
			a.hasArgs = true
			a.end = close + 1
		}
	}
	return a, true
}

// annotations returns every annotation in the file, in order.
func (s *source) annotations() []annotation {
	var out []annotation
	for i := 0; i < len(s.skel); i++ {
		if s.skel[i] != '@' {
			continue
		}
		if a, ok := s.annotationAt(i); ok {
			out = append(out, a)
			i = a.end - 1
		}
	}
	return out
}

// group is a run of annotations on one declaration.
type group struct {
	anns []annotation
	decl decl
}

func (g group) find(names ...string) (annotation, bool) {
	for _, a := range g.anns {
		for _, n := range names {
			if a.name == n {
				return a, true
			}
		}
	}
	return annotation{}, false
}

// groups gathers annotations by the declaration they annotate.
func (s *source) groups() []group {
	anns := s.annotations()
	var out []group
	for i := 0; i < len(anns); {
		j := i
		for j+1 < len(anns) && s.skipSpace(anns[j].end) == anns[j+1].start {
			j++
		}
		g := group{anns: anns[i : j+1]}
		g.decl = s.declAt(anns[j].end)
		out = append(out, g)
		i = j + 1
	}
	return out
}

type declKind int

const (
	declOther declKind = iota
	declClass
	declMethod
	declField
)

// decl is the declaration following some annotations: a class, a method,
// a field or a parameter.
type decl struct {
	kind   declKind
	name   string
	start  int
	header span // From start to the body, ';', '=' or end of line.
	params span // Method parameters.
	body   span // Inside the braces of a class or method body; empty if none.
	// typ is the declared type of a field, or the return type of a
	// method, when written before the name.
	typ string
}

var (
	classDeclRE = regexp.MustCompile(`(?:^|[^.\w@])(?:@)?(class|interface|enum|record|object|trait)\s+([A-Za-z_$][\w$]*)`)
	keywords    = map[string]bool{
		"if": true, "for": true, "while": true, "switch": true, "catch": true, "return": true,
		"new": true, "throw": true, "synchronized": true, "else": true, "try": true, "do": true,
	}
	modifierRE = regexp.MustCompile(`\b(public|protected|private|static|final|abstract|open|override|suspend|async|default|readonly|export|internal|inline|transient|volatile|native|synchronized|fun|def|val|var|let|const)\b`)
)

// declAt classifies the declaration starting at or after off.
func (s *source) declAt(off int) decl {
	start := s.skipSpace(off)
	d := decl{start: start, body: span{-1, -1}, params: span{-1, -1}}
	depth := 0
	sawParen := false
	end := start
	stop := -1
	limit := min(len(s.skel), start+2000)
loop:
	for end = start; end < limit; end++ {
		c := s.skel[end]
		switch c {
		case '(', '[', '<':
			if c == '(' && depth == 0 && !sawParen {
				sawParen = true
				d.params.start = end + 1
				if close := s.matching(end); close > 0 {
					d.params.end = close
				}
			}
			depth++
		case ')', ']', '>':
			if depth > 0 {
				depth--
			}
		case '{', ';':
			if depth == 0 {
				stop = end
				break loop
			}
		case '=':
			if depth == 0 && end+1 < len(s.skel) && s.skel[end+1] != '>' && s.skel[end+1] != '=' {
				break loop
			}
		case ':':
			if s.lang == langPython && depth == 0 {
				break loop
			}
		case '\n':
			if depth == 0 && !sawParen && strings.TrimSpace(s.skel[start:end]) != "" {
				next := s.skipSpace(end)
				if next < len(s.skel) && s.skel[next] != '(' && s.skel[next] != '{' && s.skel[next] != ':' {
					break loop
				}
			}
		}
	}
	d.header = span{start, end}
	head := s.skel[start:end]
	if m := classDeclRE.FindStringSubmatch(" " + head); m != nil && (!sawParen || strings.Index(head, m[2]) < strings.IndexByte(head, '(')) {
		d.kind = declClass
		d.name = m[2]
		if stop >= 0 && s.skel[stop] == '{' {
			d.body = span{stop + 1, s.matching(stop)}
		} else if stop < 0 || s.skel[stop] != '{' {
			// Records and data classes: the body follows the header's
			// parentheses.
			if b := strings.IndexByte(s.skel[end:min(len(s.skel), end+400)], '{'); b >= 0 && s.skel[end] != ';' {
				open := end + b
				d.body = span{open + 1, s.matching(open)}
			}
		}
		return d
	}
	if sawParen && d.params.end > 0 {
		name, nameStart := s.identBefore(d.params.start - 1)
		// Skip generic type parameters: foo<T>(...)
		if name == "" {
			j := d.params.start - 2
			for j > start && s.skel[j] != '<' {
				j--
			}
			name, nameStart = s.identBefore(j)
		}
		if name != "" && !keywords[name] {
			d.kind = declMethod
			d.name = name
			d.typ = returnType(s.code[start:nameStart], s.code[d.params.end:end], s.lang)
			if stop >= 0 && s.skel[stop] == '{' {
				d.body = span{stop + 1, s.matching(stop)}
			}
			return d
		}
	}
	name, typ := fieldNameType(s.code[start:end], s.lang)
	if name != "" {
		d.kind = declField
		d.name = name
		d.typ = typ
	}
	return d
}

// returnType extracts a method's return type from the text before its
// name (Java, Groovy) or after its parameters (Kotlin, TypeScript).
func returnType(before, after string, l lang) string {
	after = strings.TrimSpace(after)
	if strings.HasPrefix(after, ":") {
		t := strings.TrimSpace(strings.TrimPrefix(after, ":"))
		if i := strings.IndexAny(t, "{=\n"); i >= 0 {
			t = t[:i]
		}
		return strings.TrimSpace(t)
	}
	before = modifierRE.ReplaceAllString(before, " ")
	before = strings.TrimSpace(stripAnnotations(before))
	if before == "" || l == langTS || l == langPython {
		return ""
	}
	fields := splitTypeTokens(before)
	if len(fields) == 0 {
		return ""
	}
	return fields[len(fields)-1]
}

// splitTypeTokens splits on spaces outside angle brackets, so
// "Map<String, Foo> x" gives "Map<String, Foo>", "x".
func splitTypeTokens(s string) []string {
	var out []string
	depth := 0
	cur := strings.Builder{}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '<':
			depth++
		case c == '>':
			depth--
		case isSpace(c) && depth == 0:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

var annotationTextRE = regexp.MustCompile(`@[\w.]+(\s*\([^()]*(\([^()]*\)[^()]*)*\))?`)

func stripAnnotations(s string) string { return annotationTextRE.ReplaceAllString(s, " ") }

// fieldNameType parses "private final Foo name", "name: Foo", "def name"
// or "Foo name" into a name and a type.
func fieldNameType(text string, l lang) (string, string) {
	text = stripAnnotations(text)
	if i := strings.IndexByte(text, '='); i >= 0 {
		text = text[:i]
	}
	text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), ";"))
	if i := strings.IndexByte(text, ':'); i >= 0 && (l == langTS || l == langKotlin || l == langPython) {
		name := strings.TrimSpace(modifierRE.ReplaceAllString(text[:i], " "))
		name = strings.TrimSuffix(strings.TrimSuffix(name, "?"), "!")
		if f := strings.Fields(name); len(f) > 0 {
			name = f[len(f)-1]
		}
		return identOnly(name), strings.TrimSpace(text[i+1:])
	}
	text = strings.TrimSpace(modifierRE.ReplaceAllString(text, " "))
	f := splitTypeTokens(text)
	switch len(f) {
	case 0:
		return "", ""
	case 1:
		return identOnly(f[0]), ""
	}
	return identOnly(f[len(f)-1]), f[len(f)-2]
}

func identOnly(s string) string {
	for i := 0; i < len(s); i++ {
		if !isIdent(s[i]) {
			return ""
		}
	}
	if s == "" || !isIdentStart(s[0]) {
		return ""
	}
	return s
}

// args parses an annotation's arguments: name = value pairs, with an
// unnamed first argument stored as "value".
func (s *source) args(a annotation) map[string]span {
	out := map[string]span{}
	if !a.hasArgs {
		return out
	}
	for i, sp := range s.splitTop(a.args.start, a.args.end, ',') {
		t := s.skel[sp.start:sp.end]
		if eq := strings.IndexByte(t, '='); eq > 0 && identOnly(strings.TrimSpace(t[:eq])) != "" &&
			(eq+1 >= len(t) || t[eq+1] != '=') {
			key := strings.TrimSpace(t[:eq])
			out[key] = trimSpan(s.code, span{sp.start + eq + 1, sp.end})
			continue
		}
		if i == 0 {
			out["value"] = sp
		}
	}
	return out
}

// values returns the elements of an array value ({a, b} or [a, b]), or
// the value itself.
func (s *source) values(sp span) []span {
	sp = trimSpan(s.code, sp)
	if sp.end <= sp.start {
		return nil
	}
	if c := s.skel[sp.start]; (c == '{' || c == '[') && s.matching(sp.start) == sp.end-1 {
		var out []span
		for _, e := range s.splitTop(sp.start+1, sp.end-1, ',') {
			if e.end > e.start {
				out = append(out, e)
			}
		}
		return out
	}
	return []span{sp}
}

// exprs parses every element of a value.
func (s *source) exprs(sp span) []Expr {
	var out []Expr
	for _, v := range s.values(sp) {
		out = append(out, parseExpr(s.text(v), s.lang))
	}
	return out
}

// class is a class-like declaration with a body.
type class struct {
	name  string
	kind  string // class, interface, enum, record, object, trait
	start int    // Offset of the declaration.
	body  span
}

// classes finds every class-like declaration with a body.
func (s *source) classes() []class {
	var out []class
	for _, m := range classDeclRE.FindAllStringSubmatchIndex(s.skel, -1) {
		kindStart := m[2]
		name := s.skel[m[4]:m[5]]
		// The body is the first brace after the declaration, outside the
		// header's parentheses (record components, constructors).
		depth := 0
		open := -1
		for i := m[5]; i < len(s.skel) && i < m[5]+2000; i++ {
			c := s.skel[i]
			if c == '(' || c == '<' {
				depth++
			} else if c == ')' || c == '>' {
				depth--
			} else if c == ';' && depth == 0 {
				break
			} else if c == '{' && depth <= 0 {
				open = i
				break
			}
		}
		if open < 0 {
			continue
		}
		close := s.matching(open)
		if close < 0 {
			continue
		}
		out = append(out, class{name: name, kind: s.skel[kindStart:m[3]], start: kindStart, body: span{open + 1, close}})
	}
	return out
}

// enclosing returns the innermost class whose body contains off.
func enclosing(classes []class, off int) (class, bool) {
	var best class
	found := false
	for _, c := range classes {
		if off >= c.body.start && off < c.body.end && (!found || c.body.start > best.body.start) {
			best, found = c, true
		}
	}
	return best, found
}

// param is a method parameter.
type param struct {
	name, typ string
	anns      []string
	ann       map[string]span // Annotation arguments' value, by annotation.
	sp        span
}

// params parses a method's parameters.
func (s *source) params(sp span) []param {
	if sp.start < 0 || sp.end <= sp.start {
		return nil
	}
	var out []param
	for _, p := range s.splitTop(sp.start, sp.end, ',') {
		if p.end <= p.start {
			continue
		}
		pr := param{sp: p, ann: map[string]span{}}
		// Annotations on the parameter.
		i := p.start
		for {
			i = s.skipSpace(i)
			a, ok := s.annotationAt(i)
			if !ok || i >= p.end {
				break
			}
			pr.anns = append(pr.anns, a.name)
			if v, ok := s.args(a)["value"]; ok {
				pr.ann[a.name] = v
			}
			i = a.end
		}
		pr.name, pr.typ = fieldNameType(s.code[i:p.end], s.lang)
		out = append(out, pr)
	}
	return out
}

// simpleType reduces a type to the class it names: List<Foo> and Foo[]
// keep Foo, ResponseEntity<Foo>, Mono<Foo>, Observable<Foo> and
// Message<Foo> unwrap, packages are dropped.
func simpleType(t string) string {
	t = strings.TrimSpace(t)
	t = strings.TrimSuffix(t, "?")
	t = strings.TrimSuffix(strings.TrimSuffix(t, "[]"), "...")
	for _, w := range []string{"ResponseEntity", "Mono", "Flux", "Optional", "Observable", "Promise", "Message", "List", "Set", "Collection", "Iterable", "Array", "CompletableFuture", "HttpEntity", "Page", "MutableList"} {
		if strings.HasPrefix(t, w+"<") && strings.HasSuffix(t, ">") {
			return simpleType(t[len(w)+1 : len(t)-1])
		}
	}
	if i := strings.IndexByte(t, '<'); i >= 0 {
		t = t[:i]
	}
	if i := strings.LastIndexByte(t, '.'); i >= 0 {
		t = t[i+1:]
	}
	if i := strings.IndexByte(t, '|'); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	return strings.TrimSpace(t)
}

var methodHeaderRE = regexp.MustCompile(`([A-Za-z_$][\w$]*)\s*(?:<[^<>]*>)?\s*\([^()]*(?:\([^()]*\)[^()]*)*\)\s*(?::\s*[^{};]+?)?\s*(?:throws\s+[\w.,\s]+)?$`)

var controlWords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true, "synchronized": true,
	"foreach": true, "when": true, "function": false,
}

// methodAt returns the name of the method or function whose body
// contains off, skipping blocks of control statements and lambdas.
func (s *source) methodAt(off int) string {
	depth := 0
	for i := min(off, len(s.skel)) - 1; i >= 0; i-- {
		switch s.skel[i] {
		case '}':
			depth++
		case '{':
			if depth > 0 {
				depth--
				continue
			}
			// An open block: what is it the body of?
			start := i - 1
			for start >= 0 && s.skel[start] != ';' && s.skel[start] != '{' && s.skel[start] != '}' {
				start--
			}
			header := strings.TrimSpace(s.skel[start+1 : i])
			if strings.HasSuffix(header, "->") || strings.HasSuffix(header, "=>") {
				continue
			}
			if m := classDeclRE.FindStringSubmatch(" " + header); m != nil {
				return ""
			}
			if m := methodHeaderRE.FindStringSubmatch(header); m != nil && !controlWords[m[1]] {
				return m[1]
			}
		}
	}
	return ""
}

// lineStart returns the offset of the first non-space character of a
// 1-based line.
func (s *source) lineStart(line int) int {
	off := 0
	if line > 1 && line-2 < len(s.nl) {
		off = s.nl[line-2] + 1
	}
	return s.skipSpace(off)
}

// nameHandlers sets the handler of facts that have none to the method
// they are in.
func (s *source) nameHandlers(r *Result) {
	for i := range r.Facts {
		f := &r.Facts[i]
		if f.Attrs["handler"] != "" {
			continue
		}
		m := s.methodAt(s.lineStart(f.Line) + 1)
		if m == "" {
			continue
		}
		if f.Attrs == nil {
			f.Attrs = map[string]string{}
		}
		if c := f.Attrs["class"]; c != "" {
			m = c + "." + m
		}
		f.Attrs["handler"] = m
	}
}

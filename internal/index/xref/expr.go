package xref

import (
	"strings"
)

// PartKind says what a part of an expression is.
type PartKind string

const (
	// Lit is literal text.
	Lit PartKind = "lit"
	// Ref refers to a constant, field or variable by name ("QUEUE",
	// "Config.QUEUE", "this.base", "environment.apiUrl").
	Ref PartKind = "ref"
	// Prop is a configuration property placeholder, ${key:default}.
	Prop PartKind = "prop"
	// Bean refers to a Spring bean by name, such as a queue declared by a
	// @Bean method; Want says which kind ("queue", "exchange").
	Bean PartKind = "bean"
	// Dyn is a value only known at runtime.
	Dyn PartKind = "dyn"
)

// Part is one piece of a concatenated expression.
type Part struct {
	K PartKind `json:"k"`
	S string   `json:"s"`
	// Def is a Prop's default, with HasDef telling an empty default from
	// none.
	Def    string `json:"d,omitempty"`
	HasDef bool   `json:"hd,omitempty"`
	Want   string `json:"w,omitempty"`
}

// Expr is a value as written in code: a concatenation of parts.
type Expr []Part

func lit(s string) Expr { return Expr{{K: Lit, S: s}} }

// Literal returns the expression's text when it is entirely literal.
func (e Expr) Literal() (string, bool) {
	var b strings.Builder
	for _, p := range e {
		if p.K != Lit {
			return "", false
		}
		b.WriteString(p.S)
	}
	return b.String(), true
}

// String renders the expression for humans: literals as they are,
// references in braces.
func (e Expr) String() string {
	var b strings.Builder
	for _, p := range e {
		switch p.K {
		case Lit:
			b.WriteString(p.S)
		case Prop:
			b.WriteString("${" + p.S + "}")
		default:
			b.WriteString("{" + p.S + "}")
		}
	}
	return b.String()
}

// parseExpr parses the expression text of a value: string literals,
// references, property placeholders and + concatenation. What it cannot
// follow becomes a Dyn part.
func parseExpr(text string, l lang) Expr {
	src := newSource(text, l)
	var out Expr
	i := 0
	for {
		i = src.skipSpace(i)
		if i >= len(text) {
			break
		}
		c := text[i]
		switch {
		case c == '"' || c == '\'' || c == '`':
			end := stringEnd(text, i, l)
			q := quoteLen(text, i, l)
			if end-q < i+q {
				end = i + 2*q
			}
			body := text[i+q : max(end-q, i+q)]
			if body == "" {
				out = append(out, Part{K: Lit})
			}
			out = append(out, stringParts(body, c, l)...)
			i = end
		case c == '(':
			end := src.matching(i)
			if end < 0 {
				return append(out, Part{K: Dyn, S: strings.TrimSpace(text[i:])})
			}
			out = append(out, parseExpr(text[i+1:end], l)...)
			i = end + 1
		case c >= '0' && c <= '9':
			j := i
			for j < len(text) && (isIdent(text[j]) || text[j] == '.') {
				j++
			}
			out = append(out, Part{K: Lit, S: text[i:j]})
			i = j
		case isIdentStart(c):
			p, next := parseRef(src, i)
			out = append(out, p)
			i = next
		default:
			return append(out, Part{K: Dyn, S: strings.TrimSpace(text[i:])})
		}
		i = src.skipSpace(i)
		if i >= len(text) {
			break
		}
		if text[i] != '+' {
			return append(out, Part{K: Dyn, S: strings.TrimSpace(text[i:])})
		}
		i++
	}
	return merge(out)
}

// parseRef reads a reference starting at i: a dotted name, possibly a
// call. Calls are runtime values, except bean lookups: queue() and
// exchange.getName().
func parseRef(src *source, i int) (Part, int) {
	text := src.code
	j := i
	for j < len(text) {
		for j < len(text) && isIdent(text[j]) {
			j++
		}
		k := j
		for k < len(text) && isSpace(text[k]) {
			k++
		}
		if k < len(text) && text[k] == '.' && k+1 < len(text) {
			m := k + 1
			for m < len(text) && isSpace(text[m]) {
				m++
			}
			if m < len(text) && isIdentStart(text[m]) {
				j = m
				continue
			}
		}
		break
	}
	name := strings.Join(strings.Fields(strings.ReplaceAll(text[i:j], " ", "")), "")
	switch name {
	case "true", "false", "null", "nil", "undefined", "None", "True", "False":
		return Part{K: Lit, S: name}, j
	}
	k := src.skipSpace(j)
	if name == "new" {
		end := k
		for end < len(text) && (isIdent(text[end]) || text[end] == '.' || text[end] == '<' || text[end] == '>') {
			end++
		}
		if p := strings.IndexByte(text[end:], '('); p >= 0 {
			if close := src.matching(end + p); close > 0 {
				return Part{K: Dyn, S: "new " + strings.TrimSpace(text[k:end])}, close + 1
			}
		}
		return Part{K: Dyn, S: strings.TrimSpace(text[i:])}, len(text)
	}
	if k < len(text) && text[k] == '(' {
		close := src.matching(k)
		if close < 0 {
			return Part{K: Dyn, S: strings.TrimSpace(text[i:])}, len(text)
		}
		args := strings.TrimSpace(text[k+1 : close])
		switch {
		case strings.HasSuffix(name, ".getName") && args == "":
			return Part{K: Bean, S: strings.TrimPrefix(strings.TrimSuffix(name, ".getName"), "this.")}, close + 1
		case !strings.Contains(name, ".") && args == "":
			return Part{K: Bean, S: name}, close + 1
		}
		return Part{K: Dyn, S: name + "(…)"}, close + 1
	}
	return Part{K: Ref, S: name}, j
}

// stringParts turns a string literal's body into parts: interpolations
// in template literals and Groovy/Kotlin double-quoted strings, Spring
// property placeholders in JVM strings, literal text otherwise.
func stringParts(body string, quote byte, l lang) Expr {
	interp := (quote == '`' && l == langTS) || (quote == '"' && l.interpolates())
	var out Expr
	var lit strings.Builder
	flush := func() {
		if lit.Len() == 0 {
			return
		}
		s := lit.String()
		lit.Reset()
		if l.jvm() {
			out = append(out, placeholders(s)...)
		} else {
			out = append(out, Part{K: Lit, S: s})
		}
	}
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case c == '\\' && i+1 < len(body):
			i++
			switch body[i] {
			case 'n':
				lit.WriteByte('\n')
			case 't':
				lit.WriteByte('\t')
			default:
				lit.WriteByte(body[i])
			}
		case interp && c == '$' && i+1 < len(body) && body[i+1] == '{':
			end := closingBrace(body, i+1)
			if end < 0 {
				lit.WriteString(body[i:])
				i = len(body)
				continue
			}
			flush()
			inner := parseExpr(body[i+2:end], l)
			if len(inner) == 0 {
				inner = Expr{{K: Dyn, S: body[i+2 : end]}}
			}
			out = append(out, inner...)
			i = end
		case interp && c == '$' && l != langTS && i+1 < len(body) && isIdentStart(body[i+1]):
			j := i + 1
			for j < len(body) && (isIdent(body[j]) || (body[j] == '.' && j+1 < len(body) && isIdentStart(body[j+1]))) {
				j++
			}
			flush()
			out = append(out, Part{K: Ref, S: body[i+1 : j]})
			i = j - 1
		default:
			lit.WriteByte(c)
		}
	}
	flush()
	return out
}

func closingBrace(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// placeholders splits Spring ${key:default} placeholders out of literal
// text. SpEL #{...} expressions are runtime values.
func placeholders(s string) Expr {
	var out Expr
	for {
		i := strings.Index(s, "${")
		j := strings.Index(s, "#{")
		if j >= 0 && (i < 0 || j < i) {
			end := closingBrace(s, j+1)
			if end < 0 {
				break
			}
			if j > 0 {
				out = append(out, Part{K: Lit, S: s[:j]})
			}
			out = append(out, Part{K: Dyn, S: s[j : end+1]})
			s = s[end+1:]
			continue
		}
		if i < 0 {
			break
		}
		end := closingBrace(s, i+1)
		if end < 0 {
			break
		}
		if i > 0 {
			out = append(out, Part{K: Lit, S: s[:i]})
		}
		inner := s[i+2 : end]
		p := Part{K: Prop, S: inner}
		if k := strings.IndexByte(inner, ':'); k >= 0 {
			p.S, p.Def, p.HasDef = inner[:k], inner[k+1:], true
		}
		out = append(out, p)
		s = s[end+1:]
	}
	if s != "" {
		out = append(out, Part{K: Lit, S: s})
	}
	return out
}

// merge joins adjacent literal parts.
func merge(e Expr) Expr {
	var out Expr
	for _, p := range e {
		if n := len(out); n > 0 && p.K == Lit && out[n-1].K == Lit {
			out[n-1].S += p.S
			continue
		}
		out = append(out, p)
	}
	return out
}

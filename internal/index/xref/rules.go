package xref

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// Rule is a user-defined extractor: a regular expression whose matches in
// files matching a glob become facts. Named groups give the values: key,
// or method and path for kind http, or exchange, key and queue for kind
// amqp.
type Rule struct {
	Name    string `json:"name,omitempty"`
	Kind    string `json:"kind"`
	Role    string `json:"role"`
	Files   string `json:"files,omitempty"`
	Pattern string `json:"pattern"`
	// Match says how keys are compared: exact (the default), path (URL
	// path templates) or topic (AMQP topic wildcards).
	Match string `json:"match,omitempty"`

	re *regexp.Regexp
}

// Compile checks and prepares a rule.
func (r *Rule) Compile() error {
	if r.Kind == "" || r.Role == "" || r.Pattern == "" {
		return fmt.Errorf("index rule %q: kind, role and pattern are required", r.Name)
	}
	re, err := regexp.Compile(r.Pattern)
	if err != nil {
		return fmt.Errorf("index rule %q: %w", r.Name, err)
	}
	if re.NumSubexp() == 0 {
		return fmt.Errorf("index rule %q: the pattern needs a named group, such as (?P<key>...)", r.Name)
	}
	if r.Files != "" && !doublestar.ValidatePattern(r.Files) {
		return fmt.Errorf("index rule %q: invalid files glob %q", r.Name, r.Files)
	}
	r.re = re
	return nil
}

func (r *Rule) apply(p string, content []byte) []Fact {
	if r.re == nil {
		return nil
	}
	if r.Files != "" {
		if ok, _ := doublestar.Match(r.Files, p); !ok {
			return nil
		}
	}
	text := string(content)
	var out []Fact
	names := r.re.SubexpNames()
	for _, m := range r.re.FindAllStringSubmatchIndex(text, -1) {
		parts := map[string]Expr{}
		for i, name := range names {
			if name == "" || m[2*i] < 0 {
				continue
			}
			v := text[m[2*i]:m[2*i+1]]
			parts[name] = lit(v)
		}
		if len(parts) == 0 {
			continue
		}
		if r.Kind == KindHTTP {
			if _, ok := parts["method"]; !ok {
				parts["method"] = lit("*")
			} else {
				parts["method"] = lit(strings.ToUpper(text[m[2*r.re.SubexpIndex("method")]:m[2*r.re.SubexpIndex("method")+1]]))
			}
			if _, ok := parts["prefix"]; !ok {
				parts["prefix"] = lit("")
			}
		}
		attrs := map[string]string{"rule": r.Name}
		if r.Match != "" {
			attrs["match"] = r.Match
		}
		out = append(out, Fact{Kind: r.Kind, Role: r.Role, Parts: parts, Attrs: attrs, Line: 1 + strings.Count(text[:m[0]], "\n")})
	}
	return out
}

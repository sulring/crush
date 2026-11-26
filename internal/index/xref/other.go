package xref

import (
	"bufio"
	"bytes"
	"fmt"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	pyRouteRE    = regexp.MustCompile(`(?m)^\s*@(\w+)\s*\.\s*(get|post|put|delete|patch|head|options|route|api_route)\s*\(`)
	pyRouterRE   = regexp.MustCompile(`(\w+)\s*=\s*(?:APIRouter|Blueprint)\s*\(`)
	pyMethodsRE  = regexp.MustCompile(`methods\s*=\s*\[([^\]]*)\]`)
	pyDefRE      = regexp.MustCompile(`(?m)^\s*(?:async\s+)?def\s+(\w+)`)
	goHandleRE   = regexp.MustCompile(`\b(\w+)\s*\.\s*(HandleFunc|Handle)\s*\(\s*"`)
	goRouteRE    = regexp.MustCompile(`\b(\w+)\s*\.\s*(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|Any|Get|Post|Put|Delete|Patch|Head|Options)\s*\(\s*"`)
	goGroupRE    = regexp.MustCompile(`(\w+)\s*:?=\s*(\w+)\s*\.\s*(?:Group|Route)\s*\(\s*"([^"]*)"`)
	goMethodPath = regexp.MustCompile(`^([A-Z]+)\s+(/.*)$`)
)

func extractPython(s *source, r *Result) {
	// Routers declared with a prefix: router = APIRouter(prefix="/x"),
	// bp = Blueprint("x", __name__, url_prefix="/x").
	prefixes := map[string]Expr{}
	for _, m := range pyRouterRE.FindAllStringSubmatchIndex(s.skel, -1) {
		name := s.skel[m[2]:m[3]]
		for _, a := range s.callArgs(m[1] - 1) {
			t := s.skel[a.start:a.end]
			if eq := strings.IndexByte(t, '='); eq > 0 {
				key := strings.TrimSpace(t[:eq])
				if key == "prefix" || key == "url_prefix" {
					prefixes[name] = parseExpr(strings.TrimSpace(s.code[a.start+eq+1:a.end]), s.lang)
				}
			}
		}
	}
	for _, m := range pyRouteRE.FindAllStringSubmatchIndex(s.skel, -1) {
		recv := s.skel[m[2]:m[3]]
		verb := s.skel[m[4]:m[5]]
		args := s.callArgs(m[1] - 1)
		if len(args) == 0 {
			continue
		}
		methods := []string{strings.ToUpper(verb)}
		if verb == "route" || verb == "api_route" {
			methods = []string{"GET"}
			for _, a := range args[1:] {
				if mm := pyMethodsRE.FindStringSubmatch(s.text(a)); mm != nil {
					methods = nil
					for _, x := range strings.Split(mm[1], ",") {
						if x = strings.Trim(strings.TrimSpace(x), `"'`); x != "" {
							methods = append(methods, strings.ToUpper(x))
						}
					}
				}
			}
		}
		prefix := prefixes[recv]
		if prefix == nil {
			prefix = lit("")
		}
		handler := ""
		if d := pyDefRE.FindStringSubmatch(s.code[m[1]:min(len(s.code), m[1]+2000)]); d != nil {
			handler = d[1]
		}
		for _, method := range methods {
			r.fact(KindHTTP, RoleServer, s.line(m[0]), map[string]Expr{"method": lit(method), "prefix": prefix, "path": parseExpr(s.text(args[0]), s.lang)},
				map[string]string{"framework": "python", "handler": handler})
		}
	}
}

func extractGo(s *source, r *Result) {
	// Route groups: api := r.Group("/api").
	prefixes := map[string]string{}
	for _, m := range goGroupRE.FindAllStringSubmatchIndex(s.code, -1) {
		name, parent, p := s.code[m[2]:m[3]], s.code[m[4]:m[5]], s.code[m[6]:m[7]]
		prefixes[name] = prefixes[parent] + p
	}
	route := func(off int, recv, method, p string, args []span) {
		handler := ""
		if len(args) > 1 {
			handler = strings.TrimSpace(s.text(args[len(args)-1]))
			if identOnly(strings.ReplaceAll(handler, ".", "")) == "" {
				handler = ""
			}
		}
		r.fact(KindHTTP, RoleServer, s.line(off), map[string]Expr{"method": lit(method), "prefix": lit(prefixes[recv]), "path": lit(p)},
			map[string]string{"framework": "go", "handler": handler})
	}
	for _, m := range goHandleRE.FindAllStringSubmatchIndex(s.skel, -1) {
		open := strings.IndexByte(s.skel[m[0]:m[1]], '(') + m[0]
		args := s.callArgs(open)
		if len(args) == 0 {
			continue
		}
		p, ok := parseExpr(s.text(args[0]), s.lang).Literal()
		if !ok {
			continue
		}
		method := "*"
		if mm := goMethodPath.FindStringSubmatch(p); mm != nil {
			method, p = mm[1], mm[2]
		}
		if !strings.HasPrefix(p, "/") {
			continue
		}
		route(m[0], s.skel[m[2]:m[3]], method, p, args)
	}
	for _, m := range goRouteRE.FindAllStringSubmatchIndex(s.skel, -1) {
		open := strings.IndexByte(s.skel[m[0]:m[1]], '(') + m[0]
		args := s.callArgs(open)
		if len(args) == 0 {
			continue
		}
		p, ok := parseExpr(s.text(args[0]), s.lang).Literal()
		if !ok || !strings.HasPrefix(p, "/") {
			continue
		}
		method := strings.ToUpper(s.skel[m[4]:m[5]])
		if method == "ANY" {
			method = "*"
		}
		route(m[0], s.skel[m[2]:m[3]], method, p, args)
	}
}

// isPropertiesFile reports whether a file holds Spring Boot properties.
func isPropertiesFile(p string) bool {
	base := strings.ToLower(path.Base(p))
	ext := path.Ext(base)
	if ext != ".yml" && ext != ".yaml" && ext != ".properties" {
		return false
	}
	return strings.HasPrefix(base, "application") || strings.HasPrefix(base, "bootstrap")
}

// profileOf returns the Spring profile in a file name: application-dev.yml
// gives "dev".
func profileOf(p string) string {
	base := path.Base(p)
	base = strings.TrimSuffix(base, path.Ext(base))
	if i := strings.IndexByte(base, '-'); i >= 0 {
		return base[i+1:]
	}
	return ""
}

// extractProps flattens a properties or YAML file into property defs.
func extractProps(p string, content []byte) []Def {
	profile := profileOf(p)
	var out []Def
	add := func(key, value string, line int) {
		out = append(out, Def{Kind: DefProp, Name: key, Value: placeholders(value), Profile: profile, Line: line})
	}
	if strings.HasSuffix(strings.ToLower(p), ".properties") {
		sc := bufio.NewScanner(bytes.NewReader(content))
		line := 0
		var pending strings.Builder
		start := 0
		for sc.Scan() {
			line++
			t := strings.TrimSpace(sc.Text())
			if pending.Len() == 0 {
				if t == "" || t[0] == '#' || t[0] == '!' {
					continue
				}
				start = line
			}
			if strings.HasSuffix(t, "\\") {
				pending.WriteString(strings.TrimSuffix(t, "\\"))
				continue
			}
			pending.WriteString(t)
			kv := pending.String()
			pending.Reset()
			i := strings.IndexAny(kv, "=:")
			if i < 0 {
				continue
			}
			add(strings.TrimSpace(kv[:i]), strings.TrimSpace(kv[i+1:]), start)
		}
		return out
	}
	// YAML, possibly several documents; a document activated by a
	// profile (spring.config.activate.on-profile) gets that profile.
	dec := yaml.NewDecoder(bytes.NewReader(content))
	for {
		var doc yaml.Node
		if err := dec.Decode(&doc); err != nil {
			break
		}
		var defs []Def
		docProfile := profile
		var walk func(n *yaml.Node, prefix string)
		walk = func(n *yaml.Node, prefix string) {
			switch n.Kind {
			case yaml.DocumentNode:
				for _, c := range n.Content {
					walk(c, prefix)
				}
			case yaml.MappingNode:
				for i := 0; i+1 < len(n.Content); i += 2 {
					k := n.Content[i].Value
					if prefix != "" {
						k = prefix + "." + k
					}
					walk(n.Content[i+1], k)
				}
			case yaml.SequenceNode:
				for i, c := range n.Content {
					walk(c, fmt.Sprintf("%s[%d]", prefix, i))
				}
			case yaml.ScalarNode:
				if prefix == "spring.config.activate.on-profile" || prefix == "spring.profiles" {
					docProfile = n.Value
				}
				defs = append(defs, Def{Kind: DefProp, Name: prefix, Value: placeholders(n.Value), Line: n.Line})
			}
		}
		walk(&doc, "")
		for i := range defs {
			defs[i].Profile = docProfile
		}
		out = append(out, defs...)
	}
	return out
}

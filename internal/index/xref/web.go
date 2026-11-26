package xref

import (
	"path"
	"regexp"
	"strings"
)

var (
	httpClientCallRE = regexp.MustCompile(`\.\s*(get|post|put|delete|patch|head|options|request|jsonp)\s*(<[^()]*>)?\s*\(`)
	fetchRE          = regexp.MustCompile(`(?:^|[^.\w])fetch\s*\(`)
	axiosCallRE      = regexp.MustCompile(`\.\s*(get|post|put|delete|patch|head|options)\s*(<[^()]*>)?\s*\(`)
	axiosCreateRE    = regexp.MustCompile(`(\w+)\s*=\s*axios\s*\.\s*create\s*\(`)
	fetchMethodRE    = regexp.MustCompile(`method\s*:\s*['"](\w+)['"]`)
	expressRouteRE   = regexp.MustCompile(`\b(\w+)\s*\.\s*(get|post|put|delete|patch|all|head|options)\s*\(\s*['"` + "`" + `]`)
	objectConstRE    = regexp.MustCompile(`\b(?:const|let|var)\s+(\w+)\s*(?::\s*[\w.<>\[\]]+)?\s*=\s*\{`)
	typeAliasRE      = regexp.MustCompile(`\btype\s+([A-Z]\w*)\s*(?:<[^=]*>)?\s*=\s*\{`)
	nestMethods      = map[string]string{"Get": "GET", "Post": "POST", "Put": "PUT", "Delete": "DELETE", "Patch": "PATCH", "All": "*", "Head": "HEAD", "Options": "OPTIONS"}
)

func extractTS(p string, s *source, opts Options, r *Result) {
	classes := s.classes()
	if opts.enabled("angular") {
		s.angularCalls(classes, r)
		s.fetchCalls(classes, r)
		s.axiosCalls(classes, r)
	}
	if opts.enabled("express") && mentions(s.code, "express") {
		s.expressRoutes(r)
	}
	if opts.enabled("nest") && mentions(s.code, "@nestjs") {
		s.nestRoutes(classes, r)
	}
	s.assignments(classes, r)
	s.objectConsts(p, r)
	s.tsTypes(classes, r)
}

func (s *source) angularCalls(classes []class, r *Result) {
	if !mentions(s.code, "HttpClient", "http") {
		return
	}
	for _, m := range httpClientCallRE.FindAllStringSubmatchIndex(s.skel, -1) {
		recv, _ := s.identBefore(m[0])
		if !strings.Contains(strings.ToLower(recv), "http") {
			continue
		}
		args := s.callArgs(m[1] - 1)
		if len(args) == 0 {
			continue
		}
		method := strings.ToUpper(s.skel[m[2]:m[3]])
		url := args[0]
		if method == "REQUEST" {
			if len(args) < 2 {
				continue
			}
			e := parseExpr(s.text(args[0]), s.lang)
			if l, ok := e.Literal(); ok {
				method = strings.ToUpper(l)
			} else {
				method = "*"
			}
			url = args[1]
		}
		if method == "JSONP" {
			method = "GET"
		}
		response := ""
		if m[4] >= 0 {
			response = simpleType(strings.TrimSpace(s.code[m[4]+1 : m[5]-1]))
		}
		cls, _ := enclosing(classes, m[0])
		r.fact(KindHTTP, RoleClient, s.line(m[0]), map[string]Expr{"method": lit(method), "path": parseExpr(s.text(url), s.lang)},
			map[string]string{"class": cls.name, "framework": "angular", "response": response, "request": s.argType(args, 1, method)})
	}
}

// argType guesses the type of a request body argument.
func (s *source) argType(args []span, i int, method string) string {
	if method == "GET" || method == "DELETE" || i >= len(args) {
		return ""
	}
	return s.exprType(args[i], args[i].start)
}

func (s *source) fetchCalls(classes []class, r *Result) {
	for _, loc := range fetchRE.FindAllStringIndex(s.skel, -1) {
		args := s.callArgs(loc[1] - 1)
		if len(args) == 0 {
			continue
		}
		method := "GET"
		if len(args) > 1 {
			if m := fetchMethodRE.FindStringSubmatch(s.text(args[1])); m != nil {
				method = strings.ToUpper(m[1])
			}
		}
		cls, _ := enclosing(classes, loc[0])
		r.fact(KindHTTP, RoleClient, s.line(loc[1]), map[string]Expr{"method": lit(method), "path": parseExpr(s.text(args[0]), s.lang)},
			map[string]string{"class": cls.name, "framework": "fetch"})
	}
}

func (s *source) axiosCalls(classes []class, r *Result) {
	if !mentions(s.code, "axios") {
		return
	}
	// Instances made with axios.create({ baseURL }) prefix their calls.
	bases := map[string]Expr{"axios": nil}
	for _, m := range axiosCreateRE.FindAllStringSubmatchIndex(s.skel, -1) {
		name := s.skel[m[2]:m[3]]
		var base Expr
		if args := s.callArgs(m[1] - 1); len(args) > 0 {
			obj := s.objectEntries(args[0], "")
			base = obj["baseURL"]
		}
		bases[name] = base
	}
	for _, m := range axiosCallRE.FindAllStringSubmatchIndex(s.skel, -1) {
		recv, _ := s.identBefore(m[0])
		base, ok := bases[recv]
		if !ok {
			continue
		}
		args := s.callArgs(m[1] - 1)
		if len(args) == 0 {
			continue
		}
		url := parseExpr(s.text(args[0]), s.lang)
		if base != nil {
			url = append(append(Expr{}, base...), url...)
		}
		cls, _ := enclosing(classes, m[0])
		r.fact(KindHTTP, RoleClient, s.line(m[0]), map[string]Expr{"method": lit(strings.ToUpper(s.skel[m[2]:m[3]])), "path": merge(url)},
			map[string]string{"class": cls.name, "framework": "axios"})
	}
}

func (s *source) expressRoutes(r *Result) {
	for _, m := range expressRouteRE.FindAllStringSubmatchIndex(s.skel, -1) {
		recv := strings.ToLower(s.skel[m[2]:m[3]])
		if recv != "app" && recv != "server" && recv != "api" && !strings.HasSuffix(recv, "router") && !strings.HasSuffix(recv, "app") {
			continue
		}
		open := strings.IndexByte(s.skel[m[0]:m[1]], '(') + m[0]
		args := s.callArgs(open)
		if len(args) == 0 {
			continue
		}
		method := strings.ToUpper(s.skel[m[4]:m[5]])
		if method == "ALL" {
			method = "*"
		}
		r.fact(KindHTTP, RoleServer, s.line(m[0]), map[string]Expr{"method": lit(method), "prefix": lit(""), "path": parseExpr(s.text(args[0]), s.lang)},
			map[string]string{"framework": "express", "handler": s.handlerName(args)})
	}
}

// handlerName names an Express handler passed by name.
func (s *source) handlerName(args []span) string {
	if len(args) < 2 {
		return ""
	}
	t := strings.TrimSpace(s.text(args[len(args)-1]))
	if identOnly(strings.ReplaceAll(t, ".", "")) != "" {
		return t
	}
	return ""
}

func (s *source) nestRoutes(classes []class, r *Result) {
	prefixes := map[int][]Expr{}
	groups := s.groups()
	for _, g := range groups {
		if g.decl.kind != declClass || g.decl.body.start < 0 {
			continue
		}
		if a, ok := g.find("Controller"); ok {
			ps := []Expr{lit("")}
			if v, ok := s.args(a)["value"]; ok {
				if s.skel[v.start] == '{' {
					if e, ok := s.objectEntries(v, "")["path"]; ok {
						ps = []Expr{e}
					}
				} else {
					ps = s.exprs(v)
				}
			}
			prefixes[g.decl.body.start] = ps
		}
	}
	for _, g := range groups {
		if g.decl.kind != declMethod {
			continue
		}
		cls, ok := enclosing(classes, g.decl.start)
		if !ok {
			continue
		}
		ps, ok := prefixes[cls.body.start]
		if !ok {
			continue
		}
		for _, a := range g.anns {
			method, ok := nestMethods[a.name]
			if !ok {
				continue
			}
			paths := []Expr{lit("")}
			if v, ok := s.args(a)["value"]; ok {
				paths = s.exprs(v)
			}
			for _, prefix := range ps {
				for _, p := range paths {
					r.fact(KindHTTP, RoleServer, s.line(g.decl.start), map[string]Expr{"method": lit(method), "prefix": prefix, "path": p},
						map[string]string{"framework": "nest", "handler": cls.name + "." + g.decl.name, "class": cls.name})
				}
			}
		}
	}
}

// objectEntries returns the entries of an object literal at sp, nested
// objects flattened to dotted keys.
func (s *source) objectEntries(sp span, prefix string) map[string]Expr {
	out := map[string]Expr{}
	sp = trimSpan(s.code, sp)
	if sp.end <= sp.start || s.skel[sp.start] != '{' {
		return out
	}
	close := s.matching(sp.start)
	if close < 0 {
		return out
	}
	for _, e := range s.splitTop(sp.start+1, close, ',') {
		t := s.skel[e.start:e.end]
		colon := strings.IndexByte(t, ':')
		if colon <= 0 {
			continue
		}
		key := strings.Trim(strings.TrimSpace(s.code[e.start:e.start+colon]), `"'`)
		if identOnly(key) == "" {
			continue
		}
		val := trimSpan(s.code, span{e.start + colon + 1, e.end})
		if val.end > val.start && s.skel[val.start] == '{' {
			for k, v := range s.objectEntries(val, prefix+key+".") {
				out[k] = v
			}
			continue
		}
		out[prefix+key] = parseExpr(s.text(val), s.lang)
	}
	return out
}

// objectConsts records object literal constants such as Angular's
// environment files, as dotted names: environment.apiUrl.
func (s *source) objectConsts(p string, r *Result) {
	profile := ""
	base := path.Base(p)
	if parts := strings.Split(base, "."); len(parts) > 2 {
		profile = strings.Join(parts[1:len(parts)-1], ".")
	}
	for _, m := range objectConstRE.FindAllStringSubmatchIndex(s.skel, -1) {
		name := s.skel[m[2]:m[3]]
		open := m[1] - 1
		close := s.matching(open)
		if close < 0 {
			continue
		}
		for k, v := range s.objectEntries(span{open, close + 1}, "") {
			if usefulValue(v) {
				r.Defs = append(r.Defs, Def{Kind: DefConst, Name: name + "." + k, Value: v, Profile: profile, Line: s.line(m[0])})
			}
		}
	}
}

// tsTypes records interfaces, classes and object type aliases with their
// fields.
func (s *source) tsTypes(classes []class, r *Result) {
	for _, c := range classes {
		if c.kind == "enum" {
			continue
		}
		if fields := s.memberFields(c.body); len(fields) > 0 {
			r.Defs = append(r.Defs, Def{Kind: DefType, Name: c.name, Fields: fields, Line: s.line(c.start)})
		}
	}
	for _, m := range typeAliasRE.FindAllStringSubmatchIndex(s.skel, -1) {
		open := m[1] - 1
		close := s.matching(open)
		if close < 0 {
			continue
		}
		if fields := s.memberFields(span{open + 1, close}); len(fields) > 0 {
			r.Defs = append(r.Defs, Def{Kind: DefType, Name: s.skel[m[2]:m[3]], Fields: fields, Line: s.line(m[0])})
		}
	}
}

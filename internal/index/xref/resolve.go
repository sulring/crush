package xref

import (
	"sort"
	"strings"
)

// File is one file's extraction result, as the project holds it.
type File struct {
	Path string
	// Module is the directory of the build file (pom.xml, package.json,
	// …) the file belongs to, relative to the project root.
	Module string
	Facts  []Fact
	Defs   []Def
}

type defAt struct {
	Def
	path, module string
}

// resolver resolves expressions against every definition in the
// project, preferring the referring file's class, then its module.
type resolver struct {
	byKey map[string][]defAt
}

func newResolver(files []File) *resolver {
	r := &resolver{byKey: map[string][]defAt{}}
	for _, f := range files {
		for _, d := range f.Defs {
			at := defAt{Def: d, path: f.Path, module: f.Module}
			switch d.Kind {
			case DefConst:
				if d.Class != "" {
					r.add("const:"+d.Class+"."+d.Name, at)
				}
				r.add("const:"+d.Name, at)
			default:
				r.add(d.Kind+":"+d.Name, at)
			}
		}
	}
	for _, defs := range r.byKey {
		sort.SliceStable(defs, func(i, j int) bool { return defs[i].path < defs[j].path })
	}
	return r
}

func (r *resolver) add(key string, d defAt) { r.byKey[key] = append(r.byKey[key], d) }

// rpart is a resolved part: known text, or an unknown value with a label.
type rpart struct {
	text  string
	known bool
}

type resolved []rpart

func (v resolved) known() bool {
	for _, p := range v {
		if !p.known {
			return false
		}
	}
	return true
}

func (v resolved) text() string {
	var b strings.Builder
	for _, p := range v {
		if p.known {
			b.WriteString(p.text)
		} else {
			b.WriteString("{" + p.text + "}")
		}
	}
	return b.String()
}

// scope is where an expression appears.
type scope struct {
	module, class string
}

const maxDepth = 12

func (r *resolver) resolve(e Expr, sc scope) resolved {
	return r.resolveDepth(e, sc, 0)
}

func (r *resolver) resolveDepth(e Expr, sc scope, depth int) resolved {
	var out resolved
	for _, p := range e {
		out = append(out, r.part(p, sc, depth)...)
	}
	// Join adjacent known parts.
	var merged resolved
	for _, p := range out {
		if n := len(merged); n > 0 && p.known && merged[n-1].known {
			merged[n-1].text += p.text
			continue
		}
		merged = append(merged, p)
	}
	return merged
}

func unknown(label string) resolved { return resolved{{text: label}} }

func (r *resolver) part(p Part, sc scope, depth int) resolved {
	if depth > maxDepth {
		return unknown(p.S)
	}
	switch p.K {
	case Lit:
		return resolved{{text: p.S, known: true}}
	case Prop:
		if d, ok := r.lookupProp(p.S, sc); ok {
			return r.resolveDepth(d.Value, scope{module: d.module, class: d.Class}, depth+1)
		}
		if p.HasDef {
			return r.resolveDepth(placeholders(p.Def), sc, depth+1)
		}
		return unknown("${" + p.S + "}")
	case Ref:
		if d, ok := r.lookupConst(p.S, sc, depth); ok {
			return r.resolveDepth(d.Value, scope{module: d.module, class: d.Class}, depth+1)
		}
		return unknown(p.S)
	case Bean:
		if d, ok := r.lookupBean(p.S, p.Want, sc); ok {
			return r.resolveDepth(d.Value, scope{module: d.module, class: d.Class}, depth+1)
		}
		return unknown(p.S)
	}
	return unknown(p.S)
}

// pick chooses among candidate definitions: those in the module first,
// without a profile first; several left must agree.
func (r *resolver) pick(cands []defAt, module string, depth int) (defAt, bool) {
	if len(cands) == 0 {
		return defAt{}, false
	}
	var local []defAt
	for _, c := range cands {
		if c.module == module {
			local = append(local, c)
		}
	}
	if len(local) == 0 {
		local = cands
	}
	var base []defAt
	for _, c := range local {
		if c.Profile == "" {
			base = append(base, c)
		}
	}
	if len(base) > 0 {
		local = base
	}
	if len(local) == 1 {
		return local[0], true
	}
	// Several definitions: accept them when they agree.
	first := r.resolveDepth(local[0].Value, scope{module: local[0].module, class: local[0].Class}, depth+1).text()
	for _, c := range local[1:] {
		if r.resolveDepth(c.Value, scope{module: c.module, class: c.Class}, depth+1).text() != first {
			return defAt{}, false
		}
	}
	return local[0], true
}

func (r *resolver) lookupProp(key string, sc scope) (defAt, bool) {
	cands := r.byKey["prop:"+key]
	var local []defAt
	for _, c := range cands {
		if c.module == sc.module {
			local = append(local, c)
		}
	}
	// Properties belong to an application; another module's value would
	// be a guess unless it is the only one.
	if len(local) == 0 {
		if len(cands) == 1 {
			return cands[0], true
		}
		return defAt{}, false
	}
	return r.pick(local, sc.module, 0)
}

func (r *resolver) lookupConst(name string, sc scope, depth int) (defAt, bool) {
	name = strings.TrimPrefix(name, "this.")
	var keys []string
	if sc.class != "" {
		keys = append(keys, sc.class+"."+name)
	}
	keys = append(keys, name)
	// com.example.Routes.BASE → Routes.BASE.
	if parts := strings.Split(name, "."); len(parts) > 2 {
		keys = append(keys, strings.Join(parts[len(parts)-2:], "."))
	}
	for _, k := range keys {
		if d, ok := r.pick(r.byKey["const:"+k], sc.module, depth); ok {
			return d, true
		}
	}
	return defAt{}, false
}

func (r *resolver) lookupBean(name, want string, sc scope) (defAt, bool) {
	if d, ok := r.pick(r.byKey["bean:"+name], sc.module, 0); ok {
		return d, true
	}
	if want == "" {
		return defAt{}, false
	}
	// A parameter named differently from the bean: Spring injects the
	// module's only bean of that type.
	var only []defAt
	for key, defs := range r.byKey {
		if !strings.HasPrefix(key, "bean:") {
			continue
		}
		for _, d := range defs {
			if d.module == sc.module && d.Attrs["type"] == want {
				only = append(only, d)
			}
		}
	}
	if len(only) == 1 {
		return only[0], true
	}
	return defAt{}, false
}

// typeDef finds a type by name, preferring the given module.
func (r *resolver) typeDef(name, module string) (defAt, bool) {
	if name == "" {
		return defAt{}, false
	}
	cands := r.byKey["type:"+name]
	for _, c := range cands {
		if c.module == module {
			return c, true
		}
	}
	if len(cands) == 1 {
		return cands[0], true
	}
	return defAt{}, false
}

// exchangeTypes maps exchange names declared as beans to their types.
func (r *resolver) exchangeTypes() map[string]string {
	out := map[string]string{}
	for key, defs := range r.byKey {
		if !strings.HasPrefix(key, "bean:") {
			continue
		}
		for _, d := range defs {
			if d.Attrs["type"] != "exchange" || d.Attrs["exchange_type"] == "" {
				continue
			}
			v := r.resolve(d.Value, scope{module: d.module, class: d.Class})
			if v.known() {
				out[v.text()] = d.Attrs["exchange_type"]
			}
		}
	}
	return out
}

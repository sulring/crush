package xref

import (
	"fmt"
	"sort"
	"strings"
)

// typeGroups maps type names to what they become in JSON, so a Java Long
// and a TypeScript number compare equal.
var typeGroups = map[string]string{}

func init() {
	for group, names := range map[string]string{
		"number":  "byte short int integer long float double bigdecimal biginteger number atomicinteger atomiclong uint int32 int64 float32 float64",
		"string":  "string char character uuid localdate localdatetime localtime instant zoneddatetime offsetdatetime date duration uri url",
		"boolean": "boolean bool",
	} {
		for _, n := range strings.Fields(names) {
			typeGroups[n] = group
		}
	}
}

// jsonType returns the JSON kind of a type, or "" for types this cannot
// tell (custom classes, collections).
func jsonType(t string) string {
	return typeGroups[strings.ToLower(simpleType(t))]
}

type typeRef struct {
	name, module, side string
}

// drift compares the payload, request and response types on each side
// of a flow, when each side has its own copy of the type.
func drift(r *resolver, f Flow) []string {
	var producers, consumers []Member
	for _, m := range f.Members {
		switch m.Role {
		case RolePublish, RoleProvider, RoleClient:
			producers = append(producers, m)
		case RoleConsume, RoleConsumer, RoleServer:
			consumers = append(consumers, m)
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range producers {
		for _, c := range consumers {
			pairs := [][2]string{{p.Payload, c.Payload}}
			if f.Kind == KindHTTP {
				pairs = [][2]string{{p.Request, c.Request}, {p.Response, c.Response}}
			}
			for _, pair := range pairs {
				if pair[0] == "" || pair[1] == "" {
					continue
				}
				a, okA := r.typeDef(pair[0], p.Module)
				b, okB := r.typeDef(pair[1], c.Module)
				if !okA || !okB || (a.path == b.path && a.Name == b.Name) {
					continue
				}
				key := a.path + "#" + a.Name + "|" + b.path + "#" + b.Name
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, compareFields(a, b)...)
			}
		}
	}
	return out
}

func compareFields(a, b defAt) []string {
	fa, fb := fieldMap(a.Fields), fieldMap(b.Fields)
	where := func(d defAt) string { return fmt.Sprintf("%s (%s:%d)", d.Name, d.path, d.Line) }
	var onlyA, onlyB, mismatched []string
	for n, t := range fa {
		tb, ok := fb[n]
		if !ok {
			onlyA = append(onlyA, n)
			continue
		}
		ja, jb := jsonType(t), jsonType(tb)
		if ja != "" && jb != "" && ja != jb {
			mismatched = append(mismatched, fmt.Sprintf("%s is %s here, %s there", n, t, tb))
		}
	}
	for n := range fb {
		if _, ok := fa[n]; !ok {
			onlyB = append(onlyB, n)
		}
	}
	sort.Strings(onlyA)
	sort.Strings(onlyB)
	sort.Strings(mismatched)
	var out []string
	if len(onlyA) > 0 {
		out = append(out, fmt.Sprintf("payload drift: %s has %s, missing from %s", where(a), strings.Join(onlyA, ", "), where(b)))
	}
	if len(onlyB) > 0 {
		out = append(out, fmt.Sprintf("payload drift: %s has %s, missing from %s", where(b), strings.Join(onlyB, ", "), where(a)))
	}
	if len(mismatched) > 0 {
		out = append(out, fmt.Sprintf("payload drift: %s vs %s: %s", where(a), where(b), strings.Join(mismatched, "; ")))
	}
	return out
}

func fieldMap(fields []Field) map[string]string {
	out := make(map[string]string, len(fields))
	for _, f := range fields {
		out[f.Name] = f.Type
	}
	return out
}

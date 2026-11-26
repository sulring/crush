package xref

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Member is one end of a flow, located in the code.
type Member struct {
	Role     string `json:"role"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Module   string `json:"module,omitempty"`
	Symbol   string `json:"symbol,omitempty"`
	Handler  string `json:"handler,omitempty"`
	Payload  string `json:"payload,omitempty"`
	Request  string `json:"request,omitempty"`
	Response string `json:"response,omitempty"`
	// Detail says what this member connects through, e.g. the exchange
	// and routing key of a publisher, or the URL a client calls.
	Detail string `json:"detail,omitempty"`
	// Approx explains why the member's values are partly unknown.
	Approx string `json:"approx,omitempty"`
}

// Flow is a connection between services: an endpoint with its callers,
// a queue with its publishers and listeners, a topic with its producers
// and consumers.
type Flow struct {
	Kind    string   `json:"kind"`
	Title   string   `json:"title"`
	Members []Member `json:"members"`
	// Issues lists problems: unmatched calls, payload drift.
	Issues []string `json:"issues,omitempty"`
	// Unmatched marks a flow with no counterpart: a call to no known
	// endpoint, a publisher reaching no queue.
	Unmatched bool `json:"unmatched,omitempty"`
	// Unused marks a server endpoint or a queue nothing in the project
	// calls or feeds; often fine (external clients), so only reported on
	// request.
	Unused bool `json:"unused,omitempty"`
}

// Graph holds every flow of a project.
type Graph struct {
	Flows []Flow
	// Facts counts facts by kind.
	Facts       map[string]int
	Approximate int
}

type located struct {
	Fact
	path, module string
}

func (l located) member(r *resolver) Member {
	return Member{
		Role: l.Role, Path: l.path, Line: l.Line, Module: l.module, Symbol: l.Symbol,
		Handler: l.Attrs["handler"], Payload: l.Attrs["payload"], Request: l.Attrs["request"], Response: l.Attrs["response"],
	}
}

func (l located) scope() scope { return scope{module: l.module, class: l.Attrs["class"]} }

// Build resolves and matches every fact of a project.
func Build(files []File) *Graph {
	r := newResolver(files)
	g := &Graph{Facts: map[string]int{}}
	var facts []located
	for _, f := range files {
		for _, fact := range f.Facts {
			facts = append(facts, located{Fact: fact, path: f.Path, module: f.Module})
			g.Facts[fact.Kind]++
		}
	}
	sort.SliceStable(facts, func(i, j int) bool {
		if facts[i].path != facts[j].path {
			return facts[i].path < facts[j].path
		}
		return facts[i].Line < facts[j].Line
	})
	var http, amqp, other []located
	for _, f := range facts {
		switch f.Kind {
		case KindHTTP:
			http = append(http, f)
		case KindAMQP:
			amqp = append(amqp, f)
		default:
			other = append(other, f)
		}
	}
	g.Flows = append(g.Flows, matchHTTP(r, http, &g.Approximate)...)
	g.Flows = append(g.Flows, matchAMQP(r, amqp, &g.Approximate)...)
	g.Flows = append(g.Flows, matchKeys(r, other, &g.Approximate)...)
	for i := range g.Flows {
		g.Flows[i].Issues = append(g.Flows[i].Issues, drift(r, g.Flows[i])...)
	}
	return g
}

// --- HTTP ---

type segment struct {
	text  string
	param bool // A path variable or unknown value: matches any one segment.
	rest  bool // ** : matches any remaining segments.
}

type route struct {
	method      string
	segs        []segment
	unknownBase bool
	label       string // The path as shown.
}

var (
	schemeHostRE = regexp.MustCompile(`^[a-zA-Z][\w+.-]*://[^/]*`)
	paramSegRE   = regexp.MustCompile(`^(\{[^}]*\}|:\w+\??|<[^>]*>|\*)$`)
)

const unknownMark = "\x00"

// parseRoute normalizes a resolved URL or path.
func parseRoute(method string, v resolved) route {
	var b strings.Builder
	for _, p := range v {
		if p.known {
			b.WriteString(p.text)
		} else {
			b.WriteString(unknownMark)
		}
	}
	s := b.String()
	rt := route{method: strings.ToUpper(method)}
	if strings.HasPrefix(s, unknownMark) {
		rt.unknownBase = true
		s = strings.TrimLeft(s, unknownMark)
		// What follows the unknown base up to the first slash belongs to
		// it ("${host}:8080/x").
		if i := strings.IndexByte(s, '/'); i > 0 {
			s = s[i:]
		}
	}
	if m := schemeHostRE.FindString(s); m != "" {
		s = s[len(m):]
		rt.unknownBase = false
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	var shown []string
	for _, seg := range strings.Split(s, "/") {
		if seg == "" {
			continue
		}
		switch {
		case seg == "**":
			rt.segs = append(rt.segs, segment{text: "**", rest: true})
			shown = append(shown, "**")
		case strings.Contains(seg, unknownMark) || paramSegRE.MatchString(seg):
			rt.segs = append(rt.segs, segment{text: "{}", param: true})
			shown = append(shown, "{}")
		default:
			rt.segs = append(rt.segs, segment{text: seg})
			shown = append(shown, seg)
		}
	}
	rt.label = "/" + strings.Join(shown, "/")
	if rt.unknownBase {
		rt.label = "{base}" + rt.label
	}
	return rt
}

func (rt route) literals() int {
	n := 0
	for _, s := range rt.segs {
		if !s.param && !s.rest {
			n++
		}
	}
	return n
}

func methodsMatch(a, b string) bool { return a == "*" || b == "*" || a == "" || b == "" || a == b }

// routeScore returns how well a client route matches a server route: the
// number of literal segments that agree, or -1 when they do not match.
func routeScore(client, server route) int {
	if !methodsMatch(client.method, server.method) {
		return -1
	}
	ss, cs := server.segs, client.segs
	if client.unknownBase {
		// Only the end of the path is known: it must match the end of
		// the server's, and say something specific.
		if client.literals() == 0 || len(ss) < len(cs) {
			return -1
		}
		ss = ss[len(ss)-len(cs):]
	}
	score := 0
	for i, c := range cs {
		if i >= len(ss) {
			return -1
		}
		s := ss[i]
		if s.rest {
			return score
		}
		switch {
		case s.param || c.param:
		case s.text == c.text:
			score++
		default:
			return -1
		}
	}
	switch {
	case len(ss) == len(cs):
		return score
	case len(ss) == len(cs)+1 && ss[len(cs)].rest:
		return score
	}
	return -1
}

var contextPathProps = []string{"server.servlet.context-path", "server.context-path", "spring.webflux.base-path", "spring.jersey.application-path"}

func matchHTTP(r *resolver, facts []located, approx *int) []Flow {
	type end struct {
		located
		rt route
	}
	var servers, clients []end
	for _, f := range facts {
		sc := f.scope()
		var parts Expr
		if f.Role == RoleServer && (f.Attrs["framework"] == "spring" || f.Attrs["framework"] == "jaxrs") {
			for _, key := range contextPathProps {
				if _, ok := r.lookupProp(key, sc); ok {
					parts = append(parts, Part{K: Prop, S: key})
					parts = append(parts, Part{K: Lit, S: "/"})
					break
				}
			}
		}
		if p, ok := f.Parts["prefix"]; ok {
			parts = append(parts, p...)
			parts = append(parts, Part{K: Lit, S: "/"})
		}
		parts = append(parts, f.Parts["path"]...)
		method, _ := f.Parts["method"].Literal()
		v := r.resolve(parts, sc)
		rt := parseRoute(method, v)
		e := end{located: f, rt: rt}
		if f.Role == RoleServer {
			servers = append(servers, e)
		} else {
			clients = append(clients, e)
		}
	}

	type flowAcc struct {
		flow    Flow
		clients int
	}
	byServer := make([]*flowAcc, len(servers))
	for i, s := range servers {
		m := s.member(r)
		m.Detail = s.rt.method + " " + s.rt.label
		byServer[i] = &flowAcc{flow: Flow{Kind: KindHTTP, Title: s.rt.method + " " + s.rt.label, Members: []Member{m}}}
	}
	var flows []Flow
	for _, c := range clients {
		m := c.member(r)
		m.Detail = c.rt.method + " " + c.rt.label
		if c.rt.unknownBase {
			m.Approx = "base URL unknown"
			*approx++
		}
		best, bestScore := []int{}, -1
		for i, s := range servers {
			sc := routeScore(c.rt, s.rt)
			switch {
			case sc > bestScore:
				best, bestScore = []int{i}, sc
			case sc == bestScore && sc >= 0:
				best = append(best, i)
			}
		}
		if bestScore < 0 {
			flows = append(flows, Flow{
				Kind: KindHTTP, Title: c.rt.method + " " + c.rt.label, Members: []Member{m}, Unmatched: true,
				Issues: []string{"no endpoint in the project matches this call"},
			})
			continue
		}
		for _, i := range best {
			byServer[i].flow.Members = append(byServer[i].flow.Members, m)
			byServer[i].clients++
		}
	}
	for _, acc := range byServer {
		if acc.clients == 0 {
			acc.flow.Unused = true
		}
		flows = append(flows, acc.flow)
	}
	return flows
}

// --- AMQP ---

// topicMatch matches a routing key against a binding pattern: * is one
// word, # zero or more.
func topicMatch(pattern, key string) bool {
	return matchWords(strings.Split(pattern, "."), strings.Split(key, "."))
}

func matchWords(p, k []string) bool {
	if len(p) == 0 {
		return len(k) == 0
	}
	switch p[0] {
	case "#":
		for i := 0; i <= len(k); i++ {
			if matchWords(p[1:], k[i:]) {
				return true
			}
		}
		return false
	case "*":
		return len(k) > 0 && matchWords(p[1:], k[1:])
	}
	return len(k) > 0 && p[0] == k[0] && matchWords(p[1:], k[1:])
}

func bindingMatches(exType, pattern, key string) bool {
	switch exType {
	case "fanout":
		return true
	case "direct", "headers":
		return pattern == key
	}
	if strings.ContainsAny(pattern, "*#") {
		return topicMatch(pattern, key)
	}
	return pattern == key
}

func matchAMQP(r *resolver, facts []located, approx *int) []Flow {
	exTypes := r.exchangeTypes()
	type bind struct {
		located
		exchange, key, queue resolved
	}
	queues := map[string]*Flow{}
	var order []string
	queueFlow := func(q string) *Flow {
		if f, ok := queues[q]; ok {
			return f
		}
		f := &Flow{Kind: KindAMQP, Title: "queue " + q}
		queues[q] = f
		order = append(order, q)
		return f
	}
	var binds []bind
	var pubs, cons []located
	for _, f := range facts {
		switch f.Role {
		case RoleBind:
			sc := f.scope()
			binds = append(binds, bind{located: f, exchange: r.resolve(f.Parts["exchange"], sc), key: r.resolve(f.Parts["key"], sc), queue: r.resolve(f.Parts["queue"], sc)})
		case RolePublish:
			pubs = append(pubs, f)
		case RoleConsume:
			cons = append(cons, f)
		}
	}
	fed := map[string]bool{}
	for _, b := range binds {
		if !b.queue.known() {
			continue
		}
		f := queueFlow(b.queue.text())
		m := b.member(r)
		t := b.Attrs["exchange_type"]
		if t == "" {
			t = exTypes[b.exchange.text()]
		}
		m.Detail = "exchange " + b.exchange.text()
		if t != "" {
			m.Detail += " (" + t + ")"
		}
		m.Detail += " key " + quoteEmpty(b.key.text())
		f.Members = append(f.Members, m)
	}
	for _, c := range cons {
		q := r.resolve(c.Parts["queue"], c.scope())
		m := c.member(r)
		m.Detail = "queue " + q.text()
		if !q.known() {
			m.Approx = "queue name unresolved: " + q.text()
			*approx++
			queueFlow(q.text()).Members = append(queueFlow(q.text()).Members, m)
			continue
		}
		queueFlow(q.text()).Members = append(queueFlow(q.text()).Members, m)
	}
	var flows []Flow
	for _, p := range pubs {
		sc := p.scope()
		ex := r.resolve(p.Parts["exchange"], sc)
		key := r.resolve(p.Parts["key"], sc)
		m := p.member(r)
		m.Detail = "exchange " + quoteEmpty(ex.text()) + " key " + quoteEmpty(key.text())
		if !ex.known() || !key.known() {
			m.Approx = "exchange or routing key unresolved"
			*approx++
			flows = append(flows, Flow{
				Kind: KindAMQP, Title: "publish " + m.Detail, Members: []Member{m}, Unmatched: true,
				Issues: []string{"cannot tell where this goes: " + m.Detail},
			})
			continue
		}
		var targets []string
		if ex.text() == "" {
			targets = []string{key.text()} // The default exchange routes by queue name.
		}
		for _, b := range binds {
			if !b.exchange.known() || !b.key.known() || !b.queue.known() || b.exchange.text() != ex.text() {
				continue
			}
			t := b.Attrs["exchange_type"]
			if t == "" {
				t = exTypes[ex.text()]
			}
			if bindingMatches(t, b.key.text(), key.text()) {
				targets = append(targets, b.queue.text())
			}
		}
		targets = dedupe(targets)
		reached := false
		for _, q := range targets {
			if ex.text() == "" {
				if _, ok := queues[q]; !ok {
					continue
				}
			}
			queueFlow(q).Members = append(queueFlow(q).Members, m)
			fed[q] = true
			reached = true
		}
		if !reached {
			flows = append(flows, Flow{
				Kind: KindAMQP, Title: "publish " + m.Detail, Members: []Member{m}, Unmatched: true,
				Issues: []string{"no queue in the project is bound to " + m.Detail},
			})
		}
	}
	for _, q := range order {
		f := queues[q]
		hasConsumer := false
		for _, m := range f.Members {
			if m.Role == RoleConsume {
				hasConsumer = true
			}
		}
		if !fed[q] && hasConsumer {
			f.Unused = true
		}
		flows = append(flows, *f)
	}
	return flows
}

func quoteEmpty(s string) string {
	if s == "" {
		return `""`
	}
	return s
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// --- Exact keys: Kafka topics, Cloud Stream destinations, custom rules ---

func producing(role string) bool {
	return role == RolePublish || role == RoleProvider || role == RoleClient
}

func matchKeys(r *resolver, facts []located, approx *int) []Flow {
	type keyed struct {
		located
		key string
	}
	byKind := map[string][]keyed{}
	var kinds []string
	for _, f := range facts {
		v := r.resolve(f.Parts["key"], f.scope())
		if !v.known() {
			*approx++
		}
		if _, ok := byKind[f.Kind]; !ok {
			kinds = append(kinds, f.Kind)
		}
		byKind[f.Kind] = append(byKind[f.Kind], keyed{located: f, key: v.text()})
	}
	var flows []Flow
	for _, kind := range kinds {
		list := byKind[kind]
		groups := map[string]*Flow{}
		var order []string
		var producers []keyed
		for _, k := range list {
			if producing(k.Role) {
				producers = append(producers, k)
				continue
			}
			f, ok := groups[k.key]
			if !ok {
				f = &Flow{Kind: kind, Title: kind + " " + k.key}
				groups[k.key] = f
				order = append(order, k.key)
			}
			m := k.member(r)
			m.Detail = k.key
			f.Members = append(f.Members, m)
		}
		fed := map[string]bool{}
		for _, p := range producers {
			m := p.member(r)
			m.Detail = p.key
			reached := false
			for _, key := range order {
				if keyMatches(p.Attrs["match"], key, p.key) {
					groups[key].Members = append(groups[key].Members, m)
					fed[key] = true
					reached = true
				}
			}
			if !reached {
				flows = append(flows, Flow{
					Kind: kind, Title: kind + " " + p.key, Members: []Member{m}, Unmatched: true,
					Issues: []string{"nothing in the project consumes " + p.key},
				})
			}
		}
		for _, key := range order {
			f := groups[key]
			f.Unused = !fed[key]
			flows = append(flows, *f)
		}
	}
	return flows
}

func keyMatches(mode, consumer, producer string) bool {
	switch mode {
	case "topic":
		return topicMatch(consumer, producer)
	case "path":
		return routeScore(parseRoute("*", resolved{{text: producer, known: true}}), parseRoute("*", resolved{{text: consumer, known: true}})) >= 0
	}
	return consumer == producer
}

// --- Selection ---

// Select returns the flows a query is about: a route, a queue, exchange
// or topic name, a class or handler name, a file or file:line.
func (g *Graph) Select(query, kind string) []Flow {
	q := strings.TrimSpace(query)
	lq := strings.ToLower(q)
	var file string
	line := 0
	if i := strings.LastIndexByte(q, ':'); i > 0 {
		if n, err := strconv.Atoi(q[i+1:]); err == nil {
			file, line = q[:i], n
		}
	}
	var asRoute *route
	if method, p, ok := routeQuery(q); ok {
		rt := parseRoute(method, resolved{{text: p, known: true}})
		rt.unknownBase = true
		asRoute = &rt
	}

	// file:line picks the flows of the nearest fact above the line.
	if file != "" {
		best, bestLine := -1, -1
		for i, f := range g.Flows {
			for _, m := range f.Members {
				if strings.HasSuffix(m.Path, file) && m.Line <= line && m.Line > bestLine {
					best, bestLine = i, m.Line
				}
			}
		}
		if best >= 0 {
			var out []Flow
			for _, f := range g.Flows {
				for _, m := range f.Members {
					if strings.HasSuffix(m.Path, file) && m.Line == bestLine {
						out = append(out, f)
						break
					}
				}
			}
			return out
		}
	}

	var out []Flow
	for _, f := range g.Flows {
		if kind != "" && f.Kind != kind {
			continue
		}
		if flowMatches(f, lq, asRoute) {
			out = append(out, f)
		}
	}
	return out
}

var routeQueryRE = regexp.MustCompile(`^(?:(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\s+)?(/\S*)$`)

func routeQuery(q string) (string, string, bool) {
	m := routeQueryRE.FindStringSubmatch(strings.TrimSpace(q))
	if m == nil {
		return "", "", false
	}
	method := m[1]
	if method == "" {
		method = "*"
	}
	return method, m[2], true
}

func flowMatches(f Flow, lq string, rt *route) bool {
	if lq == "" {
		return true
	}
	if strings.Contains(strings.ToLower(f.Title), lq) {
		return true
	}
	if rt != nil && f.Kind == KindHTTP {
		for _, m := range f.Members {
			if m.Role == RoleServer || m.Role == RoleClient {
				method, label, _ := strings.Cut(m.Detail, " ")
				if routeScore(*rt, parseRoute(method, resolved{{text: strings.TrimPrefix(label, "{base}"), known: true}})) >= 0 {
					return true
				}
			}
		}
	}
	for _, m := range f.Members {
		for _, s := range []string{m.Path, m.Symbol, m.Handler, m.Payload, m.Request, m.Response, m.Detail} {
			if s != "" && strings.Contains(strings.ToLower(s), lq) {
				return true
			}
		}
	}
	return false
}

// Check returns the flows with problems. unused includes endpoints and
// queues nothing in the project uses.
func (g *Graph) Check(unused bool) []Flow {
	var out []Flow
	for _, f := range g.Flows {
		if len(f.Issues) > 0 || f.Unmatched || (unused && f.Unused) {
			if unused && f.Unused && len(f.Issues) == 0 {
				f.Issues = append(f.Issues, unusedNote(f))
			}
			out = append(out, f)
		}
	}
	return out
}

func unusedNote(f Flow) string {
	switch f.Kind {
	case KindHTTP:
		return "no client in the project calls this endpoint"
	case KindAMQP:
		return "nothing in the project publishes to this queue"
	}
	return "nothing in the project produces this"
}

// Summary describes the graph in one line.
func (g *Graph) Summary() string {
	var kinds []string
	for k := range g.Facts {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	var parts []string
	for _, k := range kinds {
		parts = append(parts, fmt.Sprintf("%s %d", k, g.Facts[k]))
	}
	return strings.Join(parts, ", ")
}

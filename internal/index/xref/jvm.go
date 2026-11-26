package xref

import (
	"regexp"
	"strings"
)

var springMappings = map[string]string{
	"GetMapping": "GET", "PostMapping": "POST", "PutMapping": "PUT",
	"DeleteMapping": "DELETE", "PatchMapping": "PATCH", "RequestMapping": "",
}

var jaxrsMethods = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "DELETE": true, "PATCH": true, "HEAD": true, "OPTIONS": true,
}

func extractJVM(s *source, opts Options, r *Result) {
	classes := s.classes()
	groups := s.groups()

	info := map[int]*classInfo{} // By class body start.
	classAt := func(off int) (class, *classInfo) {
		c, ok := enclosing(classes, off)
		if !ok {
			return class{}, nil
		}
		return c, info[c.body.start]
	}
	for _, g := range groups {
		if g.decl.kind != declClass || g.decl.body.start < 0 {
			continue
		}
		ci := &classInfo{}
		if a, ok := g.find("RequestMapping"); ok && opts.enabled("spring") {
			ci.prefixes = s.mappingPaths(a)
		}
		if a, ok := g.find("FeignClient"); ok && opts.enabled("spring") {
			ci.feign = true
			if v, ok := s.args(a)["path"]; ok {
				ci.prefixes = s.exprs(v)
			}
		}
		if a, ok := g.find("Path"); ok && opts.enabled("jaxrs") {
			ci.jaxrs = true
			ci.prefixes = s.mappingPaths(a)
		}
		if a, ok := g.find("RabbitListener"); ok && opts.enabled("amqp") {
			ci.listener = &a
		}
		info[g.decl.body.start] = ci
	}

	for _, g := range groups {
		d := g.decl
		cls, ci := classAt(d.start)
		handler := d.name
		if cls.name != "" {
			handler = cls.name + "." + d.name
		}
		line := s.line(d.start)
		switch d.kind {
		case declMethod:
			if opts.enabled("spring") {
				s.springEndpoint(g, ci != nil && ci.feign, prefixesOf(ci), handler, cls.name, line, r)
			}
			if opts.enabled("jaxrs") && (ci == nil || !ci.feign) {
				s.jaxrsEndpoint(g, prefixesOf(ci), handler, cls.name, line, r)
			}
			if opts.enabled("amqp") {
				if a, ok := g.find("RabbitListener"); ok {
					s.rabbitListener(a, s.payloadParam(d), handler, cls.name, line, r)
				}
				if _, ok := g.find("RabbitHandler"); ok && ci != nil && ci.listener != nil {
					s.rabbitListener(*ci.listener, s.payloadParam(d), handler, cls.name, line, r)
				}
			}
			if opts.enabled("kafka") {
				if a, ok := g.find("KafkaListener"); ok {
					for _, t := range s.topics(a) {
						r.fact(KindKafka, RoleConsume, line, map[string]Expr{"key": t},
							map[string]string{"handler": handler, "class": cls.name, "payload": s.payloadParam(d)})
					}
				}
			}
			if _, ok := g.find("Bean"); ok {
				s.beanDefs(g, cls.name, opts, r)
			}
		case declField:
			if a, ok := g.find("Value"); ok {
				if v, ok := s.args(a)["value"]; ok {
					r.Defs = append(r.Defs, Def{Kind: DefConst, Name: d.name, Class: cls.name, Value: parseExpr(s.text(v), s.lang), Line: line})
				}
			}
		case declClass:
			if ci := info[d.body.start]; ci != nil && ci.listener != nil && !s.hasHandlers(d.body) {
				s.rabbitListener(*ci.listener, "", d.name, d.name, line, r)
			}
		}
		// @Value on constructor or method parameters.
		if d.kind == declMethod {
			for _, p := range s.params(d.params) {
				if v, ok := p.ann["Value"]; ok {
					r.Defs = append(r.Defs, Def{Kind: DefConst, Name: p.name, Class: cls.name, Value: parseExpr(s.text(v), s.lang), Line: line})
				}
			}
		}
	}

	if opts.enabled("spring") {
		s.springClients(classes, r)
	}
	if opts.enabled("amqp") {
		s.rabbitBindings(classes, r)
		s.rabbitPublishers(classes, r)
	}
	if opts.enabled("kafka") {
		s.kafkaPublishers(classes, r)
	}
	if opts.enabled("stream") {
		s.streamPublishers(classes, r)
	}
	s.assignments(classes, r)
	s.typeDefs(classes, r)
}

// classInfo holds what a class's annotations say about its members: HTTP
// path prefixes, whether it is a Feign client, the queues a class-level
// listener consumes.
type classInfo struct {
	prefixes []Expr
	feign    bool
	jaxrs    bool
	listener *annotation
}

func prefixesOf(ci *classInfo) []Expr {
	if ci == nil || len(ci.prefixes) == 0 {
		return []Expr{lit("")}
	}
	return ci.prefixes
}

// mappingPaths returns the paths of a mapping annotation: value or path,
// one or an array. No path means "".
func (s *source) mappingPaths(a annotation) []Expr {
	args := s.args(a)
	sp, ok := args["value"]
	if !ok {
		sp, ok = args["path"]
	}
	if !ok {
		return []Expr{lit("")}
	}
	if out := s.exprs(sp); len(out) > 0 {
		return out
	}
	return []Expr{lit("")}
}

func (s *source) springEndpoint(g group, feign bool, prefixes []Expr, handler, className string, line int, r *Result) {
	for _, a := range g.anns {
		method, ok := springMappings[a.name]
		if !ok {
			continue
		}
		methods := []string{method}
		if method == "" {
			methods = []string{"*"}
			if v, ok := s.args(a)["method"]; ok {
				methods = nil
				for _, m := range s.values(v) {
					t := s.text(m)
					methods = append(methods, strings.ToUpper(t[strings.LastIndexByte(t, '.')+1:]))
				}
			}
		}
		role := RoleServer
		if feign {
			role = RoleClient
		}
		attrs := map[string]string{
			"handler": handler, "class": className, "framework": "spring",
			"response": simpleType(g.decl.typ), "request": s.bodyParam(g.decl),
		}
		for _, prefix := range prefixes {
			for _, p := range s.mappingPaths(a) {
				for _, m := range methods {
					r.fact(KindHTTP, role, line, map[string]Expr{"method": lit(m), "prefix": prefix, "path": p}, cloneAttrs(attrs))
				}
			}
		}
	}
}

func (s *source) jaxrsEndpoint(g group, prefixes []Expr, handler, className string, line int, r *Result) {
	var method string
	for _, a := range g.anns {
		if jaxrsMethods[a.name] {
			method = a.name
		}
	}
	if method == "" {
		return
	}
	paths := []Expr{lit("")}
	if a, ok := g.find("Path"); ok {
		paths = s.mappingPaths(a)
	}
	for _, prefix := range prefixes {
		for _, p := range paths {
			r.fact(KindHTTP, RoleServer, line, map[string]Expr{"method": lit(method), "prefix": prefix, "path": p},
				map[string]string{"handler": handler, "class": className, "framework": "jaxrs", "response": simpleType(g.decl.typ), "request": s.bodyParam(g.decl)})
		}
	}
}

func cloneAttrs(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// bodyParam returns the type of a handler's @RequestBody parameter.
func (s *source) bodyParam(d decl) string {
	for _, p := range s.params(d.params) {
		for _, a := range p.anns {
			if a == "RequestBody" || a == "Body" {
				return simpleType(p.typ)
			}
		}
	}
	return ""
}

var nonPayloadTypes = map[string]bool{
	"Channel": true, "MessageProperties": true, "Acknowledgment": true, "Headers": true,
	"Map": true, "Consumer": true, "ConsumerRecord": true, "String": false,
}

// payloadParam returns the type of a listener's payload parameter: the
// first one not marked as a header.
func (s *source) payloadParam(d decl) string {
	for _, p := range s.params(d.params) {
		skip := false
		for _, a := range p.anns {
			if a == "Header" || a == "Headers" {
				skip = true
			}
		}
		t := simpleType(p.typ)
		if skip || nonPayloadTypes[t] {
			continue
		}
		if t == "Message" {
			return ""
		}
		return t
	}
	return ""
}

func (s *source) hasHandlers(body span) bool {
	return strings.Contains(s.skel[body.start:body.end], "@RabbitHandler")
}

// rabbitListener records what a @RabbitListener consumes, and the
// bindings it declares.
func (s *source) rabbitListener(a annotation, payload, handler, className string, line int, r *Result) {
	args := s.args(a)
	attrs := func() map[string]string {
		return map[string]string{"handler": handler, "class": className, "payload": payload}
	}
	consume := func(q Expr) {
		r.fact(KindAMQP, RoleConsume, line, map[string]Expr{"queue": q}, attrs())
	}
	for _, key := range []string{"queues", "value"} {
		if sp, ok := args[key]; ok {
			for _, q := range s.exprs(sp) {
				consume(q)
			}
		}
	}
	if sp, ok := args["queuesToDeclare"]; ok {
		for _, v := range s.values(sp) {
			if qa, ok := s.annotationAt(v.start); ok {
				consume(s.queueName(qa))
			}
		}
	}
	if sp, ok := args["bindings"]; ok {
		for _, v := range s.values(sp) {
			ba, ok := s.annotationAt(v.start)
			if !ok {
				continue
			}
			bargs := s.args(ba)
			q := Expr{{K: Dyn, S: "anonymous queue"}}
			if qs, ok := bargs["value"]; ok {
				if qa, ok := s.annotationAt(qs.start); ok {
					q = s.queueName(qa)
				}
			}
			consume(q)
			ex, exType := Expr{{K: Dyn, S: "exchange"}}, ""
			if es, ok := bargs["exchange"]; ok {
				if ea, ok := s.annotationAt(es.start); ok {
					eargs := s.args(ea)
					if v, ok := eargs["value"]; ok {
						ex = parseExpr(s.text(v), s.lang)
					} else if v, ok := eargs["name"]; ok {
						ex = parseExpr(s.text(v), s.lang)
					}
					if t, ok := eargs["type"]; ok {
						exType = exchangeType(s.text(t))
					}
				}
			}
			keys := []Expr{lit("")}
			if ks, ok := bargs["key"]; ok {
				keys = s.exprs(ks)
			}
			for _, k := range keys {
				r.fact(KindAMQP, RoleBind, line, map[string]Expr{"exchange": ex, "key": k, "queue": q},
					map[string]string{"exchange_type": exType, "class": className})
			}
		}
	}
}

func exchangeType(t string) string {
	t = strings.ToLower(strings.Trim(strings.TrimSpace(t), `"'`))
	t = t[strings.LastIndexByte(t, '.')+1:]
	for _, k := range []string{"topic", "direct", "fanout", "headers"} {
		if strings.Contains(t, k) {
			return k
		}
	}
	return ""
}

func (s *source) queueName(a annotation) Expr {
	args := s.args(a)
	if v, ok := args["value"]; ok {
		return parseExpr(s.text(v), s.lang)
	}
	if v, ok := args["name"]; ok {
		return parseExpr(s.text(v), s.lang)
	}
	return Expr{{K: Dyn, S: "anonymous queue"}}
}

func (s *source) topics(a annotation) []Expr {
	args := s.args(a)
	if v, ok := args["topics"]; ok {
		return s.exprs(v)
	}
	if v, ok := args["value"]; ok {
		return s.exprs(v)
	}
	if v, ok := args["topicPattern"]; ok {
		return []Expr{{{K: Dyn, S: "pattern " + s.text(v)}}}
	}
	return nil
}

var (
	queueCtorRE      = regexp.MustCompile(`\bnew\s+(?:Queue|AnonymousQueue)\s*\(|\bQueueBuilder\s*\.\s*(?:durable|nonDurable)\s*\(`)
	exchangeCtorRE   = regexp.MustCompile(`\bnew\s+(Topic|Direct|Fanout|Headers)Exchange\s*\(|\bExchangeBuilder\s*\.\s*(topic|direct|fanout|headers)Exchange\s*\(`)
	functionalBeanRE = regexp.MustCompile(`^(?:java\.util\.function\.)?(Consumer|Function|Supplier|BiFunction)\s*<(.*)>$`)
)

// beanDefs records what a @Bean method declares: queues, exchanges,
// and Spring Cloud Stream functions.
func (s *source) beanDefs(g group, className string, opts Options, r *Result) {
	d := g.decl
	names := []string{d.name}
	if a, ok := g.find("Bean"); ok {
		args := s.args(a)
		for _, k := range []string{"value", "name"} {
			if v, ok := args[k]; ok {
				for _, e := range s.exprs(v) {
					if l, ok := e.Literal(); ok {
						names = append(names, l)
					}
				}
			}
		}
	}
	line := s.line(d.start)
	if opts.enabled("amqp") && d.body.start >= 0 && d.body.end > d.body.start {
		body := s.skel[d.body.start:d.body.end]
		if loc := queueCtorRE.FindStringIndex(body); loc != nil {
			open := d.body.start + loc[1] - 1
			for _, n := range names {
				r.Defs = append(r.Defs, Def{Kind: DefBean, Name: n, Class: className, Value: s.firstArg(open), Attrs: map[string]string{"type": "queue"}, Line: line})
			}
		}
		if m := exchangeCtorRE.FindStringSubmatchIndex(body); m != nil {
			open := d.body.start + m[1] - 1
			kind := ""
			for _, i := range []int{2, 4} {
				if m[i] >= 0 {
					kind = strings.ToLower(body[m[i]:m[i+1]])
				}
			}
			for _, n := range names {
				r.Defs = append(r.Defs, Def{Kind: DefBean, Name: n, Class: className, Value: s.firstArg(open), Attrs: map[string]string{"type": "exchange", "exchange_type": kind}, Line: line})
			}
		}
	}
	if opts.enabled("stream") {
		if m := functionalBeanRE.FindStringSubmatch(strings.TrimSpace(d.typ)); m != nil {
			generic := splitGenerics(m[2])
			payload := ""
			if len(generic) > 0 {
				payload = simpleType(generic[0])
			}
			attrs := map[string]string{"handler": className + "." + d.name, "class": className, "payload": payload}
			binding := func(suffix string) Expr {
				b := d.name + suffix
				return Expr{{K: Prop, S: "spring.cloud.stream.bindings." + b + ".destination", Def: b, HasDef: true}}
			}
			switch m[1] {
			case "Consumer":
				r.fact(KindStream, RoleConsume, line, map[string]Expr{"key": binding("-in-0")}, attrs)
			case "Function", "BiFunction":
				r.fact(KindStream, RoleConsume, line, map[string]Expr{"key": binding("-in-0")}, cloneAttrs(attrs))
				out := cloneAttrs(attrs)
				if len(generic) > 1 {
					out["payload"] = simpleType(generic[len(generic)-1])
				}
				r.fact(KindStream, RolePublish, line, map[string]Expr{"key": binding("-out-0")}, out)
			case "Supplier":
				r.fact(KindStream, RolePublish, line, map[string]Expr{"key": binding("-out-0")}, attrs)
			}
		}
	}
}

// splitGenerics splits "A, Map<B, C>" into "A", "Map<B, C>".
func splitGenerics(s string) []string {
	var out []string
	depth, from := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<':
			depth++
		case '>':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[from:i]))
				from = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(s[from:]))
}

// callArgs returns the arguments of the call whose '(' is at open.
func (s *source) callArgs(open int) []span {
	close := s.matching(open)
	if close < 0 {
		return nil
	}
	var out []span
	for _, a := range s.splitTop(open+1, close, ',') {
		if a.end > a.start {
			out = append(out, a)
		}
	}
	return out
}

func (s *source) firstArg(open int) Expr {
	args := s.callArgs(open)
	if len(args) == 0 {
		return Expr{{K: Dyn, S: "anonymous"}}
	}
	return parseExpr(s.text(args[0]), s.lang)
}

// beanRef turns an argument naming a queue or exchange into an
// expression: queue() and a parameter name refer to beans, new Queue(x)
// and QueueBuilder.durable(x) to x.
func (s *source) beanRef(arg span, want string) Expr {
	t := s.skel[arg.start:arg.end]
	if loc := queueCtorRE.FindStringIndex(t); loc != nil && loc[0] == 0 {
		return s.firstArg(arg.start + loc[1] - 1)
	}
	if loc := exchangeCtorRE.FindStringIndex(t); loc != nil && loc[0] == 0 {
		return s.firstArg(arg.start + loc[1] - 1)
	}
	e := parseExpr(s.text(arg), s.lang)
	if len(e) == 1 && (e[0].K == Ref || e[0].K == Bean) {
		name := strings.TrimPrefix(e[0].S, "this.")
		return Expr{{K: Bean, S: name, Want: want}}
	}
	return e
}

var (
	bindingBuilderRE = regexp.MustCompile(`\bBindingBuilder\s*\.\s*bind\s*\(`)
	bindingCtorRE    = regexp.MustCompile(`\bnew\s+Binding\s*\(`)
)

// rabbitBindings finds BindingBuilder chains and Binding constructors.
func (s *source) rabbitBindings(classes []class, r *Result) {
	for _, loc := range bindingBuilderRE.FindAllStringIndex(s.skel, -1) {
		open := loc[1] - 1
		args := s.callArgs(open)
		if len(args) == 0 {
			continue
		}
		queue := s.beanRef(args[0], "queue")
		i := s.matching(open) + 1
		exchange := Expr{{K: Dyn, S: "exchange"}}
		key := lit("")
		exType := ""
		for step := 0; step < 4; step++ {
			i = s.skipSpace(i)
			if i >= len(s.skel) || s.skel[i] != '.' {
				break
			}
			j := s.skipSpace(i + 1)
			k := j
			for k < len(s.skel) && isIdent(s.skel[k]) {
				k++
			}
			name := s.skel[j:k]
			p := s.skipSpace(k)
			if p >= len(s.skel) || s.skel[p] != '(' {
				break
			}
			a := s.callArgs(p)
			switch name {
			case "to":
				if len(a) > 0 {
					exchange = s.beanRef(a[0], "exchange")
					if strings.Contains(strings.ToLower(s.text(a[0])), "fanout") {
						exType = "fanout"
					}
				}
			case "with":
				if len(a) > 0 {
					key = parseExpr(s.text(a[0]), s.lang)
				}
			}
			i = s.matching(p) + 1
		}
		cls, _ := enclosing(classes, loc[0])
		r.fact(KindAMQP, RoleBind, s.line(loc[0]), map[string]Expr{"exchange": exchange, "key": key, "queue": queue},
			map[string]string{"exchange_type": exType, "class": cls.name})
	}
	for _, loc := range bindingCtorRE.FindAllStringIndex(s.skel, -1) {
		args := s.callArgs(loc[1] - 1)
		if len(args) < 4 {
			continue
		}
		cls, _ := enclosing(classes, loc[0])
		r.fact(KindAMQP, RoleBind, s.line(loc[0]), map[string]Expr{
			"queue":    parseExpr(s.text(args[0]), s.lang),
			"exchange": parseExpr(s.text(args[2]), s.lang),
			"key":      parseExpr(s.text(args[3]), s.lang),
		}, map[string]string{"class": cls.name})
	}
}

var (
	rabbitSendRE = regexp.MustCompile(`\.\s*(convertAndSend|convertSendAndReceive|convertSendAndReceiveAsType|send)\s*\(`)
	kafkaSendRE  = regexp.MustCompile(`\.\s*(send|sendDefault)\s*\(`)
	bridgeSendRE = regexp.MustCompile(`\.\s*send\s*\(`)
)

func mentions(code string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(code, w) {
			return true
		}
	}
	return false
}

// rabbitPublishers finds RabbitTemplate sends.
func (s *source) rabbitPublishers(classes []class, r *Result) {
	if !mentions(s.code, "RabbitTemplate", "AmqpTemplate", "RabbitMessagingTemplate", "RabbitOperations", "AmqpOperations") {
		return
	}
	for _, m := range rabbitSendRE.FindAllStringSubmatchIndex(s.skel, -1) {
		recv, _ := s.identBefore(m[0])
		lr := strings.ToLower(recv)
		method := s.skel[m[2]:m[3]]
		if strings.Contains(lr, "kafka") || strings.Contains(lr, "bridge") {
			continue
		}
		if !strings.Contains(lr, "rabbit") && !strings.Contains(lr, "amqp") &&
			(method == "send" || !strings.Contains(lr, "template")) {
			continue
		}
		open := m[1] - 1
		args := s.callArgs(open)
		parts := map[string]Expr{}
		var payloadArg span
		switch n := len(args); {
		case n >= 4, n == 3 && !isPostProcessor(s.text(args[2])):
			parts["exchange"] = parseExpr(s.text(args[0]), s.lang)
			parts["key"] = parseExpr(s.text(args[1]), s.lang)
			payloadArg = args[2]
		case n >= 2:
			parts["exchange"] = Expr{{K: Prop, S: "spring.rabbitmq.template.exchange", HasDef: true}}
			parts["key"] = parseExpr(s.text(args[0]), s.lang)
			payloadArg = args[1]
		case n == 1:
			parts["exchange"] = Expr{{K: Prop, S: "spring.rabbitmq.template.exchange", HasDef: true}}
			parts["key"] = Expr{{K: Prop, S: "spring.rabbitmq.template.routing-key", HasDef: true}}
			payloadArg = args[0]
		default:
			continue
		}
		cls, _ := enclosing(classes, m[0])
		r.fact(KindAMQP, RolePublish, s.line(m[0]), parts, map[string]string{
			"class": cls.name, "payload": s.exprType(payloadArg, m[0]),
		})
	}
}

func isPostProcessor(t string) bool {
	lt := strings.ToLower(t)
	return strings.Contains(t, "->") || strings.Contains(t, "{") || strings.Contains(lt, "processor")
}

// exprType guesses the type of an argument: new Foo(...), or a variable
// declared with a type earlier in the file.
func (s *source) exprType(arg span, before int) string {
	t := strings.TrimSpace(s.text(arg))
	if m := newTypeRE.FindStringSubmatch(t); m != nil {
		return simpleType(m[1])
	}
	if m := ctorCallRE.FindStringSubmatch(t); m != nil && s.lang == langKotlin {
		return m[1]
	}
	if identOnly(t) == "" {
		return ""
	}
	return s.declaredType(t, before)
}

var (
	newTypeRE  = regexp.MustCompile(`^new\s+([\w.]+(?:<[^()]*>)?)\s*\(`)
	ctorCallRE = regexp.MustCompile(`^([A-Z]\w*)\s*\(`)
)

// declaredType finds the type of a variable or parameter declared before
// off: "Foo name", "name: Foo", "def name = new Foo(".
func (s *source) declaredType(name string, off int) string {
	text := s.code[:off]
	re := regexp.MustCompile(`(?:([A-Z][\w.]*(?:<[^<>()=;]*>)?)\s+` + regexp.QuoteMeta(name) + `\b|\b` + regexp.QuoteMeta(name) + `\s*:\s*([A-Z][\w.]*)|\b` + regexp.QuoteMeta(name) + `\s*=\s*(?:new\s+)?([A-Z][\w.]*)\s*[({])`)
	all := re.FindAllStringSubmatch(text, -1)
	for i := len(all) - 1; i >= 0; i-- {
		for _, g := range all[i][1:] {
			if g != "" {
				return simpleType(g)
			}
		}
	}
	return ""
}

// kafkaPublishers finds KafkaTemplate sends.
func (s *source) kafkaPublishers(classes []class, r *Result) {
	if !mentions(s.code, "KafkaTemplate", "KafkaOperations") {
		return
	}
	for _, m := range kafkaSendRE.FindAllStringSubmatchIndex(s.skel, -1) {
		recv, _ := s.identBefore(m[0])
		if !strings.Contains(strings.ToLower(recv), "kafka") && !strings.Contains(strings.ToLower(recv), "template") {
			continue
		}
		args := s.callArgs(m[1] - 1)
		if len(args) == 0 {
			continue
		}
		topic := args[0]
		payload := args[len(args)-1]
		if t := s.skel[topic.start:topic.end]; strings.HasPrefix(t, "new ") && strings.Contains(t, "ProducerRecord") {
			if p := strings.IndexByte(t, '('); p > 0 {
				inner := s.callArgs(topic.start + p)
				if len(inner) > 0 {
					topic, payload = inner[0], inner[len(inner)-1]
				}
			}
		}
		cls, _ := enclosing(classes, m[0])
		r.fact(KindKafka, RolePublish, s.line(m[0]), map[string]Expr{"key": parseExpr(s.text(topic), s.lang)},
			map[string]string{"class": cls.name, "payload": s.exprType(payload, m[0])})
	}
}

// streamPublishers finds StreamBridge sends.
func (s *source) streamPublishers(classes []class, r *Result) {
	if !mentions(s.code, "StreamBridge") {
		return
	}
	for _, m := range bridgeSendRE.FindAllStringSubmatchIndex(s.skel, -1) {
		recv, _ := s.identBefore(m[0])
		if !strings.Contains(strings.ToLower(recv), "bridge") {
			continue
		}
		args := s.callArgs(m[1] - 1)
		if len(args) < 2 {
			continue
		}
		key := parseExpr(s.text(args[0]), s.lang)
		if b, ok := key.Literal(); ok {
			key = Expr{{K: Prop, S: "spring.cloud.stream.bindings." + b + ".destination", Def: b, HasDef: true}}
		}
		cls, _ := enclosing(classes, m[0])
		r.fact(KindStream, RolePublish, s.line(m[0]), map[string]Expr{"key": key},
			map[string]string{"class": cls.name, "payload": s.exprType(args[1], m[0])})
	}
}

var (
	restCallRE   = regexp.MustCompile(`\.\s*(getForObject|getForEntity|postForObject|postForEntity|postForLocation|put|delete|patchForObject|exchange)\s*\(`)
	fluentCallRE = regexp.MustCompile(`\.\s*(get|post|put|delete|patch|head|options)\s*\(\s*\)\s*\.\s*uri\s*\(|\.\s*method\s*\(\s*HttpMethod\s*\.\s*(\w+)\s*\)\s*\.\s*uri\s*\(`)
)

var restMethods = map[string]string{
	"getForObject": "GET", "getForEntity": "GET", "postForObject": "POST", "postForEntity": "POST",
	"postForLocation": "POST", "put": "PUT", "delete": "DELETE", "patchForObject": "PATCH",
}

// springClients finds RestTemplate, WebClient and RestClient calls.
func (s *source) springClients(classes []class, r *Result) {
	if mentions(s.code, "RestTemplate", "RestOperations") {
		for _, m := range restCallRE.FindAllStringSubmatchIndex(s.skel, -1) {
			recv, _ := s.identBefore(m[0])
			lr := strings.ToLower(recv)
			if !strings.Contains(lr, "rest") && !strings.Contains(lr, "template") {
				continue
			}
			args := s.callArgs(m[1] - 1)
			if len(args) == 0 {
				continue
			}
			name := s.skel[m[2]:m[3]]
			method := restMethods[name]
			response := ""
			if name == "exchange" {
				method = "*"
				if len(args) > 1 {
					t := s.text(args[1])
					method = strings.ToUpper(t[strings.LastIndexByte(t, '.')+1:])
				}
			} else if len(args) > 1 && strings.HasSuffix(strings.TrimSpace(s.text(args[1])), ".class") {
				response = simpleType(strings.TrimSuffix(strings.TrimSpace(s.text(args[1])), ".class"))
			}
			cls, _ := enclosing(classes, m[0])
			r.fact(KindHTTP, RoleClient, s.line(m[0]), map[string]Expr{"method": lit(method), "path": parseExpr(s.text(args[0]), s.lang)},
				map[string]string{"class": cls.name, "framework": "resttemplate", "response": response})
		}
	}
	if mentions(s.code, "WebClient", "RestClient") {
		for _, m := range fluentCallRE.FindAllStringSubmatchIndex(s.skel, -1) {
			method := ""
			if m[2] >= 0 {
				method = strings.ToUpper(s.skel[m[2]:m[3]])
			} else {
				method = strings.ToUpper(s.skel[m[4]:m[5]])
			}
			args := s.callArgs(m[1] - 1)
			if len(args) == 0 {
				continue
			}
			cls, _ := enclosing(classes, m[0])
			r.fact(KindHTTP, RoleClient, s.line(m[0]), map[string]Expr{"method": lit(method), "path": parseExpr(s.text(args[0]), s.lang)},
				map[string]string{"class": cls.name, "framework": "webclient"})
		}
	}
}

// assignments records name = value definitions: constants, fields and
// local variables, wherever they are. A reference resolves to the one
// in its own class first.
func (s *source) assignments(classes []class, r *Result) {
	for i := 1; i < len(s.skel)-1; i++ {
		if s.skel[i] != '=' {
			continue
		}
		prev, next := s.skel[i-1], s.skel[i+1]
		if next == '=' || next == '>' || next == '~' || strings.IndexByte("=!<>+-*/%&|^:?.", prev) >= 0 {
			continue
		}
		name, nameStart := s.identBefore(i)
		if name == "" || keywords[name] {
			continue
		}
		// Skip named arguments: foo(name = value), @Ann(value = x).
		if depth := s.parenDepth(nameStart); depth > 0 {
			continue
		}
		end := s.statementEnd(i + 1)
		value := parseExpr(strings.TrimSpace(s.code[i+1:end]), s.lang)
		if !usefulValue(value) {
			continue
		}
		qualifier := ""
		if j := nameStart - 1; j > 0 && s.skel[j] == '.' {
			q, _ := s.identBefore(j)
			if q != "this" {
				continue
			}
		}
		cls, _ := enclosing(classes, i)
		r.Defs = append(r.Defs, Def{Kind: DefConst, Name: qualifier + name, Class: cls.name, Value: value, Line: s.line(i)})
		i = end - 1
	}
}

// parenDepth returns how many ( or [ are open at off, counting only the
// current statement.
func (s *source) parenDepth(off int) int {
	depth := 0
	for i := off - 1; i >= 0; i-- {
		switch s.skel[i] {
		case ')', ']':
			depth--
		case '(', '[':
			depth++
			if depth > 0 {
				return depth
			}
		case ';', '{', '}':
			return 0
		}
	}
	return 0
}

// statementEnd returns where the statement containing off ends: at ';',
// or at a newline not continued by an operator.
func (s *source) statementEnd(off int) int {
	depth := 0
	for i := off; i < len(s.skel); i++ {
		switch c := s.skel[i]; c {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				return i
			}
			depth--
		case ';', ',':
			if depth == 0 {
				return i
			}
		case '\n':
			if depth > 0 {
				continue
			}
			before := strings.TrimSpace(s.skel[off:i])
			after := strings.TrimSpace(s.skel[i:min(len(s.skel), i+200)])
			if strings.HasSuffix(before, "+") || strings.HasPrefix(after, "+") || before == "" {
				continue
			}
			return i
		}
	}
	return len(s.skel)
}

// usefulValue reports whether a value is worth recording: it holds
// something that could resolve to text.
func usefulValue(e Expr) bool {
	if len(e) == 0 {
		return false
	}
	for _, p := range e {
		if p.K == Lit || p.K == Prop {
			return true
		}
	}
	return len(e) == 1 && e[0].K == Ref
}

var memberLineRE = regexp.MustCompile(`^\s*(?:@[\w.]+(?:\([^)]*\))?\s*)*(.*)$`)

// typeDefs records classes with their fields, for comparing copies of
// message and DTO types.
func (s *source) typeDefs(classes []class, r *Result) {
	for _, c := range classes {
		if c.kind == "enum" {
			continue
		}
		var fields []Field
		// Record components and primary constructors.
		head := s.skel[c.start:c.body.start]
		if p := strings.IndexByte(head, '('); p >= 0 {
			open := c.start + p
			if close := s.matching(open); close > 0 && close < c.body.start {
				for _, pr := range s.params(span{open + 1, close}) {
					if pr.name != "" {
						fields = append(fields, Field{Name: pr.name, Type: simpleType(pr.typ)})
					}
				}
			}
		}
		fields = append(fields, s.memberFields(c.body)...)
		if len(fields) == 0 {
			continue
		}
		r.Defs = append(r.Defs, Def{Kind: DefType, Name: c.name, Fields: fields, Line: s.line(c.start)})
	}
}

// memberFields returns the non-static fields declared directly in a
// class body.
func (s *source) memberFields(body span) []Field {
	var out []Field
	depth := 0
	stmtStart := body.start
	flush := func(end int) {
		text := strings.TrimSpace(s.code[stmtStart:end])
		stmtStart = end + 1
		if text == "" {
			return
		}
		m := memberLineRE.FindStringSubmatch(stripAnnotations(text))
		if m == nil {
			return
		}
		t := m[1]
		if eq := strings.IndexByte(t, '='); eq >= 0 {
			t = t[:eq]
		}
		if strings.ContainsAny(t, "(){}") || strings.Contains(" "+t+" ", " static ") || strings.Contains(" "+t+" ", " companion ") {
			return
		}
		first := strings.Fields(t)
		if len(first) == 0 || keywords[first[0]] || first[0] == "import" || first[0] == "package" || first[0] == "return" {
			return
		}
		name, typ := fieldNameType(t, s.lang)
		if name == "" || (typ == "" && !strings.Contains(t, "def ") && s.lang != langTS) {
			return
		}
		out = append(out, Field{Name: name, Type: simpleType(typ)})
	}
	for i := body.start; i < body.end; i++ {
		switch c := s.skel[i]; c {
		case '{':
			if depth == 0 {
				flush(i)
			}
			depth++
		case '}':
			depth--
			if depth == 0 {
				stmtStart = i + 1
			}
		case ';', '\n', ',':
			if depth == 0 && (c != ',' || s.lang == langTS) {
				flush(i)
			}
		}
	}
	if depth == 0 && stmtStart < body.end {
		flush(body.end)
	}
	return out
}

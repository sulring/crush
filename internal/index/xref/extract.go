// Package xref extracts the connections between services from source
// code: HTTP endpoints and the calls to them, message publishers,
// bindings and listeners, and the constants, properties and types these
// refer to. Extraction is per file and knows nothing of other files;
// resolution and matching put the pieces together across the project.
//
// Extractors are framework-specific but run by file type, without
// detecting frameworks: they look for names (@GetMapping, convertAndSend,
// HttpClient) unlikely to mean anything else. Custom rules extend them
// for in-house conventions.
package xref

import (
	"path"
	"strings"
)

// Version identifies the extraction rules. Bump it when a change would
// extract unchanged files differently, so indexes re-extract them.
const Version = 1

// Kinds of facts.
const (
	KindHTTP   = "http"
	KindAMQP   = "amqp"
	KindKafka  = "kafka"
	KindStream = "stream"
)

// Roles of facts.
const (
	RoleServer   = "server"
	RoleClient   = "client"
	RolePublish  = "publish"
	RoleConsume  = "consume"
	RoleBind     = "bind"
	RoleProvider = "provider"
	RoleConsumer = "consumer"
)

// Fact is one end of a connection: an endpoint, a call, a publisher, a
// listener, a binding.
type Fact struct {
	Kind string `json:"kind"`
	Role string `json:"role"`
	// Parts holds the values identifying the connection, unresolved:
	// method, prefix and path for HTTP; exchange, key and queue for AMQP;
	// key (topic, destination, custom key) otherwise.
	Parts map[string]Expr `json:"parts"`
	// Attrs holds descriptive values: handler, class, payload, request
	// and response types, exchange type, framework, match mode.
	Attrs map[string]string `json:"attrs,omitempty"`
	Line  int               `json:"line"`
	// Symbol names the code the fact is in, filled in by the indexer from
	// its chunks.
	Symbol string `json:"symbol,omitempty"`
}

// Field is a field of a type, for comparing two copies of a message or
// DTO class.
type Field struct {
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
}

// Def kinds.
const (
	DefConst = "const"
	DefProp  = "prop"
	DefBean  = "bean"
	DefType  = "type"
)

// Def is a definition facts may refer to: a constant or variable, a
// configuration property, a bean, a type.
type Def struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Class is the class the definition is in, for constants and
	// fields; references from the same class resolve to it first.
	Class   string            `json:"class,omitempty"`
	Value   Expr              `json:"value,omitempty"`
	Fields  []Field           `json:"fields,omitempty"`
	Attrs   map[string]string `json:"attrs,omitempty"`
	Profile string            `json:"profile,omitempty"`
	Line    int               `json:"line"`
}

// Result is what extraction finds in one file.
type Result struct {
	Facts []Fact
	Defs  []Def
}

// Options configures extraction.
type Options struct {
	// Disabled lists extractor names to skip: spring, jaxrs, amqp,
	// kafka, stream, angular, express, nest, fastapi, go, props.
	Disabled []string
	Rules    []Rule
}

func (o Options) enabled(name string) bool {
	for _, d := range o.Disabled {
		if strings.EqualFold(d, name) {
			return false
		}
	}
	return true
}

func langOf(p string) lang {
	switch strings.ToLower(path.Ext(p)) {
	case ".java":
		return langJava
	case ".groovy":
		return langGroovy
	case ".kt", ".kts":
		return langKotlin
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts":
		return langTS
	case ".py":
		return langPython
	case ".go":
		return langGo
	}
	return langNone
}

// Extract finds facts and definitions in one file. p is the file's path
// relative to the project, with forward slashes.
func Extract(p string, content []byte, opts Options) Result {
	var r Result
	if isPropertiesFile(p) {
		if opts.enabled("props") {
			r.Defs = append(r.Defs, extractProps(p, content)...)
		}
	} else {
		l := langOf(p)
		var s *source
		if l != langNone {
			s = newSource(string(content), l)
		}
		switch l {
		case langJava, langGroovy, langKotlin:
			extractJVM(s, opts, &r)
		case langTS:
			extractTS(p, s, opts, &r)
		case langPython:
			if opts.enabled("fastapi") {
				extractPython(s, &r)
			}
		case langGo:
			if opts.enabled("go") {
				extractGo(s, &r)
			}
		}
		if s != nil && l != langPython {
			s.nameHandlers(&r)
		}
	}
	for _, rule := range opts.Rules {
		r.Facts = append(r.Facts, rule.apply(p, content)...)
	}
	return r
}

func (r *Result) fact(kind, role string, line int, parts map[string]Expr, attrs map[string]string) {
	for k, v := range attrs {
		if v == "" {
			delete(attrs, k)
		}
	}
	r.Facts = append(r.Facts, Fact{Kind: kind, Role: role, Parts: parts, Attrs: attrs, Line: line})
}

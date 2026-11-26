// Package redact keeps the credentials Crush knows about (provider API keys,
// OAuth tokens, secret-looking environment variables) and masks them in text
// before it reaches a model, such as tool output.
//
// It is the backstop for the other credential protections: whatever path a
// key takes into a tool's output (a cat of a config file, /proc/*/environ, a
// debug log), the exact value is replaced with a placeholder naming its
// source.
package redact

import (
	"sort"
	"strings"
	"sync"
)

// minLen is the shortest value that is masked. Shorter values would mask
// ordinary words and numbers.
const minLen = 8

var (
	mu       sync.RWMutex
	values   = map[string]string{} // value -> label
	replacer *strings.Replacer
)

// Register records a secret value under a label naming its source, such as
// "openrouter api key". Empty and short values are ignored.
func Register(label, value string) {
	value = strings.TrimSpace(value)
	if len(value) < minLen {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if _, ok := values[value]; ok {
		return
	}
	values[value] = label
	replacer = nil
}

// String masks every registered value in s.
func String(s string) string {
	if s == "" {
		return s
	}
	r := currentReplacer()
	if r == nil {
		return s
	}
	return r.Replace(s)
}

// Contains reports whether s holds a registered value.
func Contains(s string) bool {
	return String(s) != s
}

// Len returns the number of registered values.
func Len() int {
	mu.RLock()
	defer mu.RUnlock()
	return len(values)
}

func currentReplacer() *strings.Replacer {
	mu.RLock()
	r, n := replacer, len(values)
	mu.RUnlock()
	if r != nil || n == 0 {
		return r
	}
	mu.Lock()
	defer mu.Unlock()
	if replacer != nil {
		return replacer
	}
	// Longest first, so a value that contains another is masked whole.
	keys := make([]string, 0, len(values))
	for v := range values {
		keys = append(keys, v)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	pairs := make([]string, 0, 2*len(keys))
	for _, v := range keys {
		pairs = append(pairs, v, "[REDACTED:"+values[v]+"]")
	}
	replacer = strings.NewReplacer(pairs...)
	return replacer
}

// reset clears the registry. Tests only.
func reset() {
	mu.Lock()
	defer mu.Unlock()
	values = map[string]string{}
	replacer = nil
}

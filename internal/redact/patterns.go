package redact

import (
	"regexp"
	"strings"
)

// Masked replaces a value MaskPatterns hides.
const Masked = "[masked]"

var (
	privateKeyRE = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	authHeaderRE = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization\s*[:=]\s*["']?(?:bearer|basic|token|digest|negotiate)?\s*)[^\s"'<>]{6,}`)
	bearerRE     = regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9\-._~+/]{16,}=*`)
	urlUserRE    = regexp.MustCompile(`\b([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:)[^@\s/]+@`)
	jwtRE        = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)
	tokenRE      = regexp.MustCompile(`\b(?:AKIA[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{40,}|xox[abprs]-[A-Za-z0-9-]{10,}|sk-[A-Za-z0-9_-]{20,}|AIza[0-9A-Za-z_-]{35}|glpat-[A-Za-z0-9_-]{20,})`)
	// A key that names a credential, a separator, and a value without
	// spaces. The key may be part of a longer name (db.password,
	// clientSecret, X_API_KEY).
	secretPairRE = regexp.MustCompile(`(?i)(["']?[A-Za-z0-9_.-]*(?:password|passwd|passwort|kennwort|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credentials?|passphrase)["']?\s*(?::|=>|=)\s*)(["']?)([^\s"'<>,;|]{3,})`)
)

// notSecret are values next to a credential name that are not
// credentials: types in API docs, placeholders, booleans.
var notSecret = map[string]bool{
	"string": true, "number": true, "integer": true, "int": true, "long": true,
	"boolean": true, "bool": true, "object": true, "array": true, "null": true,
	"none": true, "true": true, "false": true, "required": true, "optional": true,
	"yes": true, "no": true, "nil": true, "undefined": true, "char[]": true,
	"byte[]": true, "str": true,
}

// MaskPatterns hides credentials in free text, such as documentation
// pages: private keys, authorization headers, passwords in URLs, tokens
// of well-known formats, and values of keys named like credentials.
// References to a value kept elsewhere (${DB_PASSWORD}, {{ token }})
// stay, since they are not secrets and say where the value comes from.
// Registered secrets are masked too.
func MaskPatterns(s string) string {
	s = privateKeyRE.ReplaceAllString(s, Masked)
	s = authHeaderRE.ReplaceAllString(s, "${1}"+Masked)
	s = bearerRE.ReplaceAllString(s, "${1}"+Masked)
	s = urlUserRE.ReplaceAllString(s, "${1}"+Masked+"@")
	s = jwtRE.ReplaceAllString(s, Masked)
	s = tokenRE.ReplaceAllString(s, Masked)
	s = secretPairRE.ReplaceAllStringFunc(s, func(m string) string {
		g := secretPairRE.FindStringSubmatch(m)
		value := g[3]
		if keepValue(value) {
			return m
		}
		return g[1] + g[2] + Masked
	})
	return String(s)
}

func keepValue(v string) bool {
	trimmed := strings.Trim(v, `"'`)
	lower := strings.ToLower(trimmed)
	switch {
	case notSecret[lower], lower == strings.Repeat("*", len(lower)), strings.HasPrefix(lower, Masked):
		return true
	case strings.HasPrefix(trimmed, "${"), strings.HasPrefix(trimmed, "{{"), strings.HasPrefix(trimmed, "#{"),
		strings.HasPrefix(trimmed, "%"), strings.HasPrefix(trimmed, "$"), strings.HasPrefix(trimmed, "<"),
		strings.HasPrefix(trimmed, "["), strings.HasPrefix(trimmed, "("), strings.HasPrefix(trimmed, "{"):
		// A reference, placeholder or code expression.
		return true
	}
	return false
}

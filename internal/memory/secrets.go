package memory

import "regexp"

// secretPatterns match common credential formats. The list is a backstop,
// not a scanner: the prompts already forbid storing secrets, and this
// catches the obvious cases that slip through.
var secretPatterns = []*regexp.Regexp{
	// PEM private keys.
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	// AWS access key IDs.
	regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`),
	// OpenAI, Anthropic, and similar "sk-" keys.
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`),
	// GitHub tokens.
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
	// GitLab personal access tokens.
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`),
	// Slack tokens.
	regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`),
	// Google API keys.
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`),
	// Stripe keys.
	regexp.MustCompile(`\b[rs]k_(live|test)_[A-Za-z0-9]{16,}`),
	// JSON Web Tokens.
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	// Credentials embedded in URLs.
	regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:[^/\s@]{6,}@`),
}

// assignmentPattern matches assignments such as API_KEY=..., "password":
// "...", or token: ...; the value is checked separately so that ordinary
// settings (auth_mode=client_credentials) do not count.
var assignmentPattern = regexp.MustCompile(`(?i)(api[_-]?key|secret|token|passw(?:or)?d|credential)[A-Za-z0-9_-]*["']?\s*[:=]\s*["']?([A-Za-z0-9/+_=-]{16,})`)

// ContainsSecret reports whether s looks like it contains a credential.
func ContainsSecret(s string) bool {
	for _, re := range secretPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	for _, m := range assignmentPattern.FindAllStringSubmatch(s, -1) {
		if looksRandom(m[2]) {
			return true
		}
	}
	return false
}

// looksRandom reports whether a value mixes letters and digits, as keys
// and tokens do and words and identifiers mostly do not.
func looksRandom(v string) bool {
	var letters, digits bool
	for _, r := range v {
		switch {
		case r >= '0' && r <= '9':
			digits = true
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			letters = true
		}
	}
	return letters && digits
}

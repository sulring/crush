package redact

import (
	"path"
	"slices"
	"strings"
)

// secretSuffixes mark environment variable names that usually hold
// credentials.
var secretSuffixes = []string{
	"_KEY", "_APIKEY", "_TOKEN", "_SECRET", "_PASSWORD", "_PASSWD",
	"_CREDENTIALS", "_PAT",
}

// secretInfixes mark credential names anywhere in the name.
var secretInfixes = []string{"API_KEY", "APIKEY", "SECRET", "ACCESS_TOKEN", "AUTH_TOKEN"}

// LooksSecret reports whether an environment variable name looks like it
// holds a credential, e.g. OPENROUTER_API_KEY, GITHUB_TOKEN or
// AWS_SECRET_ACCESS_KEY.
func LooksSecret(name string) bool {
	n := strings.ToUpper(name)
	for _, s := range secretSuffixes {
		if strings.HasSuffix(n, s) {
			return true
		}
	}
	for _, s := range secretInfixes {
		if strings.Contains(n, s) {
			return true
		}
	}
	return false
}

// EnvOptions configures [ScrubEnv].
type EnvOptions struct {
	// Names are removed regardless of their name, e.g. the variables a
	// provider's api_key refers to.
	Names []string
	// Passthrough lists glob patterns (path.Match syntax, e.g. "GH_TOKEN"
	// or "AWS_*") for variables kept even though they look secret. "*"
	// turns scrubbing off.
	Passthrough []string
}

// ScrubEnv returns env without the variables that hold credentials: those
// whose name looks secret, those named in opts.Names, and those whose value
// is a registered secret. Removed values are registered, so they are also
// masked if they turn up in output some other way. It also returns the
// removed names.
func ScrubEnv(env []string, opts EnvOptions) (kept, removed []string) {
	kept = make([]string, 0, len(env))
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		if passthrough(name, opts.Passthrough) {
			kept = append(kept, kv)
			continue
		}
		if LooksSecret(name) || slices.Contains(opts.Names, name) || Contains(value) {
			// Paths are not credentials, and masking them would mangle
			// ordinary output.
			if !strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "~") {
				Register("env "+name, value)
			}
			removed = append(removed, name)
			continue
		}
		kept = append(kept, kv)
	}
	return kept, removed
}

func passthrough(name string, patterns []string) bool {
	for _, p := range patterns {
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}

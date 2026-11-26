package redact

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestString(t *testing.T) {
	reset()
	t.Cleanup(reset)

	require.Equal(t, "no secrets", String("no secrets"))

	Register("openrouter api key", "sk-or-v1-abcdef123456")
	Register("short", "abc") // Too short to mask.
	Register("prefix", "sk-or-v1")

	got := String("key=sk-or-v1-abcdef123456 abc sk-or-v1")
	require.Equal(t, "key=[REDACTED:openrouter api key] abc [REDACTED:prefix]", got,
		"the longest value wins, short values are left alone")
	require.True(t, Contains("x sk-or-v1-abcdef123456"))
	require.False(t, Contains("nothing here"))
}

func TestLooksSecret(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		"OPENROUTER_API_KEY":    true,
		"ANTHROPIC_API_KEY":     true,
		"GITHUB_TOKEN":          true,
		"AWS_SECRET_ACCESS_KEY": true,
		"DB_PASSWORD":           true,
		"openai_apikey":         true,
		"PATH":                  false,
		"HOME":                  false,
		"SSH_AUTH_SOCK":         false,
		"TERM":                  false,
		"GOPATH":                false,
		"AWS_REGION":            false,
	} {
		require.Equal(t, want, LooksSecret(name), name)
	}
}

func TestScrubEnv(t *testing.T) {
	reset()
	t.Cleanup(reset)
	Register("deepseek api key", "ds-literal-from-crushrc")

	env := []string{
		"PATH=/usr/bin",
		"OPENROUTER_API_KEY=sk-or-secret-value",
		"MY_CUSTOM=ds-literal-from-crushrc",
		"PROVIDER_CREDS=plain-looking",
		"GH_TOKEN=ghp_allowedvalue",
		"HOME=/home/u",
	}
	kept, removed := ScrubEnv(env, EnvOptions{
		Names:       []string{"PROVIDER_CREDS"},
		Passthrough: []string{"GH_*"},
	})
	require.Equal(t, []string{"PATH=/usr/bin", "GH_TOKEN=ghp_allowedvalue", "HOME=/home/u"}, kept)
	require.ElementsMatch(t, []string{"OPENROUTER_API_KEY", "MY_CUSTOM", "PROVIDER_CREDS"}, removed)
	require.Equal(t, "[REDACTED:env OPENROUTER_API_KEY]", String("sk-or-secret-value"),
		"removed values are masked too")

	kept, removed = ScrubEnv(env, EnvOptions{Passthrough: []string{"*"}})
	require.Equal(t, env, kept)
	require.Empty(t, removed)
}

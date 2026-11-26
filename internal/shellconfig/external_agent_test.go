package shellconfig

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExternalAgentAdd(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `external_agent add claude
external_agent add mine --command my-agent --args run --args --quiet \
  --prompt-via stdin --write-args --yes --env FOO 'a $b' \
  --description "My agent" --timeout 60
external_agent add gone --command x
external_agent rm gone`)

	agents := result["external_agents"].(map[string]any)
	require.Equal(t, map[string]any{}, agents["claude"], "a bare add enables the preset")
	require.NotContains(t, agents, "gone")
	require.Equal(t, map[string]any{
		"command":     "my-agent",
		"args":        []any{"run", "--quiet"},
		"prompt_via":  "stdin",
		"write_args":  []any{"--yes"},
		"env":         map[string]any{"FOO": "a $b"},
		"description": "My agent",
		"timeout":     float64(60),
	}, agents["mine"])
}

func TestExternalAgentBadPromptVia(t *testing.T) {
	t.Parallel()

	_, err := LoadShellConfig(t.Context(), t.TempDir()+"/crushrc", []byte(`external_agent add x --command x --prompt-via pipe`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "prompt-via")
}

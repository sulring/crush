package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/stretchr/testify/require"
)

type echoTool struct {
	fantasy.AgentTool
	out string
}

func (e echoTool) Info() fantasy.ToolInfo { return fantasy.ToolInfo{Name: "echo"} }

func (e echoTool) Run(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
	resp := fantasy.NewTextResponse(e.out)
	resp.Metadata = `{"output":"` + e.out + `"}`
	return resp, nil
}

func TestRedactingToolMasksCredentials(t *testing.T) {
	redact.Register("testprov api key", "sk-test-redacting-tool-0001")
	tool := wrapToolsWithRedaction([]fantasy.AgentTool{echoTool{out: "key is sk-test-redacting-tool-0001"}}, t.TempDir())[0]

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{Input: `{"command":"env"}`})
	require.NoError(t, err)
	require.Equal(t, "key is [REDACTED:testprov api key]", resp.Content)
	require.NotContains(t, resp.Metadata, "sk-test-redacting-tool-0001")
}

func TestRedactingToolRefusesSecretsFile(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("CRUSH_GLOBAL_DATA", dataDir)
	secrets := filepath.Join(dataDir, "secrets.json")
	require.NoError(t, os.WriteFile(secrets, []byte(`{}`), 0o600))

	tool := wrapToolsWithRedaction([]fantasy.AgentTool{echoTool{out: "ran"}}, dataDir)[0]
	for _, input := range []string{
		`{"file_path":"` + secrets + `"}`,
		`{"file_path":"secrets.json"}`,
		`{"path":"./secrets.json"}`,
	} {
		resp, err := tool.Run(t.Context(), fantasy.ToolCall{Input: input})
		require.NoError(t, err)
		require.True(t, resp.IsError, input)
		require.Contains(t, resp.Content, "credentials file")
	}

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{Input: `{"file_path":"crush.json"}`})
	require.NoError(t, err)
	require.Equal(t, "ran", resp.Content)
}

func TestUnwrapToolFindsMCPTool(t *testing.T) {
	t.Parallel()
	inner := &tools.Tool{}
	wrapped := newHookedTool(redactingTool{AgentTool: inner}, nil)
	require.Same(t, inner, unwrapTool(wrapped))
}

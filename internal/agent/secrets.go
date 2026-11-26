package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"sync"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/redact"
)

// redactingTool keeps credentials away from the model. It refuses calls
// that name the secrets file as their path, and masks known credentials
// in a tool's output. The masking is the backstop behind the secrets file
// and the scrubbed command environment: however a key reaches a tool's
// output (reading a config file, /proc/*/environ, a log), its exact value
// is replaced.
type redactingTool struct {
	fantasy.AgentTool
	workingDir string
}

// pathParams are the tool parameters that name a file or directory.
var pathParams = []string{"file_path", "path", "filePath"}

func (r redactingTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	if r.targetsSecrets(call.Input) {
		return fantasy.NewTextErrorResponse("Access denied: this is Crush's credentials file, which holds API keys and tokens. " +
			"Credentials are managed by the user with `crush secrets` or the API key dialog; never ask them to paste a key here."), nil
	}
	resp, err := r.AgentTool.Run(ctx, call)
	if redact.Len() == 0 {
		return resp, err
	}
	resp.Content = redact.String(resp.Content)
	resp.Metadata = redact.String(resp.Metadata)
	return resp, err
}

func (r redactingTool) targetsSecrets(input string) bool {
	var params map[string]any
	if err := json.Unmarshal([]byte(input), &params); err != nil {
		return false
	}
	for _, k := range pathParams {
		p, ok := params[k].(string)
		if !ok || p == "" {
			continue
		}
		if config.IsSecretsFile(filepathext.SmartJoin(r.workingDir, home.Long(p))) {
			return true
		}
	}
	return false
}

// unwrapTool returns the tool inside the coordinator's decorators
// ([redactingTool], [hookedTool]), so type checks such as "is this an MCP
// tool" see the real tool.
func unwrapTool(t fantasy.AgentTool) fantasy.AgentTool {
	for {
		switch w := t.(type) {
		case redactingTool:
			t = w.AgentTool
		case *hookedTool:
			t = w.inner
		default:
			return t
		}
	}
}

// wrapToolsWithRedaction wraps every tool in a [redactingTool].
func wrapToolsWithRedaction(tools []fantasy.AgentTool, workingDir string) []fantasy.AgentTool {
	out := make([]fantasy.AgentTool, len(tools))
	for i, t := range tools {
		out[i] = redactingTool{AgentTool: t, workingDir: workingDir}
	}
	return out
}

var logScrubbedOnce sync.Once

// agentEnv returns the environment for commands the agent runs: Crush's
// own, minus credentials (see [redact.ScrubEnv]).
func (c *coordinator) agentEnv() []string {
	cfg := c.cfg.Config()
	var passthrough []string
	if cfg.Options != nil {
		passthrough = cfg.Options.ShellEnvPassthrough
	}
	env, removed := redact.ScrubEnv(os.Environ(), redact.EnvOptions{
		Names:       cfg.CredentialEnvNames(),
		Passthrough: passthrough,
	})
	if len(removed) > 0 {
		logScrubbedOnce.Do(func() {
			slog.Info("Removed credential variables from the agent's command environment; allow one with options.shell_env_passthrough",
				"vars", strings.Join(removed, ","))
		})
	}
	return env
}

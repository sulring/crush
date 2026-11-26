package config

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func installed(names ...string) func(string) (string, error) {
	return func(cmd string) (string, error) {
		for _, n := range names {
			if n == cmd {
				return "/usr/bin/" + cmd, nil
			}
		}
		return "", errors.New("not found")
	}
}

func TestExternalAgentsPresetMerge(t *testing.T) {
	t.Parallel()

	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{"external_agents": {
		"claude": {},
		"codex": {"args": ["exec", "--skip-git-repo-check"], "timeout": 0, "env": {"A": "1"}},
		"gemini": {"disabled": true},
		"custom": {"command": "my-agent", "prompt_via": "stdin", "description": "Mine"}
	}}`), &cfg))
	require.NoError(t, cfg.ValidateExternalAgents())

	agents := cfg.ExternalAgents.Resolve(installed("claude", "codex", "gemini", "my-agent"))
	require.Len(t, agents, 3, "disabled agents are left out")

	claude := agents[0]
	require.Equal(t, "claude", claude.Name)
	require.Equal(t, "claude", claude.Command)
	require.Equal(t, []string{"-p", "--output-format", "text"}, claude.Args)
	require.Equal(t, []string{"--permission-mode", "plan"}, claude.ReadArgs)
	require.Equal(t, []string{"--permission-mode", "acceptEdits"}, claude.WriteArgs)
	require.Equal(t, PromptViaArg, claude.PromptVia)
	require.Equal(t, DefaultExternalAgentTimeout, claude.Timeout)
	require.NotEmpty(t, claude.Description)

	codex := agents[1]
	require.Equal(t, "codex", codex.Name)
	require.Equal(t, []string{"exec", "--skip-git-repo-check"}, codex.Args, "user args replace the preset's")
	require.Equal(t, []string{"--sandbox", "read-only"}, codex.ReadArgs, "unset fields keep the preset")
	require.Zero(t, codex.Timeout, "timeout 0 means no limit")
	require.Equal(t, map[string]string{"A": "1"}, codex.Env)

	custom := agents[2]
	require.Equal(t, "custom", custom.Name)
	require.Equal(t, PromptViaStdin, custom.PromptVia)
	require.Equal(t, "Mine", custom.Description)
}

func TestExternalAgentsRequireInstalledCommand(t *testing.T) {
	t.Parallel()

	agents := ExternalAgents{"claude": {}, "codex": {}}.Resolve(installed("codex"))
	require.Len(t, agents, 1)
	require.Equal(t, "codex", agents[0].Name)

	require.Empty(t, ExternalAgents{}.Resolve(installed("claude")), "presets are opt-in")
}

func TestExternalAgentsValidate(t *testing.T) {
	t.Parallel()

	neg := -1
	for name, agents := range map[string]ExternalAgents{
		"no command":     {"custom": {}},
		"bad prompt_via": {"claude": {PromptVia: "pipe"}},
		"bad name":       {"a b": {Command: "x"}},
		"bad timeout":    {"claude": {Timeout: &neg}},
		"bad env":        {"claude": {Env: map[string]string{"A-B": "1"}}},
	} {
		cfg := Config{ExternalAgents: agents}
		require.Error(t, cfg.ValidateExternalAgents(), name)
		require.Empty(t, agents.Resolve(installed("x", "claude")), name)
	}
}

func TestExternalAgentArgv(t *testing.T) {
	t.Parallel()

	a := ExternalAgent{
		Command:   "agent",
		Args:      []string{"run"},
		ReadArgs:  []string{"--ro"},
		WriteArgs: []string{"--rw"},
		PromptVia: PromptViaArg,
		Timeout:   time.Minute,
	}
	require.Equal(t, []string{"agent", "run", "--ro", "do it"}, a.Argv("read", "do it"))
	require.Equal(t, []string{"agent", "run", "--rw", "do it"}, a.Argv("write", "do it"))

	a.PromptVia = PromptViaStdin
	require.Equal(t, []string{"agent", "run", "--ro"}, a.Argv("read", "do it"), "a stdin prompt is not an argument")
	require.Equal(t, []string{"agent", "run", "--rw"}, a.Argv("write", "do it"))
}

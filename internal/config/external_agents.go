package config

import (
	"fmt"
	"log/slog"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Ways an external agent can receive its prompt.
const (
	// PromptViaArg appends the prompt as the command's last argument.
	PromptViaArg = "arg"
	// PromptViaStdin feeds the prompt to the command on standard input.
	PromptViaStdin = "stdin"
)

// DefaultExternalAgentTimeout bounds an external agent run when its config
// does not say otherwise.
const DefaultExternalAgentTimeout = 30 * time.Minute

// ExternalAgentConfig describes an external agent CLI, such as Claude Code
// or Codex, that the main agent can delegate tasks to as it does to its own
// subagents.
type ExternalAgentConfig struct {
	Command   string            `json:"command,omitempty" jsonschema:"description=Command that runs the agent non-interactively. Defaults to the preset's command for claude\\, codex and gemini,example=claude"`
	Args      []string          `json:"args,omitempty" jsonschema:"description=Arguments always passed to the command. Replaces the preset's arguments when set,example=-p"`
	PromptVia string            `json:"prompt_via,omitempty" jsonschema:"description=How the prompt reaches the command: appended as the last argument or written to stdin,enum=arg,enum=stdin,default=arg"`
	ReadArgs  []string          `json:"read_args,omitempty" jsonschema:"description=Extra arguments for read-only tasks. Replaces the preset's read arguments when set"`
	WriteArgs []string          `json:"write_args,omitempty" jsonschema:"description=Extra arguments for tasks that may edit files. Replaces the preset's write arguments when set"`
	Env       map[string]string `json:"env,omitempty" jsonschema:"description=Environment variables set for the command. Values are used literally"`
	// Description tells the model what this agent is good at.
	Description string `json:"description,omitempty" jsonschema:"description=What this agent is good at; shown to the model when it picks an agent"`
	// Timeout is in seconds; nil uses DefaultExternalAgentTimeout and 0
	// means no limit.
	Timeout  *int `json:"timeout,omitempty" jsonschema:"description=Seconds a run may take before it is killed; 0 means no limit,default=1800,example=600"`
	Disabled bool `json:"disabled,omitempty" jsonschema:"description=Whether this external agent is disabled,default=false"`
}

// ExternalAgents maps an agent name to its config.
type ExternalAgents map[string]ExternalAgentConfig

// externalAgentPresets are the defaults for well-known agent CLIs. A preset
// is only used when the user lists its name under external_agents, and its
// fields fill whatever the user's entry leaves unset.
var externalAgentPresets = map[string]ExternalAgentConfig{
	"claude": {
		Command:     "claude",
		Args:        []string{"-p", "--output-format", "text"},
		ReadArgs:    []string{"--permission-mode", "plan"},
		WriteArgs:   []string{"--permission-mode", "acceptEdits"},
		Description: "Claude Code, Anthropic's coding agent CLI.",
	},
	"codex": {
		Command:     "codex",
		Args:        []string{"exec"},
		ReadArgs:    []string{"--sandbox", "read-only"},
		WriteArgs:   []string{"--sandbox", "workspace-write"},
		Description: "Codex, OpenAI's coding agent CLI.",
	},
	"gemini": {
		Command:     "gemini",
		Args:        []string{"--output-format", "text"},
		ReadArgs:    []string{"--approval-mode", "default"},
		WriteArgs:   []string{"--approval-mode", "auto_edit"},
		Description: "Gemini CLI, Google's coding agent CLI.",
	},
}

// ExternalAgentPreset returns the built-in preset for name, if there is one.
func ExternalAgentPreset(name string) (ExternalAgentConfig, bool) {
	p, ok := externalAgentPresets[name]
	return p, ok
}

// externalAgentName is what an external agent may be called: it names the
// agent to the model and keys its permission grants.
var externalAgentName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// ExternalAgent is an external agent with its preset applied, ready to run.
type ExternalAgent struct {
	Name        string
	Command     string
	Args        []string
	PromptVia   string
	ReadArgs    []string
	WriteArgs   []string
	Env         map[string]string
	Description string
	// Timeout is 0 when runs have no time limit.
	Timeout time.Duration
}

// withPreset fills the fields cfg leaves unset from the preset for name.
func (cfg ExternalAgentConfig) withPreset(name string) ExternalAgentConfig {
	preset, ok := externalAgentPresets[name]
	if !ok {
		return cfg
	}
	if cfg.Command == "" {
		cfg.Command = preset.Command
	}
	if cfg.Args == nil {
		cfg.Args = slices.Clone(preset.Args)
	}
	if cfg.ReadArgs == nil {
		cfg.ReadArgs = slices.Clone(preset.ReadArgs)
	}
	if cfg.WriteArgs == nil {
		cfg.WriteArgs = slices.Clone(preset.WriteArgs)
	}
	if cfg.PromptVia == "" {
		cfg.PromptVia = preset.PromptVia
	}
	if cfg.Description == "" {
		cfg.Description = preset.Description
	}
	if cfg.Timeout == nil {
		cfg.Timeout = preset.Timeout
	}
	if len(preset.Env) > 0 {
		env := maps.Clone(preset.Env)
		maps.Copy(env, cfg.Env)
		cfg.Env = env
	}
	return cfg
}

// validate reports what is wrong with an entry once its preset is applied.
func (cfg ExternalAgentConfig) validate(name string) error {
	if !externalAgentName.MatchString(name) {
		return fmt.Errorf("external agent %q: name may only contain letters, digits, '.', '_' and '-'", name)
	}
	if strings.TrimSpace(cfg.Command) == "" {
		return fmt.Errorf("external agent %q: command is required", name)
	}
	switch cfg.PromptVia {
	case "", PromptViaArg, PromptViaStdin:
	default:
		return fmt.Errorf("external agent %q: prompt_via must be %q or %q", name, PromptViaArg, PromptViaStdin)
	}
	if cfg.Timeout != nil && *cfg.Timeout < 0 {
		return fmt.Errorf("external agent %q: timeout must not be negative", name)
	}
	for key := range cfg.Env {
		if !envName.MatchString(key) {
			return fmt.Errorf("external agent %q: invalid env name %q", name, key)
		}
	}
	return nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidateExternalAgents checks every configured external agent, enabled or
// not, with its preset applied.
func (c *Config) ValidateExternalAgents() error {
	for _, name := range slices.Sorted(maps.Keys(c.ExternalAgents)) {
		if err := c.ExternalAgents[name].withPreset(name).validate(name); err != nil {
			return err
		}
	}
	return nil
}

// Resolve returns the enabled external agents whose command is installed,
// sorted by name, with presets applied. lookPath finds a command the way
// exec.LookPath does; nil uses exec.LookPath.
func (a ExternalAgents) Resolve(lookPath func(string) (string, error)) []ExternalAgent {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	var agents []ExternalAgent
	for _, name := range slices.Sorted(maps.Keys(a)) {
		cfg := a[name].withPreset(name)
		if cfg.Disabled {
			continue
		}
		if err := cfg.validate(name); err != nil {
			slog.Warn("Skipping invalid external agent", "name", name, "error", err)
			continue
		}
		if _, err := lookPath(cfg.Command); err != nil {
			slog.Debug("Skipping external agent whose command is not installed", "name", name, "command", cfg.Command)
			continue
		}
		timeout := DefaultExternalAgentTimeout
		if cfg.Timeout != nil {
			timeout = time.Duration(*cfg.Timeout) * time.Second
		}
		promptVia := cfg.PromptVia
		if promptVia == "" {
			promptVia = PromptViaArg
		}
		agents = append(agents, ExternalAgent{
			Name:        name,
			Command:     cfg.Command,
			Args:        cfg.Args,
			PromptVia:   promptVia,
			ReadArgs:    cfg.ReadArgs,
			WriteArgs:   cfg.WriteArgs,
			Env:         cfg.Env,
			Description: strings.TrimSpace(cfg.Description),
			Timeout:     timeout,
		})
	}
	return agents
}

// Argv returns the command and arguments for a run with the given access
// ("read" or "write"). The prompt is the last argument when it is passed as
// one; otherwise the caller feeds it on stdin.
func (a ExternalAgent) Argv(access, prompt string) []string {
	argv := append([]string{a.Command}, a.Args...)
	if access == "write" {
		argv = append(argv, a.WriteArgs...)
	} else {
		argv = append(argv, a.ReadArgs...)
	}
	if a.PromptVia != PromptViaStdin {
		argv = append(argv, prompt)
	}
	return argv
}

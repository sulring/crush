package config

import (
	"os"
	"path/filepath"

	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/shell"
)

// SandboxOptions configures the opt-in bubblewrap sandbox for commands the
// agent runs. See docs/sandbox.md.
type SandboxOptions struct {
	Enabled       bool     `json:"enabled,omitempty" jsonschema:"description=Run every command the agent executes inside a bubblewrap (bwrap) sandbox that can only write to the working directory and the writable paths. Linux only; when bwrap is unavailable commands run unsandboxed with a warning.,default=false"`
	Network       *bool    `json:"network,omitempty" jsonschema:"description=Allow sandboxed commands to use the network. When false they get an isolated network namespace with only loopback.,default=true"`
	WritablePaths []string `json:"writable_paths,omitempty" jsonschema:"description=Extra paths sandboxed commands may write to\\, besides the working directory\\, /tmp and the common build and package caches. ~ and $VAR are expanded; relative paths are resolved against the working directory.,example=~/.gradle,example=$HOME/.m2"`
	ReadOnlyPaths []string `json:"read_only_paths,omitempty" jsonschema:"description=Paths kept read-only even inside a writable path\\, e.g. to protect .git/hooks or .env in the project. ~ and $VAR are expanded; relative paths are resolved against the working directory.,example=.git/hooks"`
}

// IsEnabled reports whether the sandbox is turned on.
func (s *SandboxOptions) IsEnabled() bool {
	return s != nil && s.Enabled
}

// NetworkAllowed reports whether sandboxed commands may use the network.
// It defaults to true.
func (s *SandboxOptions) NetworkAllowed() bool {
	return s == nil || s.Network == nil || *s.Network
}

// ShellOptions converts the configuration into the shell package's
// options, expanding ~ and environment variables and resolving relative
// paths against workingDir.
func (s *SandboxOptions) ShellOptions(workingDir string) shell.SandboxOptions {
	if s == nil {
		return shell.SandboxOptions{Network: true}
	}
	return shell.SandboxOptions{
		Network:       s.NetworkAllowed(),
		WritablePaths: expandSandboxPaths(s.WritablePaths, workingDir),
		ReadOnlyPaths: expandSandboxPaths(s.ReadOnlyPaths, workingDir),
		// Commands in the sandbox never see the credentials file.
		HiddenPaths: []string{GlobalSecrets()},
	}
}

// NewSandbox builds the sandbox for workingDir from the configuration. It
// returns nil and no error when the sandbox is disabled, and nil with an
// error wrapping [shell.ErrSandboxUnavailable] when it is enabled but
// cannot run here; callers then run commands unsandboxed and tell the
// user.
func (s *SandboxOptions) NewSandbox(workingDir string) (*shell.Sandbox, error) {
	if !s.IsEnabled() {
		return nil, nil
	}
	// Hidden paths must exist to be covered, so make sure the credentials
	// file does even before the first key is stored.
	ensureSecretsFile()
	return shell.NewSandbox(workingDir, s.ShellOptions(workingDir))
}

func expandSandboxPaths(paths []string, workingDir string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = os.ExpandEnv(home.Long(p))
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(workingDir, p)
		}
		out = append(out, filepath.Clean(p))
	}
	return out
}

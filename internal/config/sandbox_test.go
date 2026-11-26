package config

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/charmbracelet/crush/internal/home"
	"github.com/stretchr/testify/require"
)

func TestSandboxOptions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Paths in this test are Unix paths")
	}
	t.Setenv("CRUSH_SANDBOX_TEST_DIR", "/opt/cache")

	var opts Options
	require.NoError(t, json.Unmarshal([]byte(`{
		"sandbox": {
			"enabled": true,
			"network": false,
			"writable_paths": ["~/.gradle", "$CRUSH_SANDBOX_TEST_DIR/x", "build"],
			"read_only_paths": [".git/hooks"]
		}
	}`), &opts))

	require.True(t, opts.Sandbox.IsEnabled())
	require.False(t, opts.Sandbox.NetworkAllowed())

	got := opts.Sandbox.ShellOptions("/work")
	require.False(t, got.Network)
	require.Equal(t, []string{
		filepath.Join(home.Dir(), ".gradle"),
		"/opt/cache/x",
		"/work/build",
	}, got.WritablePaths)
	require.Equal(t, []string{"/work/.git/hooks"}, got.ReadOnlyPaths)
}

func TestSandboxOptionsDefaults(t *testing.T) {
	t.Parallel()

	var nilOpts *SandboxOptions
	require.False(t, nilOpts.IsEnabled())
	require.True(t, nilOpts.NetworkAllowed())
	require.True(t, (&SandboxOptions{Enabled: true}).NetworkAllowed())

	sb, err := nilOpts.NewSandbox(t.TempDir())
	require.NoError(t, err)
	require.Nil(t, sb)
}

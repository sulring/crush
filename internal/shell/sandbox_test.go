package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBwrapArgs(t *testing.T) {
	t.Parallel()

	t.Run("minimal", func(t *testing.T) {
		t.Parallel()
		got := bwrapArgs(SandboxOptions{Network: true}, "/work", "/work/sub", []string{"/usr/bin/ls", "-la"})
		require.Equal(t, []string{
			"--ro-bind", "/", "/",
			"--dev", "/dev",
			"--proc", "/proc",
			"--bind", "/work", "/work",
			"--unshare-pid",
			"--die-with-parent",
			"--chdir", "/work/sub",
			"--", "/usr/bin/ls", "-la",
		}, got)
	})

	t.Run("network off unshares the network namespace", func(t *testing.T) {
		t.Parallel()
		got := bwrapArgs(SandboxOptions{Network: false}, "/work", "/work", []string{"true"})
		require.Contains(t, got, "--unshare-net")
		require.Less(t, slices.Index(got, "--unshare-net"), slices.Index(got, "--"))
	})

	t.Run("network on keeps the host network", func(t *testing.T) {
		t.Parallel()
		got := bwrapArgs(SandboxOptions{Network: true}, "/work", "/work", []string{"true"})
		require.NotContains(t, got, "--unshare-net")
	})

	t.Run("never starts a new session", func(t *testing.T) {
		t.Parallel()
		got := bwrapArgs(SandboxOptions{}, "/work", "/work", []string{"true"})
		require.NotContains(t, got, "--new-session")
	})

	t.Run("mount order: writable, then read-only, then hidden", func(t *testing.T) {
		t.Parallel()
		opts := SandboxOptions{
			Network:       true,
			WritablePaths: []string{"/work", "/tmp", "/home/u/.cache"},
			ReadOnlyPaths: []string{"/work/.git/hooks"},
			HiddenPaths:   []string{"/run/user/1000/bus"},
		}
		got := bwrapArgs(opts, "/work", "/work", []string{"sh", "-c", "--bind"})
		require.Equal(t, []string{
			"--ro-bind", "/", "/",
			"--dev", "/dev",
			"--proc", "/proc",
			"--bind", "/work", "/work",
			"--bind-try", "/tmp", "/tmp",
			"--bind-try", "/home/u/.cache", "/home/u/.cache",
			"--ro-bind-try", "/work/.git/hooks", "/work/.git/hooks",
			"--ro-bind", "/dev/null", "/run/user/1000/bus",
			"--unshare-pid",
			"--die-with-parent",
			"--chdir", "/work",
			"--", "sh", "-c", "--bind",
		}, got)
	})

	t.Run("empty cwd omits chdir", func(t *testing.T) {
		t.Parallel()
		got := bwrapArgs(SandboxOptions{}, "/work", "", []string{"true"})
		require.NotContains(t, got, "--chdir")
	})
}

func TestSandboxAllowsWrite(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	work := filepath.Join(root, "work")
	extra := filepath.Join(root, "extra")
	outside := filepath.Join(root, "outside")
	for _, d := range []string{work, extra, outside, filepath.Join(work, ".git", "hooks")} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	sb := &Sandbox{workDir: work, opts: SandboxOptions{
		WritablePaths: []string{extra},
		ReadOnlyPaths: []string{filepath.Join(work, ".git", "hooks")},
	}}

	require.True(t, sb.AllowsWrite(filepath.Join(work, "main.go")))
	require.True(t, sb.AllowsWrite(filepath.Join(work, "new", "dir", "file")))
	require.True(t, sb.AllowsWrite(filepath.Join(extra, "x")))
	require.True(t, sb.AllowsWrite(work))
	require.False(t, sb.AllowsWrite(filepath.Join(outside, "x")))
	require.False(t, sb.AllowsWrite(root+"/work-sibling/x"))
	require.False(t, sb.AllowsWrite(filepath.Join(work, "..", "outside", "x")))
	require.False(t, sb.AllowsWrite(filepath.Join(work, ".git", "hooks", "pre-commit")))

	if runtime.GOOS != "windows" {
		// A symlink inside the project is judged by its target.
		require.NoError(t, os.Symlink(outside, filepath.Join(work, "link")))
		require.False(t, sb.AllowsWrite(filepath.Join(work, "link", "x")))
	}

	var nilSandbox *Sandbox
	require.True(t, nilSandbox.AllowsWrite("/anywhere"))
}

func TestDefaultSandboxWritablePaths(t *testing.T) {
	t.Setenv("GOCACHE", "/custom/gocache")
	t.Setenv("TMPDIR", "relative-is-dropped")
	paths := DefaultSandboxWritablePaths()
	require.Contains(t, paths, "/tmp")
	require.Contains(t, paths, "/custom/gocache")
	require.NotContains(t, paths, "relative-is-dropped")
	for _, p := range paths {
		require.True(t, filepath.IsAbs(p), p)
	}
}

func TestSandboxWriteExempt(t *testing.T) {
	t.Parallel()
	require.True(t, sandboxWriteExempt("/dev/null"))
	require.True(t, sandboxWriteExempt("/dev/fd/3"))
	require.False(t, sandboxWriteExempt("/dev/sda"))
	require.False(t, sandboxWriteExempt("/etc/passwd"))
}

func TestCompactPaths(t *testing.T) {
	t.Parallel()
	require.Equal(t,
		[]string{"/a", "/b"},
		compactPaths([]string{"/a/", "", "rel", "/b", "/a"}),
	)
}

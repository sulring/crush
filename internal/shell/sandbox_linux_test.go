package shell

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// sandboxDialEnv, when set, turns the test binary into a helper that dials
// the given TCP address and exits 0 on success or 3 on failure. The
// network tests run it inside the sandbox, so they need no curl or bash.
const sandboxDialEnv = "CRUSH_SANDBOX_TEST_DIAL"

func TestSandboxHelperDial(t *testing.T) {
	addr := os.Getenv(sandboxDialEnv)
	if addr == "" {
		t.Skip("helper process only")
	}
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		os.Exit(3)
	}
	conn.Close()
	os.Exit(0)
}

// testSandbox returns a sandbox that can write only to its working
// directory, or skips the test when bubblewrap cannot run here.
func testSandbox(t *testing.T, network bool) (*Sandbox, string) {
	t.Helper()
	bwrap, err := findBwrap()
	if err != nil {
		t.Skipf("Sandbox not available: %v", err)
	}
	work := t.TempDir()
	return &Sandbox{bwrap: bwrap, workDir: work, opts: SandboxOptions{Network: network}}, work
}

func sandboxShell(sb *Sandbox, env ...string) *Shell {
	return NewShell(&Options{
		WorkingDir: sb.workDir,
		Sandbox:    sb,
		Env:        append(os.Environ(), env...),
		Coreutils:  CoreutilsTurtle,
	})
}

func TestSandboxIntegration_Writes(t *testing.T) {
	t.Parallel()
	sb, work := testSandbox(t, true)
	outside := t.TempDir()
	sh := sandboxShell(sb)
	ctx := t.Context()

	// External programs may write inside the working directory. touch is
	// a core utility, so this also checks Turtle is bypassed: the real
	// binary runs inside the sandbox.
	_, stderr, err := sh.Exec(ctx, "touch inside && sh -c 'echo hi > inside2'")
	require.NoError(t, err, stderr)
	require.FileExists(t, filepath.Join(work, "inside"))
	require.FileExists(t, filepath.Join(work, "inside2"))

	// ...and nowhere else.
	target := filepath.Join(outside, "nope")
	_, stderr, err = sh.Exec(ctx, "touch "+target)
	require.Error(t, err)
	require.Contains(t, stderr, "Read-only file system")
	require.NoFileExists(t, target)

	_, _, err = sh.Exec(ctx, "sh -c 'echo hi > "+target+"'")
	require.Error(t, err)
	require.NoFileExists(t, target)

	// Redirections are opened by the interpreter itself, in-process.
	_, _, err = sh.Exec(ctx, "echo hi > "+target)
	require.Error(t, err)
	require.NoFileExists(t, target)
	_, _, err = sh.Exec(ctx, "echo hi > ok.txt && echo hi > /dev/null")
	require.NoError(t, err)

	// A shebang script's interpreter runs in the sandbox too.
	script := filepath.Join(work, "script.sh")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\necho hi > "+target+"\n"), 0o755))
	_, _, err = sh.Exec(ctx, "./script.sh")
	require.Error(t, err)
	require.NoFileExists(t, target)

	// Exit codes pass through bwrap.
	_, _, err = sh.Exec(ctx, "sh -c 'exit 7'")
	require.Equal(t, 7, ExitCode(err))
}

func TestSandboxIntegration_HomeIsReadOnly(t *testing.T) {
	t.Parallel()
	if _, err := findBwrap(); err != nil {
		t.Skipf("Sandbox not available: %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("No home directory")
	}
	sb, err := NewSandbox(t.TempDir(), SandboxOptions{Network: true})
	require.NoError(t, err)
	if sb.AllowsWrite(home) {
		t.Skip("Home is inside a default writable path")
	}

	target := filepath.Join(home, ".crush-sandbox-test-"+filepath.Base(t.TempDir()))
	t.Cleanup(func() { os.Remove(target) })
	_, stderr, err := sandboxShell(sb).Exec(t.Context(), "touch "+target)
	require.Error(t, err)
	require.Contains(t, stderr, "Read-only file system")
	require.NoFileExists(t, target)
}

func TestSandboxIntegration_Network(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()

	bin, err := os.Executable()
	require.NoError(t, err)
	cmd := "'" + bin + "' -test.run='^TestSandboxHelperDial$'"
	env := sandboxDialEnv + "=" + ln.Addr().String()

	t.Run("allowed", func(t *testing.T) {
		t.Parallel()
		sb, _ := testSandbox(t, true)
		_, stderr, err := sandboxShell(sb, env).Exec(t.Context(), cmd)
		require.NoError(t, err, stderr)
	})

	t.Run("blocked", func(t *testing.T) {
		t.Parallel()
		sb, _ := testSandbox(t, false)
		_, _, err := sandboxShell(sb, env).Exec(t.Context(), cmd)
		require.Equal(t, 3, ExitCode(err))
	})
}

func TestSandboxIntegration_CancelKillsSandboxedProcess(t *testing.T) {
	t.Parallel()
	sb, _ := testSandbox(t, true)

	// A distinctive duration lets us find the sleep in /proc afterwards.
	const marker = "987.654"
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, _, err := sandboxShell(sb).Exec(ctx, "sleep "+marker)
		done <- err
	}()

	require.Eventually(t, func() bool { return sleepRunning(marker) }, 5*time.Second, 20*time.Millisecond)
	start := time.Now()
	cancel()

	select {
	case err := <-done:
		require.Error(t, err)
		// sleep dies on SIGINT; the shell must not then sit out the
		// SIGKILL escalation waiting on bwrap's short-lived zombies.
		require.Less(t, time.Since(start), defaultKillTimeout)
	case <-time.After(10 * time.Second):
		t.Fatal("Sandboxed command did not stop after cancel")
	}
	require.Eventually(t, func() bool { return !sleepRunning(marker) }, 5*time.Second, 20*time.Millisecond)
}

func TestSandboxIntegration_BackgroundKill(t *testing.T) {
	t.Parallel()
	sb, work := testSandbox(t, true)

	const marker = "876.543"
	m := newBackgroundShellManager()
	bg, err := m.Start(t.Context(), nil, work, nil, CoreutilsTurtle, sb, "sh -c 'sleep "+marker+"'", "", 10)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return sleepRunning(marker) }, 5*time.Second, 20*time.Millisecond)

	require.NoError(t, m.Kill(t.Context(), bg.ID))
	require.Eventually(t, func() bool { return !sleepRunning(marker) }, 5*time.Second, 20*time.Millisecond)
}

// sleepRunning reports whether a `sleep <marker>` process is alive.
func sleepRunning(marker string) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		if len(args) == 2 && filepath.Base(args[0]) == "sleep" && args[1] == marker {
			// Zombies keep their cmdline empty, so this is a live one.
			return true
		}
	}
	return false
}

func TestSandboxIntegration_GitWorktreeCommonDir(t *testing.T) {
	t.Parallel()
	if _, err := findBwrap(); err != nil {
		t.Skipf("Sandbox not available: %v", err)
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	wt := filepath.Join(t.TempDir(), "wt")
	git := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git(repo, "init", "-q")
	git(repo, "-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "init")
	git(repo, "worktree", "add", "-q", wt)

	sb, err := NewSandbox(wt, SandboxOptions{Network: true})
	require.NoError(t, err)
	common, err := filepath.EvalSymlinks(filepath.Join(repo, ".git"))
	require.NoError(t, err)
	require.Contains(t, sb.WritablePaths(), common)
}

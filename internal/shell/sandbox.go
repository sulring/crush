package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"mvdan.cc/sh/v3/interp"
)

// ErrSandboxUnavailable is returned by [NewSandbox] when the sandbox was
// asked for but cannot be provided on this machine.
var ErrSandboxUnavailable = errors.New("sandbox unavailable")

// SandboxOptions configures the bubblewrap sandbox. Paths must be absolute
// and already expanded (no ~ or $VAR).
type SandboxOptions struct {
	// Network allows network access. When false the sandbox runs in its
	// own network namespace with only a loopback interface.
	Network bool
	// WritablePaths are bound read-write in addition to the working
	// directory and the default writable paths. Missing paths are skipped.
	WritablePaths []string
	// ReadOnlyPaths are bound read-only after every writable path, so
	// they can protect a subtree of a writable path (e.g. .git/hooks).
	// Missing paths are skipped.
	ReadOnlyPaths []string
	// HiddenPaths are covered with /dev/null. They must exist; they are
	// used to hide sockets such as the D-Bus session bus that would
	// otherwise let a sandboxed command start processes outside it.
	HiddenPaths []string
}

// Sandbox wraps the external commands a shell runs in bubblewrap so they
// can only write to the working directory and an explicit list of paths.
// A nil *Sandbox means commands run unsandboxed.
type Sandbox struct {
	bwrap   string
	workDir string
	opts    SandboxOptions
}

// NewSandbox returns a sandbox rooted at workDir. The returned sandbox
// writes to workDir, the [DefaultSandboxWritablePaths], and
// opts.WritablePaths. It returns an error wrapping [ErrSandboxUnavailable]
// when not on Linux, when bwrap is not on PATH, or when bwrap cannot create
// namespaces on this machine (e.g. unprivileged user namespaces are off).
func NewSandbox(workDir string, opts SandboxOptions) (*Sandbox, error) {
	bwrap, err := findBwrap()
	if err != nil {
		return nil, err
	}

	workDir = filepath.Clean(workDir)
	writable := DefaultSandboxWritablePaths()
	if dir := gitCommonDir(workDir); dir != "" && !pathWithin(dir, workDir) {
		// A git worktree keeps its objects and refs in the main
		// repository's .git directory; without it commits fail.
		writable = append(writable, dir)
	}
	writable = append(writable, opts.WritablePaths...)
	// bwrap refuses to mount onto a symlink, and ~/.cache and friends
	// are often symlinks, so every mount point is resolved first.
	opts.WritablePaths = resolvePaths(writable)
	opts.ReadOnlyPaths = resolvePaths(opts.ReadOnlyPaths)

	hidden := slices.Clone(opts.HiddenPaths)
	hidden = append(hidden, defaultHiddenSockets()...)
	opts.HiddenPaths = nil
	for _, p := range resolvePaths(hidden) {
		if _, err := os.Lstat(p); err == nil {
			opts.HiddenPaths = append(opts.HiddenPaths, p)
		}
	}

	return &Sandbox{bwrap: bwrap, workDir: resolvePath(workDir), opts: opts}, nil
}

// WorkingDir returns the directory the sandbox binds read-write.
func (s *Sandbox) WorkingDir() string { return s.workDir }

// Network reports whether sandboxed commands may use the network.
func (s *Sandbox) Network() bool { return s.opts.Network }

// WritablePaths returns every path the sandbox binds read-write, the
// working directory first.
func (s *Sandbox) WritablePaths() []string {
	return append([]string{s.workDir}, s.opts.WritablePaths...)
}

// ReadOnlyPaths returns the paths re-bound read-only.
func (s *Sandbox) ReadOnlyPaths() []string { return slices.Clone(s.opts.ReadOnlyPaths) }

// AllowsWrite reports whether path lies within a writable path and outside
// every read-only path. Symlinks in path are resolved first, so a link
// inside the project that points elsewhere is judged by its target.
func (s *Sandbox) AllowsWrite(path string) bool {
	if s == nil {
		return true
	}
	path = resolvePath(path)
	for _, ro := range s.opts.ReadOnlyPaths {
		if pathWithin(path, resolvePath(ro)) {
			return false
		}
	}
	for _, w := range s.WritablePaths() {
		if pathWithin(path, resolvePath(w)) {
			return true
		}
	}
	return false
}

// command returns the program and argv that run argv inside the sandbox
// with cwd as the working directory.
func (s *Sandbox) command(cwd string, argv []string) (string, []string) {
	return s.bwrap, append([]string{s.bwrap}, bwrapArgs(s.opts, s.workDir, cwd, argv)...)
}

// DefaultSandboxWritablePaths returns the paths the sandbox binds
// read-write besides the working directory. They are the shared temporary
// directory (file tools read back what commands leave there) and the
// common build and package caches. Paths that do not exist are skipped
// when the sandbox starts.
func DefaultSandboxWritablePaths() []string {
	paths := []string{"/tmp"}
	if tmp := os.Getenv("TMPDIR"); tmp != "" {
		paths = append(paths, tmp)
	}
	home, _ := os.UserHomeDir()
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache == "" && home != "" {
		cache = filepath.Join(home, ".cache")
	}
	if cache != "" {
		paths = append(paths, cache)
	}
	for _, key := range []string{"GOCACHE", "GOMODCACHE"} {
		if v := os.Getenv(key); v != "" {
			paths = append(paths, v)
		}
	}
	if home != "" {
		gopath := os.Getenv("GOPATH")
		if gopath == "" {
			gopath = filepath.Join(home, "go")
		}
		paths = append(paths,
			filepath.Join(gopath, "pkg", "mod"),
			filepath.Join(home, ".npm"),
			filepath.Join(home, ".cargo", "registry"),
		)
	}
	var out []string
	for _, p := range paths {
		if filepath.IsAbs(p) {
			out = append(out, filepath.Clean(p))
		}
	}
	return out
}

// defaultHiddenSockets lists sockets that would let a sandboxed command run
// code outside the sandbox: the D-Bus session bus (systemd-run --user) and
// the Docker and Podman API sockets.
func defaultHiddenSockets() []string {
	paths := []string{
		"/var/run/docker.sock",
		"/run/docker.sock",
	}
	if addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); addr != "" {
		for part := range strings.SplitSeq(addr, ";") {
			if p, ok := strings.CutPrefix(part, "unix:path="); ok {
				if i := strings.IndexByte(p, ','); i >= 0 {
					p = p[:i]
				}
				paths = append(paths, p)
			}
		}
	}
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		runtimeDir = filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	}
	paths = append(paths,
		filepath.Join(runtimeDir, "bus"),
		filepath.Join(runtimeDir, "docker.sock"),
		filepath.Join(runtimeDir, "podman", "podman.sock"),
	)
	return paths
}

// bwrapArgs builds the bubblewrap arguments (without the bwrap program
// itself) that run argv in cwd. The whole filesystem is mounted read-only,
// then workDir and opts.WritablePaths are bound read-write, then
// opts.ReadOnlyPaths are bound read-only on top of those, and finally
// opts.HiddenPaths are covered with /dev/null.
//
// It deliberately omits --new-session: the shell already starts bwrap in a
// session of its own with no controlling terminal (which is what
// --new-session protects against), and a further setsid inside the sandbox
// would move the command out of the process group that cancellation kills.
// --unshare-pid keeps the command from seeing or signalling processes
// outside the sandbox, and from reaching their filesystems through
// /proc/PID/root.
func bwrapArgs(opts SandboxOptions, workDir, cwd string, argv []string) []string {
	args := []string{
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--bind", workDir, workDir,
	}
	for _, p := range opts.WritablePaths {
		if p == workDir {
			continue
		}
		args = append(args, "--bind-try", p, p)
	}
	for _, p := range opts.ReadOnlyPaths {
		args = append(args, "--ro-bind-try", p, p)
	}
	for _, p := range opts.HiddenPaths {
		args = append(args, "--ro-bind", "/dev/null", p)
	}
	args = append(args, "--unshare-pid")
	if !opts.Network {
		args = append(args, "--unshare-net")
	}
	args = append(args, "--die-with-parent")
	if cwd != "" {
		args = append(args, "--chdir", cwd)
	}
	args = append(args, "--")
	return append(args, argv...)
}

// CheckSandbox reports whether the bubblewrap sandbox can run on this
// machine. The error wraps [ErrSandboxUnavailable] and says why not.
func CheckSandbox() error {
	_, err := findBwrap()
	return err
}

// findBwrap locates bwrap and checks, once per process, that it works.
var findBwrap = sync.OnceValues(func() (string, error) {
	if runtime.GOOS != "linux" {
		return "", fmt.Errorf("%w: bubblewrap sandboxing is only supported on Linux", ErrSandboxUnavailable)
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return "", fmt.Errorf("%w: bwrap (bubblewrap) not found in PATH", ErrSandboxUnavailable)
	}
	if err := probeBwrap(bwrap); err != nil {
		return "", fmt.Errorf("%w: %v", ErrSandboxUnavailable, err)
	}
	return bwrap, nil
})

// probeBwrap checks that bwrap can actually set up a sandbox here. It
// fails, for example, inside containers or on hosts with unprivileged user
// namespaces turned off.
func probeBwrap(bwrap string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	dir := os.TempDir()
	cmd := exec.CommandContext(ctx, bwrap, bwrapArgs(SandboxOptions{}, dir, dir, []string{"true"})...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("bwrap cannot create a sandbox: %s", msg)
	}
	return nil
}

// gitCommonDir returns the absolute git common directory for dir, or ""
// when dir is not in a git repository or git is not installed.
func gitCommonDir(dir string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(string(out))
	if !filepath.IsAbs(p) {
		return ""
	}
	return filepath.Clean(p)
}

// resolvePath makes path absolute and resolves symlinks in its longest
// existing prefix, so not-yet-created files are judged by where they would
// land.
func resolvePath(path string) string {
	path, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	var rest []string
	for p := path; ; {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(append([]string{resolved}, rest...)...)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return path
		}
		rest = append([]string{filepath.Base(p)}, rest...)
		p = parent
	}
}

// pathWithin reports whether path is root or lies inside it. Both must be
// clean absolute paths.
func pathWithin(path, root string) bool {
	if path == root || root == "/" {
		return true
	}
	return strings.HasPrefix(path, root+string(filepath.Separator))
}

// resolvePaths resolves symlinks in each absolute path (see resolvePath)
// and drops relative and duplicate entries.
func resolvePaths(paths []string) []string {
	paths = compactPaths(paths)
	for i, p := range paths {
		paths[i] = resolvePath(p)
	}
	return compactPaths(paths)
}

// compactPaths cleans paths, drops relative and duplicate entries, and
// keeps the original order.
func compactPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" || !filepath.IsAbs(p) {
			continue
		}
		p = filepath.Clean(p)
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// errOutsideSandbox is reported for an in-process redirection that would
// write outside the sandbox's writable paths.
var errOutsideSandbox = errors.New("read-only file system (outside the sandbox's writable paths)")

// sandboxOpenHandler guards the files the interpreter itself opens for
// redirections (`echo x > file`). Those opens happen in Crush's process,
// not inside bubblewrap, so without this check a redirection could write
// anywhere the user can.
func sandboxOpenHandler(sb *Sandbox) interp.OpenHandlerFunc {
	next := interp.DefaultOpenHandler()
	return func(ctx context.Context, path string, flag int, perm os.FileMode) (io.ReadWriteCloser, error) {
		const writeFlags = os.O_WRONLY | os.O_RDWR | os.O_APPEND | os.O_CREATE | os.O_TRUNC
		if flag&writeFlags != 0 && !sandboxWriteExempt(path) {
			abs := path
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(interp.HandlerCtx(ctx).Dir, abs)
			}
			if !sb.AllowsWrite(abs) {
				return nil, &os.PathError{Op: "open", Path: path, Err: errOutsideSandbox}
			}
		}
		return next(ctx, path, flag, perm)
	}
}

// sandboxWriteExempt reports whether path is a device that redirections
// commonly target and that is safe to write to.
func sandboxWriteExempt(path string) bool {
	switch path {
	case "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty":
		return true
	}
	return strings.HasPrefix(path, "/dev/fd/")
}

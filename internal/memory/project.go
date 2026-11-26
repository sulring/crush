package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/home"
)

// DefaultRoot returns the directory under Crush's global data directory
// that holds every project's memories.
func DefaultRoot() string {
	return filepath.Join(filepath.Dir(config.GlobalConfigData()), "memory")
}

// ProjectKey returns the path that identifies a project for memory: the
// main checkout of the Git repository holding dir, so linked worktrees of
// one repository share memories, or dir itself outside Git. Symlinks are
// resolved so two spellings of one directory share a key.
func ProjectKey(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = filepath.Clean(dir)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	if root := gitMainRoot(abs); root != "" {
		return root
	}
	return abs
}

// gitMainRoot walks up from dir to the directory holding .git. For a
// linked worktree, whose .git is a file pointing into the main
// repository's .git/worktrees, it returns the main checkout instead.
func gitMainRoot(dir string) string {
	for {
		gitPath := filepath.Join(dir, ".git")
		info, err := os.Stat(gitPath)
		if err == nil {
			if info.IsDir() {
				return dir
			}
			return worktreeMainRoot(dir, gitPath)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// worktreeMainRoot resolves a .git file. A worktree's gitdir is
// <main>/.git/worktrees/<name>; anything else (a submodule, say) keeps
// the directory holding the file.
func worktreeMainRoot(dir, gitFile string) string {
	content, err := os.ReadFile(gitFile)
	if err != nil {
		return dir
	}
	gitDir, ok := strings.CutPrefix(strings.TrimSpace(string(content)), "gitdir:")
	if !ok {
		return dir
	}
	gitDir = strings.TrimSpace(gitDir)
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(dir, gitDir)
	}
	gitDir = filepath.Clean(gitDir)
	worktrees := filepath.Dir(gitDir)
	if filepath.Base(worktrees) != "worktrees" {
		return dir
	}
	mainGit := filepath.Dir(worktrees)
	if filepath.Base(mainGit) != ".git" {
		return dir
	}
	main := filepath.Dir(mainGit)
	if resolved, err := filepath.EvalSymlinks(main); err == nil {
		main = resolved
	}
	return main
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// ProjectDir returns the memory directory of the project holding
// workingDir under root: the project's base name, for people browsing the
// directory, then a hash of its full path, so two projects with one base
// name stay apart.
func ProjectDir(root, workingDir string) string {
	key := ProjectKey(workingDir)
	sum := sha256.Sum256([]byte(key))
	base := unsafeChars.ReplaceAllString(filepath.Base(key), "-")
	base = strings.Trim(base, ".-")
	if len(base) > 40 {
		base = base[:40]
	}
	if base == "" {
		base = "project"
	}
	return filepath.Join(root, base+"-"+hex.EncodeToString(sum[:])[:12])
}

// Dir returns the memory directory for the workspace, honoring
// options.memory.directory, or "" when memory is disabled.
func Dir(store *config.ConfigStore) string {
	cfg := store.Config()
	if cfg == nil || !cfg.Options.MemoryEnabled() {
		return ""
	}
	if custom := cfg.Options.Memory.GetDirectory(); custom != "" {
		return filepathext.SmartJoin(store.WorkingDir(), home.Long(custom))
	}
	return ProjectDir(DefaultRoot(), store.WorkingDir())
}

// Open returns the workspace's memory store, or nil when memory is
// disabled.
func Open(store *config.ConfigStore) *Store {
	dir := Dir(store)
	if dir == "" {
		return nil
	}
	return NewStore(dir)
}

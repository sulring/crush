package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s := NewStore(filepath.Join(t.TempDir(), "mem"))
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s.now = func() time.Time {
		now = now.Add(time.Minute)
		return now
	}
	return s
}

func sample(name string) Memory {
	return Memory{
		Name:        name,
		Description: "Prefers table-driven tests",
		Type:        TypeFeedback,
		Body:        "Use table-driven tests.\n\n**Why:** easier to extend.\n**How to apply:** new test files.",
	}
}

func TestStore_CRUD(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	list, err := s.List()
	require.NoError(t, err)
	require.Empty(t, list, "a missing directory is an empty store")

	stored, created, err := s.Write(sample("table-tests"))
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, SourceAgent, stored.Source, "source defaults to agent")
	require.False(t, stored.Created.IsZero())
	require.Equal(t, stored.Created, stored.Updated)

	got, err := s.Get("table-tests")
	require.NoError(t, err)
	require.Equal(t, stored, got)

	// Update keeps the creation time and moves the update time.
	update := sample("table-tests")
	update.Description = "Prefers table-driven tests with t.Run"
	update.Source = SourceUser
	again, created, err := s.Write(update)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, stored.Created, again.Created)
	require.True(t, again.Updated.After(stored.Updated))
	require.Equal(t, SourceUser, again.Source)

	_, _, err = s.Write(Memory{Name: "user-role", Description: "Backend engineer", Type: TypeUser, Body: "Works on the Go backend."})
	require.NoError(t, err)

	list, err = s.List()
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, "user-role", list[0].Name, "newest first")

	require.NoError(t, s.Delete("user-role"))
	require.ErrorIs(t, s.Delete("user-role"), ErrNotFound)
	_, err = s.Get("user-role")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestStore_FileFormat(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	_, _, err := s.Write(sample("table-tests"))
	require.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(s.Dir(), "table-tests.md"))
	require.NoError(t, err)
	text := string(data)
	require.True(t, strings.HasPrefix(text, "---\nname: table-tests\n"), text)
	require.Contains(t, text, "type: feedback\n")
	require.Contains(t, text, "source: agent\n")
	require.Contains(t, text, "created: \"2026-01-02T03:05:05Z\"\n")
	require.Contains(t, text, "---\n\nUse table-driven tests.")

	info, err := os.Stat(filepath.Join(s.Dir(), "table-tests.md"))
	require.NoError(t, err)
	if os.PathSeparator == '/' {
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	// No temporary files are left behind.
	entries, err := os.ReadDir(s.Dir())
	require.NoError(t, err)
	for _, e := range entries {
		require.False(t, strings.HasPrefix(e.Name(), ".tmp-"), e.Name())
	}
}

func TestStore_RejectsInvalidNames(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	outside := filepath.Join(filepath.Dir(s.Dir()), "escaped.md")
	for _, name := range []string{
		"", "../escaped", "..", "a/b", `a\b`, "Upper", "under_score", "-lead", "trail-", "double--dash",
		"has space", "memory", strings.Repeat("a", MaxNameLen+1), "/etc/passwd",
	} {
		m := sample(name)
		_, _, err := s.Write(m)
		require.ErrorIs(t, err, ErrInvalid, "name %q", name)
		_, err = s.Get(name)
		require.ErrorIs(t, err, ErrInvalid, "name %q", name)
		require.ErrorIs(t, s.Delete(name), ErrInvalid, "name %q", name)
	}
	_, err := os.Stat(outside)
	require.True(t, os.IsNotExist(err))
}

func TestStore_ValidatesFields(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	cases := map[string]func(*Memory){
		"no description":  func(m *Memory) { m.Description = " " },
		"multiline desc":  func(m *Memory) { m.Description = "one\ntwo" },
		"long desc":       func(m *Memory) { m.Description = strings.Repeat("x", MaxDescriptionLen+1) },
		"bad type":        func(m *Memory) { m.Type = "note" },
		"bad source":      func(m *Memory) { m.Source = "web" },
		"empty body":      func(m *Memory) { m.Body = "\n" },
		"oversized body":  func(m *Memory) { m.Body = strings.Repeat("x", MaxBodyBytes+1) },
		"secret in body":  func(m *Memory) { m.Body = "The key is sk-ant-api03-abcdefghijklmnopqrstuvwxyz" },
		"secret in desc":  func(m *Memory) { m.Description = "token ghp_abcdefghijklmnopqrstuvwxyz0123456789" },
		"private key":     func(m *Memory) { m.Body = "-----BEGIN OPENSSH PRIVATE KEY-----\nabc" },
		"assigned secret": func(m *Memory) { m.Body = "export API_KEY=a1b2c3d4e5f6g7h8i9j0" },
	}
	for name, mutate := range cases {
		m := sample("valid-name")
		mutate(&m)
		_, _, err := s.Write(m)
		require.ErrorIs(t, err, ErrInvalid, name)
	}
	list, err := s.List()
	require.NoError(t, err)
	require.Empty(t, list)
}

func TestContainsSecret(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"AKIAIOSFODNN7EXAMPLE",
		"sk-proj-abcdefghijklmnopqrstuvwxyz",
		"xoxb-123456789012-abcdefghij",
		"github_pat_11ABCDEFG0123456789_abcdefghijklmnop",
		"https://user:hunter2pass@example.com/repo.git",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		`"password": "Sup3rS3cretPassw0rd!"`,
	} {
		require.True(t, ContainsSecret(s), s)
	}
	for _, s := range []string{
		"Run tests with go test ./... -skip TestCoderAgent",
		"auth_mode=client_credentials_flow",
		"The API key lives in the OPENAI_API_KEY environment variable.",
		"Use the token bucket in internal/ratelimit/token_bucket.go",
	} {
		require.False(t, ContainsSecret(s), s)
	}
}

func TestStore_IndexRegeneratedOnWriteAndDelete(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	_, _, err := s.Write(sample("zeta"))
	require.NoError(t, err)
	_, _, err = s.Write(Memory{Name: "alpha", Description: "First", Type: TypeProject, Body: "x"})
	require.NoError(t, err)

	index, err := os.ReadFile(filepath.Join(s.Dir(), IndexFile))
	require.NoError(t, err)
	require.Equal(t,
		"- [alpha](alpha.md) — First\n- [zeta](zeta.md) — Prefers table-driven tests\n",
		string(index))

	require.NoError(t, s.Delete("alpha"))
	index, err = os.ReadFile(filepath.Join(s.Dir(), IndexFile))
	require.NoError(t, err)
	require.Equal(t, "- [zeta](zeta.md) — Prefers table-driven tests\n", string(index))

	// The index file is not mistaken for a memory.
	list, err := s.List()
	require.NoError(t, err)
	require.Len(t, list, 1)
}

func TestStore_PromptIndexCap(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	prompt, err := s.PromptIndex()
	require.NoError(t, err)
	require.Empty(t, prompt)

	total := IndexMaxLines + 20
	for i := range total {
		_, _, err := s.Write(Memory{
			Name:        fmt.Sprintf("m-%03d", i),
			Description: "Memory number " + fmt.Sprint(i),
			Type:        TypeProject,
			Body:        "body",
		})
		require.NoError(t, err)
	}
	prompt, err = s.PromptIndex()
	require.NoError(t, err)
	lines := strings.Split(prompt, "\n")
	require.LessOrEqual(t, len(lines), IndexMaxLines)
	require.LessOrEqual(t, len(prompt), IndexMaxBytes)
	require.Contains(t, lines[0], fmt.Sprintf("m-%03d", total-1), "newest kept first")
	require.Contains(t, lines[len(lines)-1], "older memories are not listed")
	require.NotContains(t, prompt, "[m-000]", "oldest dropped")

	// The file index stays complete.
	full, err := s.Index()
	require.NoError(t, err)
	require.Len(t, strings.Split(strings.TrimSpace(full), "\n"), total)
}

func TestStore_PromptIndexByteCap(t *testing.T) {
	t.Parallel()
	var ms []Memory
	for i := range 150 {
		ms = append(ms, Memory{Name: fmt.Sprintf("m-%03d", i), Description: strings.Repeat("d", MaxDescriptionLen)})
	}
	prompt := promptIndex(ms)
	require.LessOrEqual(t, len(prompt), IndexMaxBytes)
	require.Contains(t, prompt, "older memories are not listed")
}

func TestStore_FingerprintChangesOnWrite(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	before := s.Fingerprint()
	_, _, err := s.Write(sample("table-tests"))
	require.NoError(t, err)
	after := s.Fingerprint()
	require.NotEqual(t, before, after)
	require.Equal(t, after, s.Fingerprint())
}

func TestStore_SkipsBrokenFiles(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	_, _, err := s.Write(sample("good"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(s.Dir(), "broken.md"), []byte("no frontmatter"), 0o600))
	list, err := s.List()
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "good", list[0].Name)
}

func TestParse_FileNameIsAuthoritative(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	require.NoError(t, os.MkdirAll(s.Dir(), 0o700))
	data := Format(Memory{Name: "other", Description: "d", Type: TypeUser, Source: SourceUser, Body: "b"})
	require.NoError(t, os.WriteFile(filepath.Join(s.Dir(), "real.md"), data, 0o600))
	m, err := s.Get("real")
	require.NoError(t, err)
	require.Equal(t, "real", m.Name)
}

func TestProjectDir(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	repo := filepath.Join(t.TempDir(), "My Repo")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git", "worktrees", "feat"), 0o755))
	sub := filepath.Join(repo, "pkg", "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	// A linked worktree's .git file points into the main repository.
	wt := filepath.Join(t.TempDir(), "feat")
	require.NoError(t, os.MkdirAll(wt, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wt, ".git"),
		[]byte("gitdir: "+filepath.Join(repo, ".git", "worktrees", "feat")+"\n"), 0o644))

	dir := ProjectDir(root, repo)
	require.Equal(t, root, filepath.Dir(dir))
	require.True(t, strings.HasPrefix(filepath.Base(dir), "My-Repo-"), dir)
	require.Equal(t, dir, ProjectDir(root, sub), "subdirectories share the repository's memory")
	require.Equal(t, dir, ProjectDir(root, wt), "worktrees share the main checkout's memory")

	other := filepath.Join(t.TempDir(), "My Repo")
	require.NoError(t, os.MkdirAll(other, 0o755))
	require.NotEqual(t, dir, ProjectDir(root, other), "same base name, different project")
}

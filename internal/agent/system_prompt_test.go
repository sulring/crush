package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

const testContextMarker = "Use tabs, never spaces."

// contextStore returns a config store whose only context file is an
// AGENTS.md holding testContextMarker.
func contextStore(t *testing.T) *config.ConfigStore {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(testContextMarker), 0o644))
	store, err := config.Init(t.Context(), dir, "", false)
	require.NoError(t, err)
	store.Config().Options.ContextPaths = []string{"AGENTS.md"}
	store.Config().Options.GlobalContextPaths = nil
	return store
}

func buildBuiltinPrompt(t *testing.T, store *config.ConfigStore, name string, opts ...prompt.Option) string {
	t.Helper()
	p, err := loadPrompt(store, name, opts...)
	require.NoError(t, err)
	out, err := p.Build(context.Background(), "mock", "mock-model", store)
	require.NoError(t, err)
	return out
}

// The volatile environment block goes last so the stable instructions,
// skills, and context files ahead of it stay cacheable across days and
// git changes.
func TestSystemPromptsPutEnvLast(t *testing.T) {
	t.Parallel()

	store := contextStore(t)
	for _, name := range []string{"coder", "plan", "task"} {
		out := buildBuiltinPrompt(t, store, name)
		require.True(t, strings.HasSuffix(strings.TrimSpace(out), "</env>"), "%s prompt must end with the env block", name)
		ctxIdx := strings.Index(out, testContextMarker)
		require.NotEqual(t, -1, ctxIdx, "%s prompt must include project context", name)
		require.Less(t, ctxIdx, strings.Index(out, "<env>"), "%s prompt must place context before env", name)
		require.NotContains(t, out, "<no value>", "%s prompt rendered a missing field", name)
	}
}

func TestPlanPromptKeepsMarkers(t *testing.T) {
	t.Parallel()

	out := buildBuiltinPrompt(t, contextStore(t), "plan")
	require.Contains(t, out, "<!-- CRUSH_PLAN_START -->")
	require.Contains(t, out, "<!-- CRUSH_PLAN_READY -->")
}

func TestTaskPromptContextFilesOptIn(t *testing.T) {
	t.Parallel()

	store := contextStore(t)
	require.Contains(t, buildBuiltinPrompt(t, store, "task"), testContextMarker)

	off := false
	store.Config().Options.SubagentContextFiles = &off
	out := buildBuiltinPrompt(t, store, "task", prompt.WithCanWrite(true))
	require.NotContains(t, out, testContextMarker)
	require.Contains(t, out, "You can edit files.")
}

// A config without Options must still render the task prompt, with
// context files on by default.
func TestTaskPromptWithoutOptions(t *testing.T) {
	t.Parallel()

	tmpl, err := template.New("task").Parse(string(taskPromptTmpl))
	require.NoError(t, err)
	var sb strings.Builder
	require.NoError(t, tmpl.Execute(&sb, prompt.PromptDat{
		ContextFiles: []prompt.ContextFile{{Path: "/AGENTS.md", Content: testContextMarker}},
	}))
	require.Contains(t, sb.String(), testContextMarker)
}

package tools

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/memory"
	"github.com/stretchr/testify/require"
)

func runMemoryTool(t *testing.T, tool fantasy.AgentTool, params MemoryParams) fantasy.ToolResponse {
	t.Helper()
	input, err := json.Marshal(params)
	require.NoError(t, err)
	resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: MemoryToolName, Input: string(input)})
	require.NoError(t, err)
	return resp
}

func TestMemoryTool_WriteViewDelete(t *testing.T) {
	t.Parallel()
	store := memory.NewStore(filepath.Join(t.TempDir(), "mem"))
	tool := NewMemoryTool(store)

	resp := runMemoryTool(t, tool, MemoryParams{
		Action:      MemoryActionWrite,
		Name:        "prefers-table-tests",
		Description: "User wants table-driven tests",
		Type:        "feedback",
		Body:        "Write table-driven tests.\n\n**Why:** they asked.\n**How to apply:** new tests.",
	})
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, `Saved memory "prefers-table-tests"`)
	var meta MemoryResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.True(t, meta.Created)
	require.Equal(t, MemoryActionWrite, meta.Action)

	stored, err := store.Get("prefers-table-tests")
	require.NoError(t, err)
	require.Equal(t, memory.SourceAgent, stored.Source)

	resp = runMemoryTool(t, tool, MemoryParams{
		Action: MemoryActionWrite, Name: "prefers-table-tests",
		Description: "Updated", Type: "feedback", Body: "Still table-driven.",
	})
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "Updated memory")

	resp = runMemoryTool(t, tool, MemoryParams{Action: MemoryActionView, Name: "prefers-table-tests"})
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "description: Updated")
	require.Contains(t, resp.Content, "Still table-driven.")

	resp = runMemoryTool(t, tool, MemoryParams{Action: MemoryActionDelete, Name: "prefers-table-tests"})
	require.False(t, resp.IsError, resp.Content)
	_, err = store.Get("prefers-table-tests")
	require.ErrorIs(t, err, memory.ErrNotFound)

	resp = runMemoryTool(t, tool, MemoryParams{Action: MemoryActionView, Name: "prefers-table-tests"})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "not found")
}

func TestMemoryTool_RejectsBadInput(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "mem")
	tool := NewMemoryTool(memory.NewStore(dir))

	for _, params := range []MemoryParams{
		{Action: "list"},
		{Action: MemoryActionWrite, Name: "../escape", Description: "d", Type: "user", Body: "b"},
		{Action: MemoryActionWrite, Name: "ok-name", Description: "d", Type: "opinion", Body: "b"},
		{Action: MemoryActionWrite, Name: "ok-name", Description: "d", Type: "user", Body: "key sk-abcdefghijklmnopqrstuvwxyz123"},
		{Action: MemoryActionDelete, Name: "missing"},
	} {
		resp := runMemoryTool(t, tool, params)
		require.True(t, resp.IsError, "%+v", params)
	}
	ms, err := memory.NewStore(dir).List()
	require.NoError(t, err)
	require.Empty(t, ms)
}

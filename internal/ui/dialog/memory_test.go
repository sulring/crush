package dialog

import (
	"errors"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/memory"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

var memoryTestNow = time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)

func newMemoryForTest(ms []memory.Memory) *Memory {
	s := styles.CharmtonePantera()
	m := NewMemory(&common.Common{Styles: &s}, ms, true)
	m.now = func() time.Time { return memoryTestNow }
	m.width = memoryDialogWidth
	return m
}

func testMemories() []memory.Memory {
	return []memory.Memory{
		{
			Name: "prefers-table-tests", Description: "User wants table-driven tests", Type: memory.TypeFeedback,
			Source: memory.SourceAuto, Updated: memoryTestNow.Add(-3 * 24 * time.Hour), Body: "Use table-driven tests.",
		},
		{
			Name: "release-freeze", Description: "Release freeze until Friday", Type: memory.TypeProject,
			Source: memory.SourceAgent, Updated: memoryTestNow.Add(-2 * time.Hour), Body: "No merges.",
		},
	}
}

func pressMemory(m *Memory, k string) Action {
	var msg tea.KeyPressMsg
	switch k {
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEscape}
	case "down":
		msg = tea.KeyPressMsg{Code: tea.KeyDown}
	default:
		msg = tea.KeyPressMsg{Code: rune(k[0]), Text: k}
	}
	return m.HandleMsg(msg)
}

func TestMemoryDialog_ListsMemories(t *testing.T) {
	t.Parallel()
	m := newMemoryForTest(testMemories())
	view := ansi.Strip(m.dialogContent())
	require.Contains(t, view, "2 saved · auto-save on")
	require.Contains(t, view, "feedback")
	require.Contains(t, view, "prefers-table-tests")
	require.Contains(t, view, "User wants table-driven tests")
	require.Contains(t, view, "3d auto")
	require.Contains(t, view, "2h agent")
}

func TestMemoryDialog_Empty(t *testing.T) {
	t.Parallel()
	m := newMemoryForTest(nil)
	require.Contains(t, ansi.Strip(m.dialogContent()), "No memories yet.")
	require.Nil(t, pressMemory(m, "enter"))
	require.Nil(t, pressMemory(m, "d"))
	require.Nil(t, pressMemory(m, "e"))

	m.SetLoadError(errors.New("memory is disabled"))
	require.Contains(t, ansi.Strip(m.dialogContent()), "memory is disabled")
}

func TestMemoryDialog_DeleteConfirm(t *testing.T) {
	t.Parallel()
	m := newMemoryForTest(testMemories())

	// d asks first; n cancels.
	require.Nil(t, pressMemory(m, "d"))
	require.Contains(t, ansi.Strip(m.dialogContent()), "Delete memory prefers-table-tests? y/n")
	require.Nil(t, pressMemory(m, "n"))
	require.NotContains(t, ansi.Strip(m.dialogContent()), "Delete memory")

	// y confirms.
	pressMemory(m, "down")
	require.Nil(t, pressMemory(m, "d"))
	require.Equal(t, ActionMemoryDelete{Name: "release-freeze"}, pressMemory(m, "y"))
}

func TestMemoryDialog_ViewEditAndBack(t *testing.T) {
	t.Parallel()
	m := newMemoryForTest(testMemories())

	require.Equal(t, ActionMemoryView{Name: "prefers-table-tests"}, pressMemory(m, "enter"))
	require.Equal(t, "prefers-table-tests", m.ViewName())

	// A load for another memory is ignored.
	m.SetBody(memory.Memory{Name: "release-freeze", Body: "WRONG"})
	m.SetBody(memory.Memory{
		Name: "prefers-table-tests", Description: "User wants table-driven tests",
		Type: memory.TypeFeedback, Source: memory.SourceAuto, Body: "Line one.\n\n**Why:** asked.",
	})
	view := ansi.Strip(m.dialogContent())
	require.Contains(t, view, "Memory · prefers-table-tests")
	require.Contains(t, view, "**Why:** asked.")
	require.NotContains(t, view, "WRONG")

	require.Equal(t, ActionMemoryEdit{Name: "prefers-table-tests"}, pressMemory(m, "e"))

	// Delete from the view, cancel back to the view.
	require.Nil(t, pressMemory(m, "d"))
	require.Contains(t, ansi.Strip(m.dialogContent()), "Delete memory prefers-table-tests? y/n")
	require.Nil(t, pressMemory(m, "n"))
	require.Equal(t, "prefers-table-tests", m.ViewName())

	require.Nil(t, pressMemory(m, "esc"))
	require.Empty(t, m.ViewName())
	require.Equal(t, ActionClose{}, pressMemory(m, "esc"))
}

func TestMemoryDialog_ToggleAutoExtract(t *testing.T) {
	t.Parallel()
	m := newMemoryForTest(testMemories())
	require.Equal(t, ActionMemorySetAutoExtract{Enabled: false}, pressMemory(m, "a"))
	require.Contains(t, ansi.Strip(m.dialogContent()), "auto-save off")
	require.Equal(t, ActionMemorySetAutoExtract{Enabled: true}, pressMemory(m, "a"))
}

func TestMemoryDialog_DeletedMemoryLeavesView(t *testing.T) {
	t.Parallel()
	m := newMemoryForTest(testMemories())
	pressMemory(m, "enter")
	m.SetMemories(testMemories()[1:])
	require.Empty(t, m.ViewName())
	sel, ok := m.Selected()
	require.True(t, ok)
	require.Equal(t, "release-freeze", sel.Name)
}

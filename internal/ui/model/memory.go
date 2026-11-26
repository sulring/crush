package model

import (
	"context"
	"errors"
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/memory"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/x/editor"
)

// memoriesLoadedMsg carries a fresh list of the project's memories.
type memoriesLoadedMsg struct {
	memories []memory.Memory
	err      error
}

// memoryLoadedMsg carries one memory for the memory dialog's view.
type memoryLoadedMsg struct {
	memory memory.Memory
	err    error
}

// memoryEditReadyMsg carries the temporary file a memory was written to
// for the external editor.
type memoryEditReadyMsg struct {
	name string
	path string
}

// memoryEditedMsg reports that the external editor closed on a memory.
type memoryEditedMsg struct {
	name string
	path string
	err  error
}

// handleMemorySaved shows the outcome of automatic memory extraction and
// refreshes an open memory dialog.
func (m *UI) handleMemorySaved(text string) tea.Cmd {
	cmds := []tea.Cmd{util.ReportInfo(text)}
	if m.dialog.ContainsDialog(dialog.MemoryID) {
		cmds = append(cmds, m.refreshMemories())
	}
	return tea.Batch(cmds...)
}

// memoryAutoExtract reports whether automatic extraction is on in the
// current config.
func (m *UI) memoryAutoExtract() bool {
	cfg := m.com.Config()
	return cfg != nil && cfg.Options.MemoryAutoExtract()
}

// openMemoryDialog opens the memory dialog and loads the memories.
func (m *UI) openMemoryDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.MemoryID) {
		m.dialog.BringToFront(dialog.MemoryID)
		return m.refreshMemories()
	}
	m.dialog.OpenDialog(dialog.NewMemory(m.com, nil, m.memoryAutoExtract()))
	return m.refreshMemories()
}

// refreshMemories loads the project's memories.
func (m *UI) refreshMemories() tea.Cmd {
	ws := m.com.Workspace
	if ws == nil {
		return nil
	}
	return func() tea.Msg {
		ms, err := ws.MemoryList(context.Background())
		return memoriesLoadedMsg{memories: ms, err: err}
	}
}

// applyMemories mirrors a loaded list into an open memory dialog.
func (m *UI) applyMemories(msg memoriesLoadedMsg) {
	d, ok := m.dialog.Dialog(dialog.MemoryID).(*dialog.Memory)
	if !ok {
		return
	}
	if msg.err != nil {
		d.SetLoadError(msg.err)
		return
	}
	d.SetMemories(msg.memories)
	d.SetAutoExtract(m.memoryAutoExtract())
}

// loadMemory loads one memory for the dialog's view.
func (m *UI) loadMemory(name string) tea.Cmd {
	ws := m.com.Workspace
	return func() tea.Msg {
		mem, err := ws.MemoryGet(context.Background(), name)
		return memoryLoadedMsg{memory: mem, err: err}
	}
}

func (m *UI) applyMemory(msg memoryLoadedMsg) tea.Cmd {
	if msg.err != nil {
		return tea.Batch(util.ReportError(msg.err), m.refreshMemories())
	}
	if d, ok := m.dialog.Dialog(dialog.MemoryID).(*dialog.Memory); ok {
		d.SetBody(msg.memory)
	}
	return nil
}

// deleteMemory deletes a memory the user confirmed.
func (m *UI) deleteMemory(name string) tea.Cmd {
	ws := m.com.Workspace
	return tea.Sequence(func() tea.Msg {
		if err := ws.MemoryDelete(context.Background(), name); err != nil {
			return util.NewErrorMsg(fmt.Errorf("delete memory %s: %w", name, err))
		}
		return util.NewInfoMsg(fmt.Sprintf("Deleted memory %s", name))
	}, m.refreshMemories())
}

// setMemoryAutoExtract turns automatic extraction on or off in the global
// config.
func (m *UI) setMemoryAutoExtract(enabled bool) tea.Cmd {
	ws := m.com.Workspace
	return tea.Sequence(func() tea.Msg {
		if err := ws.SetConfigField(config.ScopeGlobal, "options.memory.auto_extract", enabled); err != nil {
			return util.NewErrorMsg(fmt.Errorf("set memory auto-save: %w", err))
		}
		state := "off"
		if enabled {
			state = "on"
		}
		return util.NewInfoMsg("Automatic memory saving turned " + state)
	}, m.refreshMemories())
}

// editMemory writes a memory to a temporary file for the external editor.
func (m *UI) editMemory(name string) tea.Cmd {
	ws := m.com.Workspace
	return func() tea.Msg {
		mem, err := ws.MemoryGet(context.Background(), name)
		if err != nil {
			return util.NewErrorMsg(fmt.Errorf("edit memory %s: %w", name, err))
		}
		f, err := os.CreateTemp("", "crush_memory_*.md")
		if err != nil {
			return util.NewErrorMsg(err)
		}
		defer f.Close() //nolint:errcheck
		if _, err := f.Write(memory.Format(mem)); err != nil {
			_ = os.Remove(f.Name())
			return util.NewErrorMsg(err)
		}
		return memoryEditReadyMsg{name: name, path: f.Name()}
	}
}

// runMemoryEditor opens the external editor on a memory's file.
func (m *UI) runMemoryEditor(msg memoryEditReadyMsg) tea.Cmd {
	cmd, err := editor.Command("crush", msg.path)
	if err != nil {
		_ = os.Remove(msg.path)
		return util.ReportError(err)
	}
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return memoryEditedMsg{name: msg.name, path: msg.path, err: err}
	})
}

// saveEditedMemory stores what the user wrote in the editor. The memory
// keeps its name; the file's frontmatter supplies the description and
// type, and the rest is the body.
func (m *UI) saveEditedMemory(msg memoryEditedMsg) tea.Cmd {
	ws := m.com.Workspace
	return tea.Sequence(func() tea.Msg {
		defer os.Remove(msg.path) //nolint:errcheck
		if msg.err != nil {
			return util.NewErrorMsg(msg.err)
		}
		data, err := os.ReadFile(msg.path)
		if err != nil {
			return util.NewErrorMsg(err)
		}
		mem, err := memory.Parse(data)
		if err != nil {
			return util.NewErrorMsg(fmt.Errorf("memory %s not saved: %w", msg.name, err))
		}
		mem.Name = msg.name
		if _, err := ws.MemoryWrite(context.Background(), mem); err != nil {
			if errors.Is(err, memory.ErrInvalid) {
				return util.NewErrorMsg(fmt.Errorf("memory %s not saved: %w", msg.name, err))
			}
			return util.NewErrorMsg(err)
		}
		return util.NewInfoMsg("Saved memory " + msg.name)
	}, m.refreshMemories(), m.loadMemory(msg.name))
}

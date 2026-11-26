package dialog

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/memory"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// MemoryID is the identifier for the personal memory dialog.
const MemoryID = "memory"

const (
	// memoryDialogWidth is the preferred dialog width; it shrinks to fit
	// small terminals.
	memoryDialogWidth = 100
	// maxVisibleMemoryBodyRows bounds the memory view's viewport.
	maxVisibleMemoryBodyRows = 20
)

type memoryMode int

const (
	memoryModeList memoryMode = iota
	memoryModeConfirmDelete
	memoryModeView
)

// Memory lists the agent's personal memories for the project and shows one
// in full. It does no IO itself: the UI feeds it memories and acts on the
// actions it returns.
type Memory struct {
	com      *common.Common
	width    int
	memories []memory.Memory
	cursor   int
	offset   int
	mode     memoryMode
	now      func() time.Time

	autoExtract bool
	// loadErr explains why the list is empty, such as memory being off.
	loadErr string

	// View state. viewName is the memory shown; body is "" until loaded.
	viewName   string
	body       string
	viewOffset int
	// returnToView makes a delete confirmed from the view go back to it
	// when cancelled.
	returnToView bool

	help   help.Model
	keyMap struct {
		Up          key.Binding
		Down        key.Binding
		Open        key.Binding
		Edit        key.Binding
		Delete      key.Binding
		AutoExtract key.Binding
		Confirm     key.Binding
		Cancel      key.Binding
		PageUp      key.Binding
		PageDown    key.Binding
		Top         key.Binding
		Bottom      key.Binding
		Back        key.Binding
		Close       key.Binding
	}
}

var _ Dialog = (*Memory)(nil)

// NewMemory creates a new memory dialog.
func NewMemory(com *common.Common, memories []memory.Memory, autoExtract bool) *Memory {
	m := &Memory{com: com, now: time.Now, autoExtract: autoExtract}
	m.help = help.New()
	m.help.Styles = com.Styles.DialogHelpStyles()

	m.keyMap.Up = key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up"))
	m.keyMap.Down = key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down"))
	m.keyMap.Open = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "view"))
	m.keyMap.Edit = key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit"))
	m.keyMap.Delete = key.NewBinding(key.WithKeys("d", "delete"), key.WithHelp("d", "delete"))
	m.keyMap.AutoExtract = key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "auto-save"))
	m.keyMap.Confirm = key.NewBinding(key.WithKeys("y", "Y"), key.WithHelp("y", "delete"))
	m.keyMap.Cancel = key.NewBinding(key.WithKeys("n", "N", "esc", "alt+esc"), key.WithHelp("n", "cancel"))
	m.keyMap.PageUp = key.NewBinding(key.WithKeys("pgup", "b"), key.WithHelp("pgup", "page up"))
	m.keyMap.PageDown = key.NewBinding(key.WithKeys("pgdown", " "), key.WithHelp("pgdn", "page down"))
	m.keyMap.Top = key.NewBinding(key.WithKeys("g", "home"), key.WithHelp("g", "top"))
	m.keyMap.Bottom = key.NewBinding(key.WithKeys("G", "end"), key.WithHelp("G", "bottom"))
	m.keyMap.Back = key.NewBinding(key.WithKeys("esc", "alt+esc"), key.WithHelp("esc", "back"))
	m.keyMap.Close = CloseKey

	m.SetMemories(memories)
	return m
}

// ID implements Dialog.
func (m *Memory) ID() string { return MemoryID }

// Memories returns the listed memories.
func (m *Memory) Memories() []memory.Memory { return m.memories }

// SetMemories replaces the listed memories, keeping the cursor on the same
// memory when it is still listed. A memory shown in the view that is gone
// sends the view back to the list.
func (m *Memory) SetMemories(memories []memory.Memory) {
	var selected string
	if mem, ok := m.Selected(); ok {
		selected = mem.Name
	}
	m.memories = memories
	m.loadErr = ""
	m.cursor = min(m.cursor, max(0, len(m.memories)-1))
	found := false
	for i, mem := range m.memories {
		if mem.Name == selected {
			m.cursor = i
			found = true
			break
		}
	}
	if m.mode != memoryModeList && selected != "" && !found {
		m.backToList()
	}
	m.offset = toggleVisibleOffset(m.cursor, m.offset, len(m.memories), maxVisibleToggleRows)
}

// SetLoadError shows why the memories could not be listed.
func (m *Memory) SetLoadError(err error) {
	m.memories = nil
	m.loadErr = err.Error()
	m.backToList()
}

// SetAutoExtract updates the automatic extraction state shown.
func (m *Memory) SetAutoExtract(enabled bool) { m.autoExtract = enabled }

// AutoExtract reports the automatic extraction state shown.
func (m *Memory) AutoExtract() bool { return m.autoExtract }

// Selected returns the memory under the cursor.
func (m *Memory) Selected() (memory.Memory, bool) {
	if m.cursor < 0 || m.cursor >= len(m.memories) {
		return memory.Memory{}, false
	}
	return m.memories[m.cursor], true
}

// ViewName returns the memory shown in the view, or "" in the list.
func (m *Memory) ViewName() string {
	if m.mode != memoryModeView {
		return ""
	}
	return m.viewName
}

// SetBody shows a loaded memory in the view. A memory other than the one
// being viewed is ignored, so a slow load cannot overwrite a newer view.
func (m *Memory) SetBody(mem memory.Memory) {
	if m.mode != memoryModeView || mem.Name != m.viewName {
		return
	}
	m.body = mem.Body
	for i, listed := range m.memories {
		if listed.Name == mem.Name {
			m.memories[i] = mem
		}
	}
}

func (m *Memory) backToList() {
	m.mode = memoryModeList
	m.viewName = ""
	m.body = ""
	m.viewOffset = 0
	m.returnToView = false
}

// HandleMsg implements Dialog.
func (m *Memory) HandleMsg(msg tea.Msg) Action {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	switch m.mode {
	case memoryModeConfirmDelete:
		return m.handleConfirmKey(key)
	case memoryModeView:
		return m.handleViewKey(key)
	default:
		return m.handleListKey(key)
	}
}

func (m *Memory) handleListKey(msg tea.KeyPressMsg) Action {
	switch {
	case key.Matches(msg, m.keyMap.Up):
		m.cursor = max(0, m.cursor-1)
		m.offset = toggleVisibleOffset(m.cursor, m.offset, len(m.memories), maxVisibleToggleRows)
	case key.Matches(msg, m.keyMap.Down):
		m.cursor = max(0, min(len(m.memories)-1, m.cursor+1))
		m.offset = toggleVisibleOffset(m.cursor, m.offset, len(m.memories), maxVisibleToggleRows)
	case key.Matches(msg, m.keyMap.Open):
		mem, ok := m.Selected()
		if !ok {
			return nil
		}
		m.mode = memoryModeView
		m.viewName = mem.Name
		m.body = mem.Body
		m.viewOffset = 0
		return ActionMemoryView{Name: mem.Name}
	case key.Matches(msg, m.keyMap.Edit):
		if mem, ok := m.Selected(); ok {
			return ActionMemoryEdit{Name: mem.Name}
		}
	case key.Matches(msg, m.keyMap.Delete):
		if _, ok := m.Selected(); ok {
			m.mode = memoryModeConfirmDelete
		}
	case key.Matches(msg, m.keyMap.AutoExtract):
		m.autoExtract = !m.autoExtract
		return ActionMemorySetAutoExtract{Enabled: m.autoExtract}
	case key.Matches(msg, m.keyMap.Close):
		return ActionClose{}
	}
	return nil
}

func (m *Memory) handleConfirmKey(msg tea.KeyPressMsg) Action {
	switch {
	case key.Matches(msg, m.keyMap.Confirm):
		m.backToList()
		if mem, ok := m.Selected(); ok {
			return ActionMemoryDelete{Name: mem.Name}
		}
	case key.Matches(msg, m.keyMap.Cancel):
		if m.returnToView {
			m.mode = memoryModeView
			m.returnToView = false
			return nil
		}
		m.mode = memoryModeList
	}
	return nil
}

func (m *Memory) handleViewKey(msg tea.KeyPressMsg) Action {
	switch {
	case key.Matches(msg, m.keyMap.Up):
		m.viewOffset = max(0, m.viewOffset-1)
	case key.Matches(msg, m.keyMap.Down):
		m.viewOffset++
	case key.Matches(msg, m.keyMap.PageUp):
		m.viewOffset = max(0, m.viewOffset-maxVisibleMemoryBodyRows)
	case key.Matches(msg, m.keyMap.PageDown):
		m.viewOffset += maxVisibleMemoryBodyRows
	case key.Matches(msg, m.keyMap.Top):
		m.viewOffset = 0
	case key.Matches(msg, m.keyMap.Bottom):
		// Clamped to the last page when drawn.
		m.viewOffset = 1 << 30
	case key.Matches(msg, m.keyMap.Edit):
		return ActionMemoryEdit{Name: m.viewName}
	case key.Matches(msg, m.keyMap.Delete):
		m.mode = memoryModeConfirmDelete
		m.returnToView = true
	case key.Matches(msg, m.keyMap.Back):
		m.backToList()
	}
	return nil
}

// Draw implements Dialog.
func (m *Memory) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := m.com.Styles
	m.width = max(0, min(memoryDialogWidth, area.Dx()-t.Dialog.View.GetHorizontalBorderSize()))
	DrawCenter(scr, area, m.dialogContent())
	return nil
}

func (m *Memory) dialogContent() string {
	t := m.com.Styles
	innerWidth := m.width - t.Dialog.View.GetHorizontalFrameSize()
	rc := NewRenderContext(t, m.width)
	rc.Title = "Memory"
	switch {
	case m.mode == memoryModeView || (m.mode == memoryModeConfirmDelete && m.returnToView):
		if mem, ok := m.Selected(); ok {
			rc.Title = "Memory · " + mem.Name
		}
		rc.AddPart(m.viewContent(innerWidth))
	default:
		auto := "off"
		if m.autoExtract {
			auto = "on"
		}
		rc.TitleInfo = t.Dialog.SecondaryText.Render(fmt.Sprintf(" %d saved · auto-save %s", len(m.memories), auto))
		rc.AddPart(m.listContent(innerWidth))
	}
	if m.mode == memoryModeConfirmDelete {
		if mem, ok := m.Selected(); ok {
			rc.AddPart(t.Dialog.SecondaryText.Width(innerWidth).Padding(0, 1).
				Render(ansi.Truncate(fmt.Sprintf("Delete memory %s? y/n", mem.Name), innerWidth-2, "…")))
		}
	}
	rc.Help = renderDialogHelp(t, &m.help, m, innerWidth)
	return rc.Render()
}

// memoryAge renders how long ago a memory was updated, compactly.
func memoryAge(now, updated time.Time) string {
	if updated.IsZero() {
		return ""
	}
	d := now.Sub(updated)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo", int(d.Hours()/24/30))
	default:
		return fmt.Sprintf("%dy", int(d.Hours()/24/365))
	}
}

// rowText renders a memory's row as plain text: type, name, and
// description, with the update age and source at the end.
func (m *Memory) rowText(mem memory.Memory, width int) string {
	tail := fmt.Sprintf(" %4s %-5s", memoryAge(m.now(), mem.Updated), mem.Source)
	head := fmt.Sprintf("%-9s %-24s ", mem.Type, ansi.Truncate(mem.Name, 24, "…"))
	room := max(0, width-ansi.StringWidth(head)-ansi.StringWidth(tail))
	desc := ansi.Truncate(strings.Join(strings.Fields(mem.Description), " "), room, "…")
	pad := strings.Repeat(" ", max(0, room-ansi.StringWidth(desc)))
	return ansi.Truncate(head+desc+pad+tail, width, "…")
}

func (m *Memory) listContent(innerWidth int) string {
	t := m.com.Styles
	if len(m.memories) == 0 {
		text := "No memories yet. The agent saves them as you work, and you can ask it to remember something."
		if m.loadErr != "" {
			text = "Memories unavailable: " + m.loadErr
		}
		return lipgloss.JoinVertical(lipgloss.Left, "",
			t.Dialog.SecondaryText.Width(innerWidth).Padding(0, 1).Render(text), "")
	}

	visible := min(maxVisibleToggleRows, len(m.memories))
	first := max(0, min(m.offset, len(m.memories)-visible))
	last := min(len(m.memories), first+visible)

	rowWidth := max(0, innerWidth-2)
	if len(m.memories) > visible {
		rowWidth = max(0, rowWidth-scrollbarColumnWidth)
	}
	rows := make([]string, 0, visible)
	for i := first; i < last; i++ {
		text := m.rowText(m.memories[i], rowWidth)
		pad := strings.Repeat(" ", max(0, rowWidth-ansi.StringWidth(text)))
		if i == m.cursor {
			// Plain text through the selection style so inner resets do
			// not clear the highlight.
			rows = append(rows, t.Dialog.SelectedItem.Render(text+pad))
			continue
		}
		rows = append(rows, lipgloss.NewStyle().Padding(0, 1).Render(t.Dialog.NormalItem.UnsetPadding().Render(text)+pad))
	}
	return joinToggleRows(t, rows, len(m.memories), visible, first)
}

func (m *Memory) viewContent(innerWidth int) string {
	t := m.com.Styles
	lineWidth := max(0, innerWidth-2-scrollbarColumnWidth)
	var header string
	if mem, ok := m.Selected(); ok {
		info := fmt.Sprintf("%s · %s · updated %s", mem.Type, mem.Source, mem.Updated.Local().Format("2006-01-02 15:04"))
		header = lipgloss.JoinVertical(lipgloss.Left,
			t.Dialog.NormalItem.Width(innerWidth).Padding(0, 1).Render(ansi.Truncate(mem.Description, innerWidth-2, "…")),
			t.Dialog.SecondaryText.Width(innerWidth).Padding(0, 1).Render(ansi.Truncate(info, innerWidth-2, "…")),
		)
	}
	if m.body == "" {
		return lipgloss.JoinVertical(lipgloss.Left, header, "",
			t.Dialog.SecondaryText.Width(innerWidth).Padding(0, 1).Render("Loading…"), "")
	}
	lines := strings.Split(ansi.Wordwrap(strings.ReplaceAll(m.body, "\t", "    "), lineWidth, ""), "\n")
	visible := min(maxVisibleMemoryBodyRows, len(lines))
	m.viewOffset = max(0, min(m.viewOffset, len(lines)-visible))
	rows := make([]string, 0, visible)
	for _, line := range lines[m.viewOffset : m.viewOffset+visible] {
		line = ansi.Truncate(line, lineWidth, "…")
		line += strings.Repeat(" ", max(0, lineWidth-ansi.StringWidth(line)))
		rows = append(rows, lipgloss.NewStyle().Padding(0, 1).Render(t.Dialog.NormalItem.UnsetPadding().Render(line)))
	}
	return lipgloss.JoinVertical(lipgloss.Left, header, joinToggleRows(t, rows, len(lines), visible, m.viewOffset))
}

// FullHelp implements help.KeyMap.
func (m *Memory) FullHelp() [][]key.Binding {
	return [][]key.Binding{m.ShortHelp()}
}

// ShortHelp implements help.KeyMap.
func (m *Memory) ShortHelp() []key.Binding {
	switch m.mode {
	case memoryModeConfirmDelete:
		return []key.Binding{m.keyMap.Confirm, m.keyMap.Cancel}
	case memoryModeView:
		return []key.Binding{m.keyMap.Up, m.keyMap.Down, m.keyMap.Edit, m.keyMap.Delete, m.keyMap.Back}
	default:
		auto := m.keyMap.AutoExtract
		if m.autoExtract {
			auto.SetHelp("a", "auto-save off")
		} else {
			auto.SetHelp("a", "auto-save on")
		}
		return []key.Binding{m.keyMap.Up, m.keyMap.Down, m.keyMap.Open, m.keyMap.Edit, m.keyMap.Delete, auto, m.keyMap.Close}
	}
}

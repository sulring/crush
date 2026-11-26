package dialog

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// JobsID is the identifier for the background jobs dialog.
const JobsID = "jobs"

const (
	// jobsDialogWidth is the preferred dialog width; it shrinks to fit
	// small terminals.
	jobsDialogWidth = 100
	// maxVisibleJobOutputRows bounds the output view's viewport.
	maxVisibleJobOutputRows = 20
	// JobOutputTailBytes is how much of each stream the output view asks
	// for: plenty to scroll back through without copying megabytes on
	// every refresh.
	JobOutputTailBytes = 64 * 1024
)

// ActionJobViewOutput asks the UI to load a job's output for the output
// view.
type ActionJobViewOutput struct {
	ID string
}

// ActionJobKill asks the UI to kill a job on the user's behalf.
type ActionJobKill struct {
	ID string
}

// ActionJobSetNotify asks the UI to turn a job's exit report on or off.
type ActionJobSetNotify struct {
	ID     string
	Notify bool
}

type jobsMode int

const (
	jobsModeList jobsMode = iota
	jobsModeConfirmKill
	jobsModeOutput
)

// Jobs lists the workspace's background jobs and shows a job's output. It
// does no IO itself: the UI feeds it jobs and output and acts on the
// actions it returns.
type Jobs struct {
	com    *common.Common
	width  int
	jobs   []shell.JobInfo
	cursor int
	offset int
	mode   jobsMode
	now    func() time.Time

	// Output view state.
	outputID string
	output   []string
	// outputOffset is the first visible output line.
	outputOffset int
	follow       bool

	help   help.Model
	keyMap struct {
		Up       key.Binding
		Down     key.Binding
		Open     key.Binding
		Kill     key.Binding
		Notify   key.Binding
		Confirm  key.Binding
		Cancel   key.Binding
		Follow   key.Binding
		PageUp   key.Binding
		PageDown key.Binding
		Top      key.Binding
		Bottom   key.Binding
		Back     key.Binding
		Close    key.Binding
	}
}

var _ Dialog = (*Jobs)(nil)

// NewJobs creates a new background jobs dialog.
func NewJobs(com *common.Common, jobs []shell.JobInfo) *Jobs {
	m := &Jobs{com: com, now: time.Now, follow: true}
	m.help = help.New()
	m.help.Styles = com.Styles.DialogHelpStyles()

	m.keyMap.Up = key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up"))
	m.keyMap.Down = key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down"))
	m.keyMap.Open = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "output"))
	m.keyMap.Kill = key.NewBinding(key.WithKeys("d", "ctrl+k"), key.WithHelp("d", "kill"))
	m.keyMap.Notify = key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "toggle notify"))
	m.keyMap.Confirm = key.NewBinding(key.WithKeys("y", "Y", "enter"), key.WithHelp("y", "kill"))
	m.keyMap.Cancel = key.NewBinding(key.WithKeys("n", "N", "esc", "alt+esc"), key.WithHelp("n", "cancel"))
	m.keyMap.Follow = key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "follow"))
	m.keyMap.PageUp = key.NewBinding(key.WithKeys("pgup", "b"), key.WithHelp("pgup", "page up"))
	m.keyMap.PageDown = key.NewBinding(key.WithKeys("pgdown", " "), key.WithHelp("pgdn", "page down"))
	m.keyMap.Top = key.NewBinding(key.WithKeys("g", "home"), key.WithHelp("g", "top"))
	m.keyMap.Bottom = key.NewBinding(key.WithKeys("G", "end"), key.WithHelp("G", "bottom"))
	m.keyMap.Back = key.NewBinding(key.WithKeys("esc", "alt+esc"), key.WithHelp("esc", "back"))
	m.keyMap.Close = CloseKey

	m.SetJobs(jobs)
	return m
}

// ID implements Dialog.
func (m *Jobs) ID() string { return JobsID }

// Jobs returns the listed jobs.
func (m *Jobs) Jobs() []shell.JobInfo { return m.jobs }

// SetJobs replaces the listed jobs, newest first, keeping the cursor on
// the same job when it is still listed.
func (m *Jobs) SetJobs(jobs []shell.JobInfo) {
	var selected string
	if job, ok := m.Selected(); ok {
		selected = job.ID
	}
	m.jobs = make([]shell.JobInfo, 0, len(jobs))
	for i := len(jobs) - 1; i >= 0; i-- {
		m.jobs = append(m.jobs, jobs[i])
	}
	m.cursor = min(m.cursor, max(0, len(m.jobs)-1))
	for i, j := range m.jobs {
		if j.ID == selected {
			m.cursor = i
			break
		}
	}
	m.offset = toggleVisibleOffset(m.cursor, m.offset, len(m.jobs), maxVisibleToggleRows)
}

// Selected returns the job under the cursor.
func (m *Jobs) Selected() (shell.JobInfo, bool) {
	if m.cursor < 0 || m.cursor >= len(m.jobs) {
		return shell.JobInfo{}, false
	}
	return m.jobs[m.cursor], true
}

// OutputJobID returns the job whose output is shown, or "" in the list.
func (m *Jobs) OutputJobID() string {
	if m.mode != jobsModeOutput {
		return ""
	}
	return m.outputID
}

// SetOutput updates the output view for job id. Output for any other job
// is ignored, so a slow load cannot overwrite a newer view.
func (m *Jobs) SetOutput(id string, out shell.JobOutput) {
	if m.mode != jobsModeOutput || id != m.outputID {
		return
	}
	text := out.Stdout
	if out.Stderr != "" {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += out.Stderr
	}
	text = strings.TrimRight(ansi.Strip(text), "\n")
	if text == "" {
		m.output = nil
	} else {
		m.output = strings.Split(text, "\n")
	}
	for i, j := range m.jobs {
		if j.ID == id {
			m.jobs[i] = out.Job
		}
	}
	m.clampOutput()
}

func (m *Jobs) maxOutputOffset() int {
	return max(0, len(m.output)-maxVisibleJobOutputRows)
}

func (m *Jobs) clampOutput() {
	if m.follow {
		m.outputOffset = m.maxOutputOffset()
		return
	}
	m.outputOffset = max(0, min(m.outputOffset, m.maxOutputOffset()))
}

func (m *Jobs) scrollOutput(delta int) {
	m.follow = false
	m.outputOffset += delta
	m.clampOutput()
	if m.outputOffset == m.maxOutputOffset() && delta > 0 {
		m.follow = true
	}
}

// HandleMsg implements Dialog.
func (m *Jobs) HandleMsg(msg tea.Msg) Action {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	switch m.mode {
	case jobsModeConfirmKill:
		return m.handleConfirmKey(key)
	case jobsModeOutput:
		return m.handleOutputKey(key)
	default:
		return m.handleListKey(key)
	}
}

func (m *Jobs) handleListKey(msg tea.KeyPressMsg) Action {
	switch {
	case key.Matches(msg, m.keyMap.Up):
		m.cursor = max(0, m.cursor-1)
		m.offset = toggleVisibleOffset(m.cursor, m.offset, len(m.jobs), maxVisibleToggleRows)
	case key.Matches(msg, m.keyMap.Down):
		m.cursor = max(0, min(len(m.jobs)-1, m.cursor+1))
		m.offset = toggleVisibleOffset(m.cursor, m.offset, len(m.jobs), maxVisibleToggleRows)
	case key.Matches(msg, m.keyMap.Open):
		job, ok := m.Selected()
		if !ok {
			return nil
		}
		m.mode = jobsModeOutput
		m.outputID = job.ID
		m.output = nil
		m.outputOffset = 0
		m.follow = true
		return ActionJobViewOutput{ID: job.ID}
	case key.Matches(msg, m.keyMap.Kill):
		if job, ok := m.Selected(); ok && job.Running {
			m.mode = jobsModeConfirmKill
		}
	case key.Matches(msg, m.keyMap.Notify):
		job, ok := m.Selected()
		if !ok {
			return nil
		}
		m.jobs[m.cursor].NotifyOnExit = !job.NotifyOnExit
		return ActionJobSetNotify{ID: job.ID, Notify: !job.NotifyOnExit}
	case key.Matches(msg, m.keyMap.Close):
		return ActionClose{}
	}
	return nil
}

func (m *Jobs) handleConfirmKey(msg tea.KeyPressMsg) Action {
	switch {
	case key.Matches(msg, m.keyMap.Confirm):
		m.mode = jobsModeList
		if job, ok := m.Selected(); ok {
			return ActionJobKill{ID: job.ID}
		}
	case key.Matches(msg, m.keyMap.Cancel):
		m.mode = jobsModeList
	}
	return nil
}

func (m *Jobs) handleOutputKey(msg tea.KeyPressMsg) Action {
	switch {
	case key.Matches(msg, m.keyMap.Up):
		m.scrollOutput(-1)
	case key.Matches(msg, m.keyMap.Down):
		m.scrollOutput(1)
	case key.Matches(msg, m.keyMap.PageUp):
		m.scrollOutput(-maxVisibleJobOutputRows)
	case key.Matches(msg, m.keyMap.PageDown):
		m.scrollOutput(maxVisibleJobOutputRows)
	case key.Matches(msg, m.keyMap.Top):
		m.follow = false
		m.outputOffset = 0
	case key.Matches(msg, m.keyMap.Bottom):
		m.follow = true
		m.clampOutput()
	case key.Matches(msg, m.keyMap.Follow):
		m.follow = !m.follow
		m.clampOutput()
	case key.Matches(msg, m.keyMap.Kill):
		// Back to the list to confirm, like a kill started there.
		if job, ok := m.Selected(); ok && job.Running {
			m.mode = jobsModeConfirmKill
			m.outputID = ""
			m.output = nil
		}
	case key.Matches(msg, m.keyMap.Notify):
		if job, ok := m.Selected(); ok {
			m.jobs[m.cursor].NotifyOnExit = !job.NotifyOnExit
			return ActionJobSetNotify{ID: job.ID, Notify: !job.NotifyOnExit}
		}
	case key.Matches(msg, m.keyMap.Back):
		m.mode = jobsModeList
		m.outputID = ""
		m.output = nil
	}
	return nil
}

// Draw implements Dialog.
func (m *Jobs) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := m.com.Styles
	m.width = max(0, min(jobsDialogWidth, area.Dx()-t.Dialog.View.GetHorizontalBorderSize()))
	DrawCenter(scr, area, m.dialogContent())
	return nil
}

func (m *Jobs) dialogContent() string {
	t := m.com.Styles
	innerWidth := m.width - t.Dialog.View.GetHorizontalFrameSize()
	rc := NewRenderContext(t, m.width)
	rc.Title = "Background Jobs"
	switch m.mode {
	case jobsModeOutput:
		if job, ok := m.Selected(); ok {
			rc.Title = "Job " + job.ID
			rc.TitleInfo = " " + m.statusText(job)
		}
		rc.AddPart(m.outputContent(innerWidth))
	default:
		running := 0
		for _, j := range m.jobs {
			if j.Running {
				running++
			}
		}
		rc.TitleInfo = t.Dialog.SecondaryText.Render(fmt.Sprintf(" %d running", running))
		rc.AddPart(m.listContent(innerWidth))
		if m.mode == jobsModeConfirmKill {
			if job, ok := m.Selected(); ok {
				rc.AddPart(t.Dialog.SecondaryText.Width(innerWidth).Padding(0, 1).
					Render(ansi.Truncate(fmt.Sprintf("Kill job %s (%s)? y/n", job.ID, job.Command), innerWidth-2, "…")))
			}
		}
	}
	rc.Help = renderDialogHelp(t, &m.help, m, innerWidth)
	return rc.Render()
}

// statusText describes how a job is doing, e.g. "running 2m 3s" or
// "exit 1 after 4s".
func (m *Jobs) statusText(job shell.JobInfo) string {
	now := m.now()
	elapsed := common.FormatDuration(job.Duration(now))
	if job.Running {
		return "running " + elapsed
	}
	switch job.Reason {
	case shell.ExitReasonExited, "":
		return fmt.Sprintf("exit %d after %s", job.ExitCode, elapsed)
	default:
		return fmt.Sprintf("%s after %s", job.Reason, elapsed)
	}
}

func (m *Jobs) statusGlyph(job shell.JobInfo) (string, lipgloss.Style) {
	t := m.com.Styles
	switch {
	case job.Running:
		return styles.ToolPending, t.Tool.IconPending
	case job.Reason == shell.ExitReasonExited && job.ExitCode == 0:
		return styles.ToolSuccess, t.Tool.IconSuccess
	case job.Reason == shell.ExitReasonExited:
		return styles.ToolError, t.Tool.IconError
	default:
		return styles.ToolPending, t.Tool.IconCancelled
	}
}

// rowText renders a job's row as plain text: status, ID, time, timeout,
// notify flag, then the command and description filling the rest.
func (m *Jobs) rowText(job shell.JobInfo, width int) string {
	now := m.now()
	timeout := ""
	if left := job.TimeoutRemaining(now); left > 0 {
		timeout = "⏱ " + common.FormatDuration(left)
	}
	notify := ""
	if job.NotifyOnExit {
		notify = "notify"
	}
	status := m.statusText(job)
	head := fmt.Sprintf("%-4s %-22s %-10s %-6s ", job.ID, ansi.Truncate(status, 22, "…"), timeout, notify)
	cmd := job.Command
	if job.Description != "" {
		cmd += " — " + job.Description
	}
	cmd = strings.Join(strings.Fields(cmd), " ")
	return head + ansi.Truncate(cmd, max(0, width-ansi.StringWidth(head)), "…")
}

func (m *Jobs) listContent(innerWidth int) string {
	t := m.com.Styles
	if len(m.jobs) == 0 {
		return t.Dialog.SecondaryText.Width(innerWidth).Padding(0, 1).
			Render("No background jobs.")
	}

	visible := min(maxVisibleToggleRows, len(m.jobs))
	first := max(0, min(m.offset, len(m.jobs)-visible))
	last := min(len(m.jobs), first+visible)

	rowWidth := max(0, innerWidth-2)
	if len(m.jobs) > visible {
		rowWidth = max(0, rowWidth-scrollbarColumnWidth)
	}
	rows := make([]string, 0, visible)
	for i := first; i < last; i++ {
		job := m.jobs[i]
		glyph, glyphStyle := m.statusGlyph(job)
		text := m.rowText(job, max(0, rowWidth-2))
		pad := strings.Repeat(" ", max(0, rowWidth-2-ansi.StringWidth(text)))
		if i == m.cursor {
			// Plain text through the selection style so inner resets do
			// not clear the highlight.
			rows = append(rows, t.Dialog.SelectedItem.Render(glyph+" "+text+pad))
			continue
		}
		row := glyphStyle.Render(glyph) + " " + t.Dialog.NormalItem.UnsetPadding().Render(text) + pad
		rows = append(rows, lipgloss.NewStyle().Padding(0, 1).Render(row))
	}
	return joinToggleRows(t, rows, len(m.jobs), visible, first)
}

func (m *Jobs) outputContent(innerWidth int) string {
	t := m.com.Styles
	lineWidth := max(0, innerWidth-2-scrollbarColumnWidth)
	var header string
	if job, ok := m.Selected(); ok {
		header = t.Dialog.SecondaryText.Width(innerWidth).Padding(0, 1).
			Render(ansi.Truncate("$ "+strings.Join(strings.Fields(job.Command), " "), innerWidth-2, "…"))
	}
	if len(m.output) == 0 {
		return lipgloss.JoinVertical(lipgloss.Left, header, "",
			t.Dialog.SecondaryText.Width(innerWidth).Padding(0, 1).Render("No output yet."), "")
	}
	visible := min(maxVisibleJobOutputRows, len(m.output))
	first := max(0, min(m.outputOffset, len(m.output)-visible))
	rows := make([]string, 0, visible)
	for _, line := range m.output[first : first+visible] {
		line = ansi.Truncate(strings.ReplaceAll(line, "\t", "    "), lineWidth, "…")
		line += strings.Repeat(" ", max(0, lineWidth-ansi.StringWidth(line)))
		rows = append(rows, lipgloss.NewStyle().Padding(0, 1).Render(t.Dialog.NormalItem.UnsetPadding().Render(line)))
	}
	return lipgloss.JoinVertical(lipgloss.Left, header, joinToggleRows(t, rows, len(m.output), visible, first))
}

// FullHelp implements help.KeyMap.
func (m *Jobs) FullHelp() [][]key.Binding {
	return [][]key.Binding{m.ShortHelp()}
}

// ShortHelp implements help.KeyMap.
func (m *Jobs) ShortHelp() []key.Binding {
	switch m.mode {
	case jobsModeConfirmKill:
		return []key.Binding{m.keyMap.Confirm, m.keyMap.Cancel}
	case jobsModeOutput:
		follow := m.keyMap.Follow
		if m.follow {
			follow.SetHelp("f", "unfollow")
		}
		return []key.Binding{m.keyMap.Up, m.keyMap.Down, follow, m.keyMap.Kill, m.keyMap.Notify, m.keyMap.Back}
	default:
		return []key.Binding{m.keyMap.Up, m.keyMap.Down, m.keyMap.Open, m.keyMap.Kill, m.keyMap.Notify, m.keyMap.Close}
	}
}

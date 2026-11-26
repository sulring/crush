package model

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// jobsRefreshInterval is how often an open jobs dialog refreshes, so
// running times and followed output stay live between job events.
const jobsRefreshInterval = time.Second

// jobsLoadedMsg carries a fresh list of the workspace's background jobs.
type jobsLoadedMsg struct {
	jobs []shell.JobInfo
	err  error
}

// jobOutputLoadedMsg carries a job's output for the jobs dialog.
type jobOutputLoadedMsg struct {
	id     string
	output shell.JobOutput
	err    error
}

// jobsTickMsg refreshes an open jobs dialog.
type jobsTickMsg struct{}

// refreshJobs loads the workspace's background jobs.
func (m *UI) refreshJobs() tea.Cmd {
	ws := m.com.Workspace
	if ws == nil {
		return nil
	}
	return func() tea.Msg {
		jobs, err := ws.JobsList(context.Background(), "")
		return jobsLoadedMsg{jobs: jobs, err: err}
	}
}

// applyJobs mirrors a loaded job list into the UI and an open dialog.
func (m *UI) applyJobs(msg jobsLoadedMsg) {
	if msg.err != nil {
		return
	}
	m.jobs = msg.jobs
	if d, ok := m.dialog.Dialog(dialog.JobsID).(*dialog.Jobs); ok {
		d.SetJobs(msg.jobs)
	}
}

// loadJobOutput loads the end of a job's output for the jobs dialog.
func (m *UI) loadJobOutput(id string) tea.Cmd {
	ws := m.com.Workspace
	return func() tea.Msg {
		out, err := ws.JobOutput(context.Background(), id, dialog.JobOutputTailBytes)
		return jobOutputLoadedMsg{id: id, output: out, err: err}
	}
}

func (m *UI) applyJobOutput(msg jobOutputLoadedMsg) {
	if msg.err != nil {
		return
	}
	if d, ok := m.dialog.Dialog(dialog.JobsID).(*dialog.Jobs); ok {
		d.SetOutput(msg.id, msg.output)
	}
}

// killJob stops a job on the user's behalf.
func (m *UI) killJob(id string) tea.Cmd {
	ws := m.com.Workspace
	return tea.Sequence(func() tea.Msg {
		if err := ws.JobKill(context.Background(), id); err != nil {
			return util.NewErrorMsg(fmt.Errorf("kill job %s: %w", id, err))
		}
		return util.NewInfoMsg(fmt.Sprintf("Killed job %s", id))
	}, m.refreshJobs())
}

// setJobNotify turns a job's exit report on or off.
func (m *UI) setJobNotify(id string, notify bool) tea.Cmd {
	ws := m.com.Workspace
	return tea.Sequence(func() tea.Msg {
		if err := ws.JobSetNotify(context.Background(), id, notify); err != nil {
			return util.NewErrorMsg(fmt.Errorf("set notify for job %s: %w", id, err))
		}
		state := "off"
		if notify {
			state = "on"
		}
		return util.NewInfoMsg(fmt.Sprintf("Exit report for job %s turned %s", id, state))
	}, m.refreshJobs())
}

// openJobsDialog opens the background jobs dialog and starts its refresh
// tick.
func (m *UI) openJobsDialog() tea.Cmd {
	if m.dialog.ContainsDialog(dialog.JobsID) {
		m.dialog.BringToFront(dialog.JobsID)
		return m.refreshJobs()
	}
	m.dialog.OpenDialog(dialog.NewJobs(m.com, m.jobs))
	return tea.Batch(m.refreshJobs(), jobsTickCmd())
}

func jobsTickCmd() tea.Cmd {
	return tea.Tick(jobsRefreshInterval, func(time.Time) tea.Msg { return jobsTickMsg{} })
}

// jobsTick refreshes the open jobs dialog and schedules the next tick; it
// stops once the dialog is closed.
func (m *UI) jobsTick() tea.Cmd {
	d, ok := m.dialog.Dialog(dialog.JobsID).(*dialog.Jobs)
	if !ok {
		return nil
	}
	cmds := []tea.Cmd{m.refreshJobs(), jobsTickCmd()}
	if id := d.OutputJobID(); id != "" {
		cmds = append(cmds, m.loadJobOutput(id))
	}
	return tea.Batch(cmds...)
}

// sessionRunningJobs returns the running background jobs the current
// session started.
func (m *UI) sessionRunningJobs() []shell.JobInfo {
	if m.session == nil {
		return nil
	}
	var running []shell.JobInfo
	for _, j := range m.jobs {
		if j.Running && j.SessionID == m.session.ID {
			running = append(running, j)
		}
	}
	return running
}

// jobsInfo renders the sidebar's background jobs section. It renders empty
// while the session has no running jobs.
func (m *UI) jobsInfo(jobs []shell.JobInfo, width, maxItems int) string {
	if len(jobs) == 0 {
		return ""
	}
	t := m.com.Styles
	title := common.Section(t, t.Resource.Heading.Render(fmt.Sprintf("Background Jobs (%d)", len(jobs))), width)

	now := time.Now()
	rows := make([]string, 0, len(jobs))
	for _, j := range jobs {
		desc := j.Description
		if desc == "" {
			desc = j.Command
		}
		rows = append(rows, common.Status(t, common.StatusOpts{
			Icon:             t.Resource.WorkingIcon.Render(subAgentSpinner(now)),
			Title:            t.Tool.AgentLabel.Render("#" + j.ID),
			Description:      desc,
			DescriptionColor: t.Resource.DefaultTitleFg,
			ExtraContent:     t.Resource.RowDescBase.Foreground(t.Resource.DefaultDescFg).Render(common.FormatDuration(j.Duration(now))),
		}, width))
	}
	rows = truncateRows(rows, maxItems, t.Resource.AdditionalText)
	return lipgloss.NewStyle().Width(width).Render(fmt.Sprintf(
		"%s\n\n%s", title, lipgloss.JoinVertical(lipgloss.Left, rows...),
	))
}

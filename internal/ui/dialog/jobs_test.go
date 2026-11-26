package dialog

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

var jobsTestNow = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func newJobsForTest(jobs []shell.JobInfo) *Jobs {
	s := styles.CharmtonePantera()
	m := NewJobs(&common.Common{Styles: &s}, jobs)
	m.now = func() time.Time { return jobsTestNow }
	m.width = jobsDialogWidth
	return m
}

func testJobs() []shell.JobInfo {
	return []shell.JobInfo{
		{
			ID: "001", Command: "go test ./...", Description: "run tests",
			StartedAt: jobsTestNow.Add(-90 * time.Second), CompletedAt: jobsTestNow.Add(-30 * time.Second),
			Reason: shell.ExitReasonExited, ExitCode: 1,
		},
		{
			ID: "002", Command: "npm run dev", StartedAt: jobsTestNow.Add(-2 * time.Minute),
			Running: true, NotifyOnExit: true, Timeout: 10 * time.Minute,
		},
	}
}

func press(m *Jobs, k string) Action {
	var msg tea.KeyPressMsg
	switch k {
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEscape}
	default:
		msg = tea.KeyPressMsg{Code: rune(k[0]), Text: k}
	}
	return m.HandleMsg(msg)
}

func TestJobs_ListsNewestFirst(t *testing.T) {
	t.Parallel()
	m := newJobsForTest(testJobs())
	job, ok := m.Selected()
	require.True(t, ok)
	require.Equal(t, "002", job.ID)

	view := ansi.Strip(m.dialogContent())
	require.Contains(t, view, "1 running")
	require.Contains(t, view, "running 2m 0s")
	require.Contains(t, view, "exit 1 after 1m 0s")
	require.Contains(t, view, "⏱ 8m 0s")
	require.Contains(t, view, "notify")
	require.Contains(t, view, "go test ./... — run tests")
}

func TestJobs_NavigateNotifyAndKill(t *testing.T) {
	t.Parallel()
	m := newJobsForTest(testJobs())

	action := press(m, "n")
	require.Equal(t, ActionJobSetNotify{ID: "002", Notify: false}, action)
	require.False(t, m.Jobs()[0].NotifyOnExit, "toggle shows at once")

	// Kill asks first, and y confirms.
	require.Nil(t, press(m, "d"))
	require.Contains(t, ansi.Strip(m.dialogContent()), "Kill job 002")
	require.Equal(t, ActionJobKill{ID: "002"}, press(m, "y"))

	// A cancelled confirmation kills nothing.
	require.Nil(t, press(m, "d"))
	require.Nil(t, press(m, "n"))

	// Finished jobs cannot be killed.
	require.Nil(t, press(m, "j"))
	job, _ := m.Selected()
	require.Equal(t, "001", job.ID)
	require.Nil(t, press(m, "d"))
	require.Equal(t, jobsModeList, m.mode)

	require.IsType(t, ActionClose{}, press(m, "esc"))
}

func TestJobs_OutputViewFollowsAndScrolls(t *testing.T) {
	t.Parallel()
	m := newJobsForTest(testJobs())
	require.Equal(t, ActionJobViewOutput{ID: "002"}, press(m, "enter"))
	require.Equal(t, "002", m.OutputJobID())

	lines := make([]string, 50)
	for i := range lines {
		lines[i] = "line " + string(rune('A'+i%26))
	}
	m.SetOutput("002", shell.JobOutput{Job: testJobs()[1], Stdout: strings.Join(lines, "\n")})
	require.Equal(t, 30, m.outputOffset, "follow pins the view to the end")

	// Output for another job is ignored.
	m.SetOutput("001", shell.JobOutput{Stdout: "other"})
	require.Len(t, m.output, 50)

	press(m, "k")
	require.False(t, m.follow)
	require.Equal(t, 29, m.outputOffset)
	press(m, "g")
	require.Equal(t, 0, m.outputOffset)
	press(m, "f")
	require.True(t, m.follow)
	require.Equal(t, 30, m.outputOffset)

	require.Nil(t, press(m, "esc"))
	require.Empty(t, m.OutputJobID(), "esc goes back to the list")
}

func TestJobs_SetJobsKeepsSelection(t *testing.T) {
	t.Parallel()
	m := newJobsForTest(testJobs())
	press(m, "j")
	jobs := append(testJobs(), shell.JobInfo{ID: "003", Command: "sleep 9", Running: true, StartedAt: jobsTestNow})
	m.SetJobs(jobs)
	job, _ := m.Selected()
	require.Equal(t, "001", job.ID)
}

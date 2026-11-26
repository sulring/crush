package chat

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// jobReportSeq provides unique IDs for JobReportItems.
var jobReportSeq atomic.Int64

// JobReportItem renders a background job's exit report. Like a subagent
// report it reads as a tool call: a header naming the job and how it ended,
// with a collapsed tail of its output.
type JobReportItem struct {
	*list.Versioned
	*highlightableMessageItem
	*cachedMessageItem
	*focusableMessageItem

	id              string
	report          message.JobReport
	expandedContent bool
	sty             *styles.Styles
}

var _ MessageItem = (*JobReportItem)(nil)

// NewJobReportItem creates a [JobReportItem].
func NewJobReportItem(sty *styles.Styles, report message.JobReport) MessageItem {
	v := list.NewVersioned()
	return &JobReportItem{
		Versioned:                v,
		highlightableMessageItem: defaultHighlighter(sty, v),
		cachedMessageItem:        &cachedMessageItem{},
		focusableMessageItem:     newFocusableMessageItem(v),
		id:                       fmt.Sprintf("jobreport-%d-%s", jobReportSeq.Add(1), report.JobID),
		report:                   report,
		sty:                      sty,
	}
}

func (j *JobReportItem) ID() string { return j.id }

func (j *JobReportItem) FilterValue() string {
	return j.report.Command + " " + j.report.OutputTail
}

// ToggleExpanded toggles between the collapsed and full output tail.
func (j *JobReportItem) ToggleExpanded() bool {
	j.expandedContent = !j.expandedContent
	j.clearCache()
	j.Bump()
	return j.expandedContent
}

// HandleMouseClick implements MouseClickable so clicks select this item.
func (j *JobReportItem) HandleMouseClick(btn ansi.MouseButton, x, y int) bool {
	return btn == ansi.MouseLeft
}

// HandleKeyEvent implements KeyEventHandler for copying the output.
func (j *JobReportItem) HandleKeyEvent(key tea.KeyMsg) (bool, tea.Cmd) {
	switch key.String() {
	case "c", "y":
		return true, common.CopyToClipboard(ansi.Strip(j.report.OutputTail), "Job output copied to clipboard")
	}
	return false, nil
}

func (j *JobReportItem) Render(width int) string {
	prefix := j.sty.Messages.ToolCallBlurred.Render()
	if j.focused {
		prefix = j.sty.Messages.ToolCallFocused.Render()
	}
	lines := strings.Split(j.RawRender(width-MessageLeftPaddingTotal), "\n")
	for i, ln := range lines {
		lines[i] = prefix + ln
	}
	out := strings.Join(lines, "\n")
	return j.renderHighlighted(out, width, lipgloss.Height(out))
}

func (j *JobReportItem) RawRender(width int) string {
	cappedWidth := cappedMessageWidth(width)
	if cached, _, ok := j.getCachedRender(cappedWidth); ok {
		return cached
	}

	status := ToolStatusSuccess
	if j.report.Failed() {
		status = ToolStatusError
	}
	header := toolHeader(j.sty, status, "Job Report", cappedWidth, nil,
		j.report.Command, "id", j.report.JobID, "status", JobReportStatus(j.report))

	body := ""
	if j.report.OutputTail != "" {
		bodyWidth := cappedWidth - toolBodyLeftPaddingTotal
		body = renderPlainToolOutput(j.sty, j.report.OutputTail, bodyWidth, j.expandedContent, true)
	}
	out := joinToolParts(header, body)
	j.setCachedRender(out, cappedWidth, lipgloss.Height(out))
	return out
}

// JobReportStatus summarizes how a job ended, e.g. "exit 1 after 3s".
func JobReportStatus(r message.JobReport) string {
	var status string
	switch r.Reason {
	case "", "exited":
		status = fmt.Sprintf("exit %d", r.ExitCode)
	default:
		status = r.Reason
	}
	if r.Duration > 0 {
		status += " after " + r.Duration.Round(time.Second).String()
	}
	return status
}

// JobReportTitle renders a one-line title for a queued job report.
func JobReportTitle(sty *styles.Styles, r message.JobReport) string {
	title := sty.Tool.NameNormal.Render("Job Report") + " " +
		sty.Tool.AgentLabel.Render("#"+r.JobID)
	if r.Reason != "" {
		title += " " + sty.Tool.ParamMain.Render(JobReportStatus(r))
	}
	if r.Command != "" {
		title += " " + sty.Tool.Description.Render(r.Command)
	}
	return title
}

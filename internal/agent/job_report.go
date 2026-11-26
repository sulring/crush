package agent

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/x/ansi"
)

const (
	// jobReportMaxLines and jobReportMaxBytes bound the output tail an exit
	// report carries; the full output is spilled to a file when cut.
	jobReportMaxLines = 40
	jobReportMaxBytes = 4096
	// maxSessionDepth bounds walks up the session parent chain.
	maxSessionDepth = 16
)

// jobHooks connects the bash and job tools to this coordinator. Exit
// reports only make sense when someone is there to act on them, so headless
// runs never get them.
func (c *coordinator) jobHooks() *tools.JobHooks {
	hooks := &tools.JobHooks{CanAccess: c.canAccessJob, Env: c.agentEnv}
	if c.interactive {
		hooks.OnExit = c.reportJobExit
	}
	return hooks
}

// canAccessJob reports whether callerSessionID is an ancestor of
// jobSessionID, as a parent is of the subagents it started.
func (c *coordinator) canAccessJob(ctx context.Context, callerSessionID, jobSessionID string) bool {
	id := jobSessionID
	for range maxSessionDepth {
		sess, err := c.sessions.Get(ctx, id)
		if err != nil || sess.ParentSessionID == "" {
			return false
		}
		if sess.ParentSessionID == callerSessionID {
			return true
		}
		id = sess.ParentSessionID
	}
	return false
}

// topLevelSession returns the root of sessionID's parent chain.
func (c *coordinator) topLevelSession(ctx context.Context, sessionID string) string {
	id := sessionID
	for range maxSessionDepth {
		sess, err := c.sessions.Get(ctx, id)
		if err != nil || sess.ParentSessionID == "" {
			return id
		}
		id = sess.ParentSessionID
	}
	return id
}

// reportJobExit delivers a background job's exit report to the session
// that started it. It runs on the job's exit watcher goroutine.
func (c *coordinator) reportJobExit(job *shell.BackgroundShell) {
	report := buildJobReport(job, c.cfg.Config().Options.DataDirectory)
	c.deliverJobReport(context.Background(), job.SessionID, report)
}

// deliverJobReport hands report to the subagent that started the job if it
// is still running, and otherwise wakes the top-level session above it the
// way a subagent report does: folded into a turn in progress, or starting
// one. If waking fails the report is still recorded in the transcript.
func (c *coordinator) deliverJobReport(ctx context.Context, sessionID string, report message.JobReport) {
	if sessionID == "" {
		return
	}
	if agent, ok := c.liveSubAgent(sessionID); ok {
		call, err := c.subAgentCall(agent, sessionID, report.PromptText())
		if err == nil {
			call.Report = report
			call.QueueOnly = true
			if _, err = agent.Run(ctx, call); err == nil {
				return
			}
		}
		if !errors.Is(err, ErrSessionIdle) {
			slog.Warn("Failed to hand a job report to its subagent", "job", report.JobID, "session", sessionID, "error", err)
		}
	}

	target := c.topLevelSession(ctx, sessionID)
	if _, err := c.runReport(ctx, target, report); err != nil {
		slog.Error("Failed to wake the session with a job report", "job", report.JobID, "session", target, "error", err)
		if !c.jobReportRecorded(ctx, target, report) {
			if _, err := c.messages.Create(ctx, target, message.CreateMessageParams{
				Role:  message.User,
				Parts: []message.ContentPart{report},
			}); err != nil {
				slog.Error("Failed to record job report", "job", report.JobID, "session", target, "error", err)
			}
		}
	}
}

// jobReportRecorded reports whether report is already in the session's
// transcript, as it is when the turn it started failed after writing it.
func (c *coordinator) jobReportRecorded(ctx context.Context, sessionID string, report message.JobReport) bool {
	msgs, err := c.messages.List(ctx, sessionID)
	if err != nil {
		return false
	}
	for _, msg := range slices.Backward(msgs) {
		if slices.Contains(msg.JobReports(), report) {
			return true
		}
	}
	return false
}

// liveSubAgent returns the agent running sessionID as a subagent right now,
// blocking or detached.
func (c *coordinator) liveSubAgent(sessionID string) (SessionAgent, bool) {
	c.subSessionsMu.Lock()
	agent, ok := c.blockingSubAgents[sessionID]
	c.subSessionsMu.Unlock()
	if ok {
		return agent, true
	}
	for entry := range c.dispatched.Seq() {
		if entry.SessionID == sessionID && entry.running() {
			if agent := entry.runner(); agent != nil {
				return agent, true
			}
		}
	}
	return nil, false
}

// trackBlockingSubAgent marks sessionID as a live subagent session run by
// agent until the returned func is called.
func (c *coordinator) trackBlockingSubAgent(sessionID string, agent SessionAgent) func() {
	untrack := c.trackSubSession(sessionID)
	c.subSessionsMu.Lock()
	if c.blockingSubAgents == nil {
		c.blockingSubAgents = map[string]SessionAgent{}
	}
	c.blockingSubAgents[sessionID] = agent
	c.subSessionsMu.Unlock()
	return func() {
		c.subSessionsMu.Lock()
		delete(c.blockingSubAgents, sessionID)
		c.subSessionsMu.Unlock()
		untrack()
	}
}

// buildJobReport snapshots a finished job into the report the agent reads.
func buildJobReport(job *shell.BackgroundShell, spillDir string) message.JobReport {
	info := job.Info()
	stdout, stderr, _, _ := job.GetOutput()
	output := stdout
	if stderr != "" {
		if output != "" && !strings.HasSuffix(output, "\n") {
			output += "\n"
		}
		output += stderr
	}
	output = redact.String(ansi.Strip(strings.TrimRight(output, "\n")))

	tail, cut := tailOutput(output, jobReportMaxLines, jobReportMaxBytes)
	var path string
	if cut {
		if p, err := shell.SpillOutput(output, spillDir); err == nil {
			path = p
		} else {
			slog.Debug("Could not spill job output", "job", info.ID, "error", err)
		}
	}
	return message.JobReport{
		JobID:       info.ID,
		Command:     info.Command,
		Description: info.Description,
		ExitCode:    info.ExitCode,
		Reason:      string(info.Reason),
		Duration:    info.Duration(time.Now()).Round(time.Millisecond),
		OutputTail:  tail,
		OutputPath:  path,
	}
}

// tailOutput keeps at most the last maxLines lines and maxBytes bytes of
// output, and reports whether anything was cut.
func tailOutput(output string, maxLines, maxBytes int) (string, bool) {
	cut := false
	if len(output) > maxBytes {
		output = output[len(output)-maxBytes:]
		// Start on a whole line, and so on a whole rune.
		if i := strings.IndexByte(output, '\n'); i >= 0 {
			output = output[i+1:]
		}
		cut = true
	}
	if lines := strings.Split(output, "\n"); len(lines) > maxLines {
		output = strings.Join(lines[len(lines)-maxLines:], "\n")
		cut = true
	}
	return output, cut
}

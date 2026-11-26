package tools

import (
	"context"
	"fmt"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/shell"
)

// JobHooks connects background jobs to the agent that started them. The
// tools package cannot reach the coordinator, so it is handed these
// callbacks instead. A nil *JobHooks, or a nil field, disables that hook.
type JobHooks struct {
	// OnExit is called at most once for a background job that asked to be
	// reported when it exits and whose final status the agent has not
	// already seen.
	OnExit func(job *shell.BackgroundShell)
	// CanAccess reports whether callerSessionID may read or stop a job
	// started by jobSessionID, such as a job one of its subagents started.
	// Jobs are always reachable from the session that started them.
	CanAccess func(ctx context.Context, callerSessionID, jobSessionID string) bool
	// Env returns the environment for the commands the agent runs, with
	// credentials removed. Nil inherits Crush's own environment.
	Env func() []string
}

// jobNotifyGrace is how long the exit watcher waits after a job finishes
// before reporting it, so a job_output call that was already waiting on the
// job can mark it consumed first and the agent is not told twice.
var jobNotifyGrace = 500 * time.Millisecond

// watchJobExit arms the exit report for a job that moved to the
// background. Whether a report is sent is decided when the job exits, so
// toggling notify_on_exit afterwards still takes effect.
func watchJobExit(job *shell.BackgroundShell, hooks *JobHooks) {
	if hooks == nil || hooks.OnExit == nil {
		return
	}
	go func() {
		<-job.Done()
		time.Sleep(jobNotifyGrace)
		if job.ClaimNotification() {
			hooks.OnExit(job)
		}
	}()
}

// jobAccessError returns an error response when the calling session may
// not touch job, or nil when it may.
func jobAccessError(ctx context.Context, hooks *JobHooks, job *shell.BackgroundShell) *fantasy.ToolResponse {
	caller := GetSessionFromContext(ctx)
	if job.SessionID == "" || caller == job.SessionID {
		return nil
	}
	if hooks != nil && hooks.CanAccess != nil && hooks.CanAccess(ctx, caller, job.SessionID) {
		return nil
	}
	resp := fantasy.NewTextErrorResponse(fmt.Sprintf(
		"background shell %s was started by another session; only jobs started in this session or by its subagents can be read or stopped",
		job.ID,
	))
	return &resp
}

// jobNotifyNote tells the model how it learns about a background job's exit.
func jobNotifyNote(job *shell.BackgroundShell) string {
	var note string
	if job.NotifyOnExit() {
		note = "You will receive a <background-job-report> automatically when it exits, which wakes you even if you are idle: do not poll job_output or sleep waiting for it. Use job_output only for intermediate output, or job_kill to stop it."
	} else {
		note = "You will not be notified when it exits. Use job_output to view its output or job_kill to terminate it."
	}
	if job.Timeout > 0 {
		note += fmt.Sprintf(" It will be killed if it is still running after %s.", job.Timeout)
	}
	return note
}

// timeoutNote describes a job killed by its timeout, or returns "".
func timeoutNote(job *shell.BackgroundShell) string {
	if job.Reason() != shell.ExitReasonTimeout {
		return ""
	}
	return fmt.Sprintf("Command timed out after %s and was killed", job.Timeout)
}

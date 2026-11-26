package proto

import (
	"time"

	"github.com/charmbracelet/crush/internal/shell"
)

// JobInfo is the wire form of a background job snapshot.
type JobInfo struct {
	ID          string    `json:"id"`
	SessionID   string    `json:"session_id,omitempty"`
	Command     string    `json:"command"`
	Description string    `json:"description,omitempty"`
	WorkingDir  string    `json:"working_dir,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at,omitzero"`
	// TimeoutMs is 0 when the job has no time limit.
	TimeoutMs    int64  `json:"timeout_ms,omitempty"`
	NotifyOnExit bool   `json:"notify_on_exit"`
	Running      bool   `json:"running"`
	ExitCode     int    `json:"exit_code"`
	Reason       string `json:"reason,omitempty"`
	Notified     bool   `json:"notified,omitempty"`
	Consumed     bool   `json:"consumed,omitempty"`
}

// JobEvent is the wire form of a background job lifecycle event.
type JobEvent struct {
	Type string  `json:"type"`
	Job  JobInfo `json:"job"`
}

// JobOutput is a background job's snapshot together with its output.
type JobOutput struct {
	Job    JobInfo `json:"job"`
	Stdout string  `json:"stdout"`
	Stderr string  `json:"stderr"`
}

// JobNotifyRequest turns a job's exit report on or off.
type JobNotifyRequest struct {
	Notify bool `json:"notify"`
}

// JobInfoFromShell converts a job snapshot to its wire form.
func JobInfoFromShell(j shell.JobInfo) JobInfo {
	return JobInfo{
		ID:           j.ID,
		SessionID:    j.SessionID,
		Command:      j.Command,
		Description:  j.Description,
		WorkingDir:   j.WorkingDir,
		StartedAt:    j.StartedAt,
		CompletedAt:  j.CompletedAt,
		TimeoutMs:    j.Timeout.Milliseconds(),
		NotifyOnExit: j.NotifyOnExit,
		Running:      j.Running,
		ExitCode:     j.ExitCode,
		Reason:       string(j.Reason),
		Notified:     j.Notified,
		Consumed:     j.Consumed,
	}
}

// ToShell converts the wire form back to a job snapshot.
func (j JobInfo) ToShell() shell.JobInfo {
	return shell.JobInfo{
		ID:           j.ID,
		SessionID:    j.SessionID,
		Command:      j.Command,
		Description:  j.Description,
		WorkingDir:   j.WorkingDir,
		StartedAt:    j.StartedAt,
		CompletedAt:  j.CompletedAt,
		Timeout:      time.Duration(j.TimeoutMs) * time.Millisecond,
		NotifyOnExit: j.NotifyOnExit,
		Running:      j.Running,
		ExitCode:     j.ExitCode,
		Reason:       shell.ExitReason(j.Reason),
		Notified:     j.Notified,
		Consumed:     j.Consumed,
	}
}

// JobInfosFromShell converts a list of job snapshots to their wire form.
func JobInfosFromShell(jobs []shell.JobInfo) []JobInfo {
	out := make([]JobInfo, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, JobInfoFromShell(j))
	}
	return out
}

// JobOutputFromShell converts a job's output snapshot to its wire form.
func JobOutputFromShell(o shell.JobOutput) JobOutput {
	return JobOutput{Job: JobInfoFromShell(o.Job), Stdout: o.Stdout, Stderr: o.Stderr}
}

// ToShell converts the wire form back to a job output snapshot.
func (o JobOutput) ToShell() shell.JobOutput {
	return shell.JobOutput{Job: o.Job.ToShell(), Stdout: o.Stdout, Stderr: o.Stderr}
}

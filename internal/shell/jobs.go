package shell

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/charmbracelet/crush/internal/pubsub"
)

// ExitReason records why a background job stopped.
type ExitReason string

const (
	// ExitReasonExited means the command finished on its own.
	ExitReasonExited ExitReason = "exited"
	// ExitReasonKilledByAgent means the agent stopped the job.
	ExitReasonKilledByAgent ExitReason = "killed-by-agent"
	// ExitReasonKilledByUser means the user stopped the job.
	ExitReasonKilledByUser ExitReason = "killed-by-user"
	// ExitReasonTimeout means the job ran past its timeout.
	ExitReasonTimeout ExitReason = "timeout"
	// ExitReasonShutdown means Crush shut down while the job ran.
	ExitReasonShutdown ExitReason = "crush-shutdown"
)

// JobInfo is a point-in-time snapshot of a background job.
type JobInfo struct {
	ID          string
	SessionID   string
	Command     string
	Description string
	WorkingDir  string
	StartedAt   time.Time
	// CompletedAt is zero while the job runs.
	CompletedAt time.Time
	// Timeout is 0 when the job has no time limit.
	Timeout      time.Duration
	NotifyOnExit bool
	Running      bool
	// ExitCode and Reason are only meaningful once the job has finished.
	ExitCode int
	Reason   ExitReason
	// Notified is set once an exit report was handed to the agent, and
	// Consumed once the agent saw the final status on its own.
	Notified bool
	Consumed bool
}

// Duration is how long the job ran, or has been running as of now.
func (j JobInfo) Duration(now time.Time) time.Duration {
	if !j.CompletedAt.IsZero() {
		return j.CompletedAt.Sub(j.StartedAt)
	}
	return now.Sub(j.StartedAt)
}

// TimeoutRemaining is how long a running job has left before its timeout
// kills it. It is 0 for a job without a timeout or one that has finished.
func (j JobInfo) TimeoutRemaining(now time.Time) time.Duration {
	if j.Timeout <= 0 || !j.Running {
		return 0
	}
	return max(j.StartedAt.Add(j.Timeout).Sub(now), 0)
}

// JobEventType says what happened to a job.
type JobEventType string

const (
	// JobEventCreated is sent when a job moves to the background.
	JobEventCreated JobEventType = "created"
	// JobEventUpdated is sent when a job's settings change.
	JobEventUpdated JobEventType = "updated"
	// JobEventExited is sent when a background job finishes.
	JobEventExited JobEventType = "exited"
)

// JobEvent describes a change to a background job.
type JobEvent struct {
	Type JobEventType
	Job  JobInfo

	owner any
}

// OwnedBy reports whether the job was started on behalf of owner.
func (e JobEvent) OwnedBy(owner any) bool {
	return e.owner == owner
}

// SubscribeEvents streams job lifecycle events for every owner. Callers
// filter with [JobEvent.OwnedBy].
func (m *BackgroundShellManager) SubscribeEvents(ctx context.Context) <-chan pubsub.Event[JobEvent] {
	return m.broker().Subscribe(ctx)
}

func (m *BackgroundShellManager) broker() *pubsub.Broker[JobEvent] {
	m.eventsOnce.Do(func() {
		m.events = pubsub.NewBroker[JobEvent]()
	})
	return m.events
}

func (m *BackgroundShellManager) publish(t JobEventType, bs *BackgroundShell) {
	m.broker().Publish(pubsub.UpdatedEvent, JobEvent{Type: t, Job: bs.Info(), owner: bs.owner})
}

// ListInfo returns snapshots of the jobs that moved to the background,
// oldest first.
func (m *BackgroundShellManager) ListInfo() []JobInfo {
	return m.listInfo(func(*BackgroundShell) bool { return true })
}

// ListBySession returns snapshots of the background jobs started by any of
// the given sessions, oldest first.
func (m *BackgroundShellManager) ListBySession(sessionIDs ...string) []JobInfo {
	return m.listInfo(func(bs *BackgroundShell) bool {
		return slices.Contains(sessionIDs, bs.SessionID)
	})
}

// ListOwned returns snapshots of the background jobs started on behalf of
// owner, oldest first.
func (m *BackgroundShellManager) ListOwned(owner any) []JobInfo {
	return m.listInfo(func(bs *BackgroundShell) bool { return bs.owner == owner })
}

func (m *BackgroundShellManager) listInfo(keep func(*BackgroundShell) bool) []JobInfo {
	m.mu.Lock()
	shells := make([]*BackgroundShell, 0, len(m.shells))
	for _, bs := range m.shells {
		if bs.IsBackground() && keep(bs) {
			shells = append(shells, bs)
		}
	}
	m.mu.Unlock()

	infos := make([]JobInfo, 0, len(shells))
	for _, bs := range shells {
		infos = append(infos, bs.Info())
	}
	slices.SortFunc(infos, func(a, b JobInfo) int {
		return cmp.Or(a.StartedAt.Compare(b.StartedAt), cmp.Compare(a.ID, b.ID))
	})
	return infos
}

// SetNotifyOnExit changes whether the job's owner is told when it exits.
func (m *BackgroundShellManager) SetNotifyOnExit(id string, notify bool) error {
	bs, ok := m.Get(id)
	if !ok {
		return fmt.Errorf("background shell not found: %s", id)
	}
	if bs.notifyOnExit.Swap(notify) != notify && bs.IsBackground() {
		m.publish(JobEventUpdated, bs)
	}
	return nil
}

// OwnedBy reports whether the job was started on behalf of owner.
func (bs *BackgroundShell) OwnedBy(owner any) bool {
	return bs.owner == owner
}

// MarkBackground records that the job outlived the foreground wait and is
// now a background job: it shows up in listings and its lifecycle events
// are published from here on.
func (bs *BackgroundShell) MarkBackground() {
	if !bs.background.CompareAndSwap(false, true) || bs.manager == nil {
		return
	}
	bs.manager.publish(JobEventCreated, bs)
	if bs.IsDone() {
		// The job may have finished before the flag was set, in which
		// case its own exit event was skipped.
		bs.manager.publish(JobEventExited, bs)
	}
}

// IsBackground reports whether the job moved to the background.
func (bs *BackgroundShell) IsBackground() bool {
	return bs.background.Load()
}

// NotifyOnExit reports whether the job's owner wants to hear when it exits.
func (bs *BackgroundShell) NotifyOnExit() bool {
	return bs.notifyOnExit.Load()
}

// MarkConsumed records that the agent already saw the job's final status,
// so no exit report is needed.
func (bs *BackgroundShell) MarkConsumed() {
	bs.consumed.Store(true)
}

// ClaimNotification reports whether an exit report should be sent for the
// finished job, and marks it notified so it is sent at most once. It
// refuses for a job that is still running, did not ask to be reported,
// whose final status the agent has already seen, or that was stopped
// because Crush shut down.
func (bs *BackgroundShell) ClaimNotification() bool {
	if !bs.IsDone() || !bs.NotifyOnExit() || bs.consumed.Load() {
		return false
	}
	if bs.Reason() == ExitReasonShutdown {
		return false
	}
	return bs.notified.CompareAndSwap(false, true)
}

// Reason reports why the job stopped; it is empty while the job runs.
func (bs *BackgroundShell) Reason() ExitReason {
	bs.reasonMu.Lock()
	defer bs.reasonMu.Unlock()
	return bs.reason
}

// setReason records why the job stopped, unless a reason is already set:
// the first cause wins. It reports whether this call set it.
func (bs *BackgroundShell) setReason(reason ExitReason) bool {
	bs.reasonMu.Lock()
	defer bs.reasonMu.Unlock()
	if bs.reason != "" {
		return false
	}
	bs.reason = reason
	return true
}

// Info returns a snapshot of the job.
func (bs *BackgroundShell) Info() JobInfo {
	info := JobInfo{
		ID:           bs.ID,
		SessionID:    bs.SessionID,
		Command:      bs.Command,
		Description:  bs.Description,
		WorkingDir:   bs.WorkingDir,
		StartedAt:    bs.StartedAt,
		Timeout:      bs.Timeout,
		NotifyOnExit: bs.NotifyOnExit(),
		Running:      !bs.IsDone(),
		Notified:     bs.notified.Load(),
		Consumed:     bs.consumed.Load(),
	}
	if !info.Running {
		info.CompletedAt = bs.endedAt
		info.ExitCode = ExitCode(bs.exitErr)
		info.Reason = bs.Reason()
	}
	return info
}

// ExitError returns the error the command finished with, or nil while it
// runs.
func (bs *BackgroundShell) ExitError() error {
	if !bs.IsDone() {
		return nil
	}
	return bs.exitErr
}

// JobOutput is a job snapshot together with its output.
type JobOutput struct {
	Job    JobInfo
	Stdout string
	Stderr string
}

// Output returns the job's snapshot and output. With tailBytes > 0 only the
// last tailBytes of each stream are returned.
func (bs *BackgroundShell) Output(tailBytes int) JobOutput {
	out := JobOutput{Job: bs.Info()}
	if tailBytes > 0 {
		out.Stdout, out.Stderr = bs.GetOutputTail(tailBytes)
	} else {
		out.Stdout, out.Stderr, _, _ = bs.GetOutput()
	}
	return out
}

package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/shell"
)

// ErrJobNotFound is returned for a job this app did not start.
var ErrJobNotFound = errors.New("background job not found")

// Jobs lists the background jobs this app started, oldest first. A
// non-empty sessionID keeps only that session's jobs.
func (app *App) Jobs(sessionID string) []shell.JobInfo {
	jobs := shell.GetBackgroundShellManager().ListOwned(app)
	if sessionID == "" {
		return jobs
	}
	filtered := jobs[:0]
	for _, j := range jobs {
		if j.SessionID == sessionID {
			filtered = append(filtered, j)
		}
	}
	return filtered
}

// job returns one of this app's background jobs. The shell manager is
// shared by the whole process, so jobs of other workspaces are hidden.
func (app *App) job(id string) (*shell.BackgroundShell, error) {
	job, ok := shell.GetBackgroundShellManager().Get(id)
	if !ok || !job.OwnedBy(app) || !job.IsBackground() {
		return nil, fmt.Errorf("%w: %s", ErrJobNotFound, id)
	}
	return job, nil
}

// JobOutput returns a job's snapshot and output; tailBytes > 0 keeps only
// the end of each stream.
func (app *App) JobOutput(id string, tailBytes int) (shell.JobOutput, error) {
	job, err := app.job(id)
	if err != nil {
		return shell.JobOutput{}, err
	}
	return job.Output(tailBytes), nil
}

// JobKill stops a job on the user's behalf. The job stays listed, and if it
// asked to report its exit, the agent is told the user stopped it.
func (app *App) JobKill(ctx context.Context, id string) error {
	if _, err := app.job(id); err != nil {
		return err
	}
	return shell.GetBackgroundShellManager().Terminate(ctx, id, shell.ExitReasonKilledByUser)
}

// JobSetNotify turns a job's exit report on or off.
func (app *App) JobSetNotify(id string, notify bool) error {
	if _, err := app.job(id); err != nil {
		return err
	}
	return shell.GetBackgroundShellManager().SetNotifyOnExit(id, notify)
}

// subscribeJobEvents forwards lifecycle events of this app's background
// jobs. The shell manager is process-global, so this per-app filter keeps
// another workspace's jobs out of this app's event stream.
func (app *App) subscribeJobEvents(ctx context.Context) <-chan pubsub.Event[shell.JobEvent] {
	raw := shell.GetBackgroundShellManager().SubscribeEvents(ctx)
	scoped := make(chan pubsub.Event[shell.JobEvent], 64)
	go func() {
		defer close(scoped)
		for ev := range raw {
			if !ev.Payload.OwnedBy(app) {
				continue
			}
			select {
			case scoped <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return scoped
}

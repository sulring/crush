package backend

import (
	"context"

	"github.com/charmbracelet/crush/internal/shell"
)

// JobsList lists the background jobs started in the workspace, optionally
// only those of one session.
func (b *Backend) JobsList(workspaceID, sessionID string) ([]shell.JobInfo, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	return ws.Jobs(sessionID), nil
}

// JobOutput returns a workspace job's snapshot and output; tailBytes > 0
// keeps only the end of each stream.
func (b *Backend) JobOutput(workspaceID, jobID string, tailBytes int) (shell.JobOutput, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return shell.JobOutput{}, err
	}
	return ws.JobOutput(jobID, tailBytes)
}

// JobKill stops a workspace job on the user's behalf.
func (b *Backend) JobKill(ctx context.Context, workspaceID, jobID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	return ws.JobKill(ctx, jobID)
}

// JobSetNotify turns a workspace job's exit report on or off.
func (b *Backend) JobSetNotify(workspaceID, jobID string, notify bool) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	return ws.JobSetNotify(jobID, notify)
}

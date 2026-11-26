package tools

import (
	"context"
	_ "embed"
	"fmt"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/shell"
)

const (
	JobKillToolName = "job_kill"
)

//go:embed job_kill.md
var jobKillDescription string

type JobKillParams struct {
	ShellID string `json:"shell_id" description:"The ID of the background shell to terminate"`
}

type JobKillResponseMetadata struct {
	ShellID     string `json:"shell_id"`
	Command     string `json:"command"`
	Description string `json:"description"`
}

// NewJobKillTool returns the job_kill tool. jobs, when non-nil, widens which
// sessions' jobs a caller may stop.
func NewJobKillTool(jobs *JobHooks) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		JobKillToolName,
		jobKillDescription,
		func(ctx context.Context, params JobKillParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.ShellID == "" {
				return fantasy.NewTextErrorResponse("missing shell_id"), nil
			}

			bgManager := shell.GetBackgroundShellManager()

			bgShell, ok := bgManager.Get(params.ShellID)
			if !ok {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("background shell not found: %s", params.ShellID)), nil
			}
			if resp := jobAccessError(ctx, jobs, bgShell); resp != nil {
				return *resp, nil
			}

			metadata := JobKillResponseMetadata{
				ShellID:     params.ShellID,
				Command:     bgShell.Command,
				Description: bgShell.Description,
			}

			// The model asked for this, so it needs no exit report.
			bgShell.MarkConsumed()
			if bgShell.IsDone() {
				// Already finished: just stop tracking it.
				_ = bgManager.Remove(params.ShellID)
				result := fmt.Sprintf("Background shell %s had already finished and was removed", params.ShellID)
				return fantasy.WithResponseMetadata(fantasy.NewTextResponse(result), metadata), nil
			}
			if err := bgManager.Terminate(ctx, params.ShellID, shell.ExitReasonKilledByAgent); err != nil {
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}

			result := fmt.Sprintf("Background shell %s terminated successfully", params.ShellID)
			return fantasy.WithResponseMetadata(fantasy.NewTextResponse(result), metadata), nil
		},
	)
}

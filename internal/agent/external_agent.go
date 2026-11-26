package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/x/ansi"
	"mvdan.cc/sh/v3/syntax"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/shell"
)

// ExternalAgentPermissionName is the tool name an external agent run asks
// permission under; see [tools.ExternalAgentPermissionName].
const ExternalAgentPermissionName = tools.ExternalAgentPermissionName

const (
	// externalReportMaxLines and externalReportMaxBytes bound the output an
	// external agent's report carries; the full output is spilled to a file
	// when cut. They are larger than a job report's, since this output is
	// the agent's answer rather than a log tail.
	externalReportMaxLines = 400
	externalReportMaxBytes = 16 * 1024
	// externalStatusTailBytes is how much live output agent_status shows.
	externalStatusTailBytes = 2000
)

// errExternalAgentNotResumable is returned when a follow-up is addressed to
// an external agent, which runs one-shot and keeps no session to resume.
var errExternalAgentNotResumable = errors.New("agent_send is not supported for external agents: they run one-shot and keep no session; dispatch a new one with the follow-up in its prompt")

// errExternalDenied is returned when the user refuses an external agent run.
var errExternalDenied = errors.New("external agent run denied")

// ExternalModelSuffix marks a report's model as an external agent's name.
const ExternalModelSuffix = " (external)"

// externalModelName is how an external agent stands in for a model name in
// reports and the transcript.
func externalModelName(name string) string {
	return name + ExternalModelSuffix
}

// externalAgents returns the external agents that can be run right now.
func (c *coordinator) externalAgents() []config.ExternalAgent {
	return c.cfg.Config().ExternalAgents.Resolve(nil)
}

// findExternalAgent looks an external agent up by name, returning a message
// for the model when there is no such agent.
func findExternalAgent(agents []config.ExternalAgent, name string) (config.ExternalAgent, string) {
	for _, a := range agents {
		if a.Name == name {
			return a, ""
		}
	}
	if len(agents) == 0 {
		return config.ExternalAgent{}, fmt.Sprintf("no external agent %q: none are configured and installed; omit agent to use an internal subagent", name)
	}
	names := make([]string, 0, len(agents))
	for _, a := range agents {
		names = append(names, a.Name)
	}
	return config.ExternalAgent{}, fmt.Sprintf("no external agent %q; available: %s", name, strings.Join(names, ", "))
}

// externalAgentCatalog lists the external agents for a tool description,
// or returns "" when there are none.
func externalAgentCatalog(agents []config.ExternalAgent) string {
	if len(agents) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nExternal agents: pass one's name as `agent` to hand the task to that agent CLI instead of an internal subagent. " +
		"It runs one-shot in the working directory with the same `access` rules, and its final output comes back as the result. " +
		"`model`, `provider` and `reasoning` do not apply to it, and it takes no follow-ups. Available:")
	for _, a := range agents {
		fmt.Fprintf(&b, "\n- `%s`", a.Name)
		if a.Description != "" {
			fmt.Fprintf(&b, ": %s", a.Description)
		}
	}
	return b.String()
}

// externalCommandLine renders the shell command that runs agent on prompt.
// Every word is quoted, so neither the prompt nor any configured value is
// expanded by the shell.
func externalCommandLine(agent config.ExternalAgent, access, prompt string) (string, error) {
	var words []string
	for _, key := range slices.Sorted(maps.Keys(agent.Env)) {
		value, err := syntax.Quote(agent.Env[key], syntax.LangBash)
		if err != nil {
			return "", fmt.Errorf("env %s: %w", key, err)
		}
		words = append(words, key+"="+value)
	}
	for _, arg := range agent.Argv(access, prompt) {
		quoted, err := syntax.Quote(arg, syntax.LangBash)
		if err != nil {
			return "", fmt.Errorf("argument %q: %w", arg, err)
		}
		words = append(words, quoted)
	}
	if agent.PromptVia == config.PromptViaStdin {
		quoted, err := syntax.Quote(prompt, syntax.LangBash)
		if err != nil {
			return "", fmt.Errorf("prompt: %w", err)
		}
		words = append(words, "<<<", quoted)
	}
	return strings.Join(words, " "), nil
}

// checkExternalParams refuses the parameters that only make sense for an
// internal subagent.
func checkExternalParams(params AgentDispatchParams) string {
	if strings.TrimSpace(params.Model) != "" || strings.TrimSpace(params.Provider) != "" || strings.TrimSpace(params.Reasoning) != "" {
		return "model, provider and reasoning do not apply to external agents; omit them, or omit agent to use an internal subagent"
	}
	return ""
}

// externalRun is one run of an external agent.
type externalRun struct {
	Agent     config.ExternalAgent
	Access    string
	Prompt    string
	SessionID string
	// ToolCallID is the call that asked for the run, for its permission
	// prompt.
	ToolCallID string
	// Label names the run in the jobs list.
	Label string
	// OnStart, when set, is told the job running the agent.
	OnStart func(*shell.BackgroundShell)
}

// prepareExternalRun validates a run and asks the user's permission for it.
// It returns the command line to run, or a message for the model when the
// run must not go ahead.
func (c *coordinator) prepareExternalRun(ctx context.Context, run externalRun, readOnly bool) (string, string, error) {
	access := accessOrRead(run.Access)
	switch access {
	case accessRead:
	case accessWrite:
		if readOnly {
			return "", `plan mode subagents are read-only; omit access or pass "read"`, nil
		}
	default:
		return "", `access must be "read" or "write"`, nil
	}
	cmdline, err := externalCommandLine(run.Agent, access, run.Prompt)
	if err != nil {
		return "", "cannot build the command for external agent " + run.Agent.Name + ": " + err.Error(), nil
	}

	granted, err := c.permissions.Request(ctx, permission.CreatePermissionRequest{
		SessionID:   run.SessionID,
		ToolCallID:  run.ToolCallID,
		ToolName:    ExternalAgentPermissionName,
		Action:      "run",
		Description: fmt.Sprintf("Run external agent %s with %s access (allow for session allows every %s run)", run.Agent.Name, access, run.Agent.Name),
		Params:      cmdline,
		Path:        c.cfg.WorkingDir(),
		GrantKey:    run.Agent.Name,
	})
	if err != nil {
		return "", "", err
	}
	if !granted {
		return "", "", errExternalDenied
	}
	return cmdline, "", nil
}

// runExternalAgent runs an external agent as a background job and waits for
// it, or for ctx to end, which kills it. The job is listed with the other
// background jobs, so the user can watch and kill it there; it reports
// through the caller rather than as a job.
func (c *coordinator) runExternalAgent(ctx context.Context, run externalRun, cmdline string) fantasy.ToolResponse {
	opts := c.cfg.Config().Options
	if opts == nil {
		opts = &config.Options{}
	}
	manager := shell.GetBackgroundShellManager()
	job, err := manager.StartJob(context.Background(), shell.JobOptions{
		Owner:       c.shellOwner,
		SessionID:   run.SessionID,
		WorkingDir:  c.cfg.WorkingDir(),
		Coreutils:   opts.GetCoreutils(),
		Sandbox:     c.sandbox,
		Command:     cmdline,
		Description: fmt.Sprintf("External agent %s: %s", run.Agent.Name, run.Label),
		MaxJobs:     opts.GetMaxBackgroundJobs(),
		Timeout:     run.Agent.Timeout,
	})
	if err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to start external agent %s: %s", run.Agent.Name, err))
	}
	job.MarkBackground()
	if run.OnStart != nil {
		run.OnStart(job)
	}

	select {
	case <-job.Done():
	case <-ctx.Done():
		if err := manager.Terminate(context.Background(), job.ID, shell.ExitReasonKilledByAgent); err != nil && !errors.Is(err, shell.ErrJobFinished) {
			slog.Warn("Failed to stop external agent", "agent", run.Agent.Name, "job", job.ID, "error", err)
		}
	}
	// The job already knows the run is over; nothing should report it as a
	// job on top of the subagent report.
	job.MarkConsumed()
	return externalResponse(run.Agent.Name, job, opts.DataDirectory)
}

// externalResponse turns a finished external agent job into the result its
// caller reports: the agent's output, led by what went wrong if anything.
func externalResponse(name string, job *shell.BackgroundShell, spillDir string) fantasy.ToolResponse {
	info := job.Info()
	stdout, stderr, _, _ := job.GetOutput()
	stdout = strings.TrimSpace(ansi.Strip(stdout))
	stderr = strings.TrimSpace(ansi.Strip(stderr))

	var problem string
	switch {
	case info.Running:
		problem = fmt.Sprintf("External agent %s is still exiting after being stopped (job %s).", name, info.ID)
	case info.Reason == shell.ExitReasonTimeout:
		problem = fmt.Sprintf("External agent %s timed out after %s and was killed.", name, info.Timeout)
	case info.Reason == shell.ExitReasonKilledByUser:
		problem = fmt.Sprintf("External agent %s was killed by the user.", name)
	case info.Reason == shell.ExitReasonKilledByAgent:
		problem = fmt.Sprintf("External agent %s was stopped.", name)
	case info.Reason == shell.ExitReasonShutdown:
		problem = fmt.Sprintf("External agent %s was stopped because Crush shut down.", name)
	case info.ExitCode != 0:
		problem = fmt.Sprintf("External agent %s exited with code %d.", name, info.ExitCode)
	case job.ExitError() != nil:
		problem = fmt.Sprintf("External agent %s failed: %s", name, job.ExitError())
	}

	// A clean run answers on stdout; stderr is progress noise then. A failed
	// one needs both to make sense of.
	output := stdout
	if problem != "" || output == "" {
		output = strings.TrimSpace(strings.Join(slices.DeleteFunc([]string{stdout, stderr}, func(s string) bool { return s == "" }), "\n"))
	}
	output = redact.String(output)
	if output == "" && problem == "" {
		problem = fmt.Sprintf("External agent %s finished but produced no output.", name)
	}

	if tail, cut := tailOutput(output, externalReportMaxLines, externalReportMaxBytes); cut {
		note := "[Output truncated to its end.]"
		if path, err := shell.SpillOutput(output, spillDir); err == nil {
			note = fmt.Sprintf("[Output truncated to its end; the full output is in %s.]", path)
		} else {
			slog.Debug("Could not spill external agent output", "agent", name, "error", err)
		}
		output = note + "\n" + tail
	}

	body := strings.TrimSpace(strings.Join(slices.DeleteFunc([]string{problem, output}, func(s string) bool { return s == "" }), "\n\n"))
	if problem != "" {
		return fantasy.NewTextErrorResponse(body)
	}
	return fantasy.NewTextResponse(body)
}

// dispatchExternal starts an external agent the way agentDispatchTool
// starts a subagent: it returns once the agent runs, and its output reaches
// the parent later as a subagent report.
func (c *coordinator) dispatchExternal(ctx context.Context, params AgentDispatchParams, call fantasy.ToolCall, readOnly bool) (fantasy.ToolResponse, error) {
	if refusal := checkExternalParams(params); refusal != "" {
		return fantasy.NewTextErrorResponse(refusal), nil
	}
	agent, refusal := findExternalAgent(c.externalAgents(), strings.TrimSpace(params.Agent))
	if refusal != "" {
		return fantasy.NewTextErrorResponse(refusal), nil
	}
	agentMessageID := tools.GetMessageFromContext(ctx)
	if agentMessageID == "" {
		return fantasy.ToolResponse{}, errors.New("agent message id missing from context")
	}
	parentSessionID := tools.GetSessionFromContext(ctx)
	if parentSessionID == "" {
		return fantasy.ToolResponse{}, errors.New("session id missing from context")
	}

	access := accessOrRead(params.Access)
	run := externalRun{
		Agent:      agent,
		Access:     access,
		Prompt:     params.Prompt,
		SessionID:  parentSessionID,
		ToolCallID: call.ID,
	}
	cmdline, refusal, err := c.prepareExternalRun(ctx, run, readOnly)
	if err != nil {
		if errors.Is(err, errExternalDenied) {
			return tools.NewPermissionDeniedResponse(), nil
		}
		return fantasy.ToolResponse{}, err
	}
	if refusal != "" {
		return fantasy.NewTextErrorResponse(refusal), nil
	}

	label := c.names.name(params.Label)
	run.Label = label
	key := dispatchKey(parentSessionID, label)
	c.dispatchMu.Lock()
	if existing, ok := c.dispatched.Get(key); ok && existing.running() {
		c.dispatchMu.Unlock()
		return fantasy.NewTextErrorResponse(fmt.Sprintf("subagent %q is already running; pick another label or stop it first", label)), nil
	}
	entry := newDispatchedAgent(
		label,
		access,
		c.sessions.CreateAgentToolSessionID(agentMessageID, call.ID),
		parentSessionID,
		nil,
	)
	entry.external = agent.Name
	runCtx, gen, _ := entry.claim()
	c.dispatched.Set(key, entry)
	c.dispatchMu.Unlock()

	run.OnStart = entry.setJob
	c.runDispatched(runCtx, entry, gen, func(ctx context.Context) (fantasy.ToolResponse, error) {
		return c.runExternalAgent(ctx, run, cmdline), nil
	})

	return fantasy.WithResponseMetadata(
		fantasy.NewTextResponse(fmt.Sprintf("Started external agent %s as %q.", agent.Name, label)+reportArrivesOnItsOwn),
		AgentDispatchResponseMetadata{
			Label:    label,
			External: agent.Name,
			RunModel: externalModelName(agent.Name),
		},
	), nil
}

// runExternalBlocking runs an external agent for the blocking agent tool and
// returns its output as the tool's result.
func (c *coordinator) runExternalBlocking(ctx context.Context, params AgentParams, call fantasy.ToolCall, readOnly bool) (fantasy.ToolResponse, error) {
	agent, refusal := findExternalAgent(c.externalAgents(), strings.TrimSpace(params.Agent))
	if refusal != "" {
		return fantasy.NewTextErrorResponse(refusal), nil
	}
	sessionID := tools.GetSessionFromContext(ctx)
	if sessionID == "" {
		return fantasy.ToolResponse{}, errors.New("session id missing from context")
	}
	run := externalRun{
		Agent:      agent,
		Access:     accessOrRead(params.Access),
		Prompt:     params.Prompt,
		SessionID:  sessionID,
		ToolCallID: call.ID,
		Label:      "agent call",
	}
	cmdline, refusal, err := c.prepareExternalRun(ctx, run, readOnly)
	if err != nil {
		if errors.Is(err, errExternalDenied) {
			return tools.NewPermissionDeniedResponse(), nil
		}
		return fantasy.ToolResponse{}, err
	}
	if refusal != "" {
		return fantasy.NewTextErrorResponse(refusal), nil
	}
	return c.runExternalAgent(ctx, run, cmdline), nil
}

// setJob records the job running an external agent.
func (d *dispatchedAgent) setJob(job *shell.BackgroundShell) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.job = job
}

// liveOutput returns the end of a running external agent's output, or ""
// when it is not running or not external.
func (d *dispatchedAgent) liveOutput() string {
	d.mu.Lock()
	job := d.job
	d.mu.Unlock()
	if job == nil || job.IsDone() {
		return ""
	}
	stdout, stderr := job.GetOutputTail(externalStatusTailBytes)
	return strings.TrimSpace(ansi.Strip(strings.TrimSpace(stdout + "\n" + stderr)))
}

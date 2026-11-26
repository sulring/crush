package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/shell"
)

// fakeAgentScript writes an executable stand-in for an agent CLI that
// prints its arguments and whatever arrives on stdin.
func fakeAgentScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-agent")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	return path
}

// newExternalTestCoordinator returns a coordinator that knows the given
// external agents and has just enough wiring to dispatch them.
func newExternalTestCoordinator(t *testing.T, agents config.ExternalAgents, perms permission.Service) (*coordinator, fakeEnv) {
	t.Helper()
	sa, env := newStreamTestAgent(t)
	if perms == nil {
		perms = env.permissions
	}
	cfg := config.NewTestStore(&config.Config{
		Options:        &config.Options{DataDirectory: t.TempDir()},
		Providers:      csync.NewMap[string, config.ProviderConfig](),
		ExternalAgents: agents,
	})
	return &coordinator{
		cfg:         cfg,
		sessions:    env.sessions,
		messages:    env.messages,
		permissions: perms,
		mainAgent:   sa,
		interactive: true,
		dispatched:  csync.NewMap[string, *dispatchedAgent](),
	}, env
}

// externalCallCtx returns a tool call context in a fresh parent session.
func externalCallCtx(t *testing.T, env fakeEnv) (context.Context, string) {
	t.Helper()
	ctx := t.Context()
	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)
	assistant, err := env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: "dispatching"}},
	})
	require.NoError(t, err)
	callCtx := context.WithValue(ctx, tools.SessionIDContextKey, parent.ID)
	callCtx = context.WithValue(callCtx, tools.MessageIDContextKey, assistant.ID)
	return callCtx, parent.ID
}

// awaitReport waits for a subagent report to land in the parent session.
func awaitReport(t *testing.T, env fakeEnv, parentID string) message.SubAgentReport {
	t.Helper()
	var report message.SubAgentReport
	require.Eventually(t, func() bool {
		msgs, err := env.messages.List(context.Background(), parentID)
		if err != nil {
			return false
		}
		for _, msg := range msgs {
			if reports := msg.SubAgentReports(); len(reports) > 0 {
				report = reports[0]
				return true
			}
		}
		return false
	}, 10*time.Second, 20*time.Millisecond)
	return report
}

func intPtr(n int) *int { return &n }

func TestExternalCommandLine(t *testing.T) {
	t.Parallel()

	a := config.ExternalAgent{
		Name:      "x",
		Command:   "agent",
		Args:      []string{"-p"},
		ReadArgs:  []string{"--mode", "plan"},
		WriteArgs: []string{"--mode", "edit"},
		Env:       map[string]string{"B": "two words", "A": "$HOME"},
		PromptVia: config.PromptViaArg,
	}
	line, err := externalCommandLine(a, accessRead, "it's a $test")
	require.NoError(t, err)
	require.Equal(t, `A='$HOME' B='two words' agent -p --mode plan "it's a \$test"`, line)

	line, err = externalCommandLine(a, accessWrite, "go")
	require.NoError(t, err)
	require.Contains(t, line, "--mode edit go")

	a.PromptVia = config.PromptViaStdin
	line, err = externalCommandLine(a, accessRead, "go")
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(line, "agent -p --mode plan <<< go"), line)
}

func TestExternalCommandLineRunsPromptVerbatim(t *testing.T) {
	t.Parallel()

	script := fakeAgentScript(t, `printf 'args:'; for a in "$@"; do printf ' [%s]' "$a"; done; printf '\nstdin:'; cat`)
	prompt := "line one\nit's \"quoted\" $HOME `x`"
	for _, via := range []string{config.PromptViaArg, config.PromptViaStdin} {
		a := config.ExternalAgent{Command: script, Args: []string{"-p"}, PromptVia: via}
		line, err := externalCommandLine(a, accessRead, prompt)
		require.NoError(t, err)

		sh := shell.NewShell(&shell.Options{WorkingDir: t.TempDir()})
		stdout, _, err := sh.Exec(t.Context(), line)
		require.NoError(t, err, via)
		if via == config.PromptViaArg {
			require.Equal(t, "args: [-p] ["+prompt+"]\nstdin:", stdout)
		} else {
			require.Equal(t, "args: [-p]\nstdin:"+prompt+"\n", stdout)
		}
	}
}

func TestDispatchExternalReports(t *testing.T) {
	t.Parallel()

	script := fakeAgentScript(t, `echo "args: $*"; echo "noise" >&2`)
	c, env := newExternalTestCoordinator(t, config.ExternalAgents{
		"fake": {Command: script, Args: []string{"-p"}, ReadArgs: []string{"--ro"}, WriteArgs: []string{"--rw"}},
	}, nil)
	callCtx, parentID := externalCallCtx(t, env)

	resp, err := c.dispatchExternal(callCtx, AgentDispatchParams{Prompt: "review it", Label: "rev", Agent: "fake"}, fantasy.ToolCall{ID: "c1"}, false)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)

	var meta AgentDispatchResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Equal(t, "fake", meta.External)
	require.Equal(t, "fake (external)", meta.RunModel)

	report := awaitReport(t, env, parentID)
	require.Equal(t, meta.Label, report.Label)
	require.False(t, report.Failed, report.Output)
	require.Equal(t, "fake (external)", report.Model)
	require.Equal(t, "args: -p --ro review it", report.Output, "stderr is left out of a clean run")

	// The job ran in the background list, and is not reported as a job too.
	var found bool
	for _, info := range shell.GetBackgroundShellManager().ListBySession(parentID) {
		if strings.Contains(info.Description, "External agent fake") {
			found = true
			require.True(t, info.Consumed)
			require.False(t, info.NotifyOnExit)
		}
	}
	require.True(t, found, "the run is listed as a background job")

	// A finished external agent takes no follow-ups.
	resp, err = c.agentSendTool(func() Model { return Model{} }).Run(callCtx, fantasy.ToolCall{
		ID: "c2", Name: AgentSendToolName, Input: `{"label":"` + meta.Label + `","message":"more"}`,
	})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "not supported for external agents")
}

func TestDispatchExternalFailureAndTimeout(t *testing.T) {
	t.Parallel()

	failing := fakeAgentScript(t, `echo "partial"; echo "boom" >&2; exit 3`)
	slow := fakeAgentScript(t, `echo started; sleep 30`)
	c, env := newExternalTestCoordinator(t, config.ExternalAgents{
		"failing": {Command: failing},
		"slow":    {Command: slow, Timeout: intPtr(1)},
	}, nil)

	callCtx, parentID := externalCallCtx(t, env)
	_, err := c.dispatchExternal(callCtx, AgentDispatchParams{Prompt: "x", Label: "f", Agent: "failing"}, fantasy.ToolCall{ID: "c1"}, false)
	require.NoError(t, err)
	report := awaitReport(t, env, parentID)
	require.True(t, report.Failed)
	require.Contains(t, report.Output, "exited with code 3")
	require.Contains(t, report.Output, "partial")
	require.Contains(t, report.Output, "boom", "a failed run includes stderr")

	callCtx, parentID = externalCallCtx(t, env)
	_, err = c.dispatchExternal(callCtx, AgentDispatchParams{Prompt: "x", Label: "s", Agent: "slow"}, fantasy.ToolCall{ID: "c2"}, false)
	require.NoError(t, err)
	report = awaitReport(t, env, parentID)
	require.True(t, report.Failed)
	require.Contains(t, report.Output, "timed out after 1s")
	require.Contains(t, report.Output, "started")
}

func TestDispatchExternalStop(t *testing.T) {
	t.Parallel()

	slow := fakeAgentScript(t, `echo working; sleep 30`)
	c, env := newExternalTestCoordinator(t, config.ExternalAgents{"slow": {Command: slow}}, nil)
	callCtx, parentID := externalCallCtx(t, env)

	resp, err := c.dispatchExternal(callCtx, AgentDispatchParams{Prompt: "x", Label: "s", Agent: "slow"}, fantasy.ToolCall{ID: "c1"}, false)
	require.NoError(t, err)
	var meta AgentDispatchResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))

	entry, ok := c.dispatched.Get(dispatchKey(parentID, meta.Label))
	require.True(t, ok)
	require.Eventually(t, func() bool { return strings.Contains(entry.liveOutput(), "working") }, 5*time.Second, 20*time.Millisecond)

	// agent_status reads the dispatch from the transcript, so record it there.
	assistant, err := env.messages.Get(t.Context(), tools.GetMessageFromContext(callCtx))
	require.NoError(t, err)
	assistant.Parts = append(assistant.Parts, message.ToolCall{
		ID: "c1", Name: AgentDispatchToolName, Finished: true,
		Input: `{"prompt":"x","label":"s","agent":"slow"}`,
	})
	require.NoError(t, env.messages.Update(t.Context(), assistant))
	_, err = env.messages.Create(t.Context(), parentID, message.CreateMessageParams{
		Role:  message.Tool,
		Parts: []message.ContentPart{message.ToolResult{ToolCallID: "c1", Name: AgentDispatchToolName, Content: resp.Content, Metadata: resp.Metadata}},
	})
	require.NoError(t, err)
	status, err := c.agentStatusTool().Run(callCtx, fantasy.ToolCall{
		ID: "c-status", Name: AgentStatusToolName, Input: `{"label":"` + meta.Label + `"}`,
	})
	require.NoError(t, err)
	require.Contains(t, status.Content, "running")
	require.Contains(t, status.Content, "external agent slow")
	require.Contains(t, status.Content, "working", "live output is shown")

	resp, err = c.agentStopTool().Run(callCtx, fantasy.ToolCall{
		ID: "c2", Name: AgentStopToolName, Input: `{"label":"` + meta.Label + `"}`,
	})
	require.NoError(t, err)
	require.Contains(t, resp.Content, "Stopped subagent")
	require.Equal(t, dispatchStopped, entry.snapshot().State)

	report := awaitReport(t, env, parentID)
	require.True(t, report.Failed)
	require.Contains(t, report.Output, "Stopped")
}

func TestDispatchExternalRefusals(t *testing.T) {
	t.Parallel()

	script := fakeAgentScript(t, `echo ok`)
	c, env := newExternalTestCoordinator(t, config.ExternalAgents{"fake": {Command: script}}, nil)
	callCtx, _ := externalCallCtx(t, env)

	for name, tc := range map[string]struct {
		params   AgentDispatchParams
		readOnly bool
		want     string
	}{
		"model":     {AgentDispatchParams{Agent: "fake", Model: "m"}, false, "do not apply to external agents"},
		"provider":  {AgentDispatchParams{Agent: "fake", Provider: "p"}, false, "do not apply to external agents"},
		"reasoning": {AgentDispatchParams{Agent: "fake", Reasoning: "high"}, false, "do not apply to external agents"},
		"unknown":   {AgentDispatchParams{Agent: "nope"}, false, "available: fake"},
		"plan mode": {AgentDispatchParams{Agent: "fake", Access: accessWrite}, true, "read-only"},
		"access":    {AgentDispatchParams{Agent: "fake", Access: "admin"}, false, "access must be"},
	} {
		tc.params.Prompt, tc.params.Label = "x", "l"
		resp, err := c.dispatchExternal(callCtx, tc.params, fantasy.ToolCall{ID: name}, tc.readOnly)
		require.NoError(t, err, name)
		require.True(t, resp.IsError, name)
		require.Contains(t, resp.Content, tc.want, name)
	}
	require.Zero(t, c.dispatched.Len(), "a refused dispatch registers nothing")
}

func TestDispatchExternalAsksPermission(t *testing.T) {
	t.Parallel()

	script := fakeAgentScript(t, `echo ok`)
	perms := permission.NewPermissionService(t.TempDir(), nil, nil)
	c, env := newExternalTestCoordinator(t, config.ExternalAgents{"fake": {Command: script}}, perms)

	requests := perms.Subscribe(t.Context())
	dispatch := func(id string) chan fantasy.ToolResponse {
		callCtx, _ := externalCallCtx(t, env)
		done := make(chan fantasy.ToolResponse, 1)
		go func() {
			resp, err := c.dispatchExternal(callCtx, AgentDispatchParams{Prompt: "the task", Label: "l", Agent: "fake"}, fantasy.ToolCall{ID: id}, false)
			require.NoError(t, err)
			done <- resp
		}()
		return done
	}
	nextRequest := func() permission.PermissionRequest {
		select {
		case ev := <-requests:
			return ev.Payload
		case <-time.After(5 * time.Second):
			t.Fatal("no permission request")
			return permission.PermissionRequest{}
		}
	}

	// Denied: nothing runs.
	done := dispatch("c1")
	req := nextRequest()
	require.Equal(t, ExternalAgentPermissionName, req.ToolName)
	require.Equal(t, "fake", req.GrantKey)
	require.Equal(t, script+" 'the task'", req.Params, "the prompt shows the full command line")
	perms.Deny(req)
	resp := <-done
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "denied")
	require.Zero(t, c.dispatched.Len())

	// Allowed for the session: the next run in that session needs no prompt.
	callCtx, _ := externalCallCtx(t, env)
	sessionID := tools.GetSessionFromContext(callCtx)
	first := make(chan fantasy.ToolResponse, 1)
	go func() {
		resp, err := c.dispatchExternal(callCtx, AgentDispatchParams{Prompt: "a", Label: "a", Agent: "fake"}, fantasy.ToolCall{ID: "c2"}, false)
		require.NoError(t, err)
		first <- resp
	}()
	req = nextRequest()
	require.Equal(t, sessionID, req.SessionID)
	perms.GrantPersistent(req)
	require.False(t, (<-first).IsError)

	resp, err := c.dispatchExternal(callCtx, AgentDispatchParams{Prompt: "b", Label: "b", Agent: "fake"}, fantasy.ToolCall{ID: "c3"}, false)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)

	// Yolo mode skips the prompt.
	perms.SetPermissionMode(permission.PermissionModeYolo)
	resp = <-dispatch("c4")
	require.False(t, resp.IsError, resp.Content)
}

func TestAgentToolRunsExternalBlocking(t *testing.T) {
	t.Parallel()

	script := fakeAgentScript(t, `echo "answer: $*"`)
	c, env := newExternalTestCoordinator(t, config.ExternalAgents{
		"fake": {Command: script, PromptVia: config.PromptViaArg, WriteArgs: []string{"--rw"}},
	}, nil)
	callCtx, _ := externalCallCtx(t, env)

	resp, err := c.runExternalBlocking(callCtx, AgentParams{Prompt: "q", Access: accessWrite, Agent: "fake"}, fantasy.ToolCall{ID: "c1"}, false)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "answer: --rw q", resp.Content)

	resp, err = c.runExternalBlocking(callCtx, AgentParams{Prompt: "q", Access: accessWrite, Agent: "fake"}, fantasy.ToolCall{ID: "c2"}, true)
	require.NoError(t, err)
	require.True(t, resp.IsError, "a read-only parent cannot run a writing external agent")
}

func TestExternalAgentCatalog(t *testing.T) {
	t.Parallel()

	require.Empty(t, externalAgentCatalog(nil))
	catalog := externalAgentCatalog([]config.ExternalAgent{{Name: "claude", Description: "Claude Code."}, {Name: "x"}})
	require.Contains(t, catalog, "- `claude`: Claude Code.")
	require.Contains(t, catalog, "- `x`")
}

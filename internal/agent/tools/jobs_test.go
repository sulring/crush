package tools

import (
	"context"
	"encoding/json"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

func newBashToolWithHooks(workingDir string, hooks *JobHooks) fantasy.AgentTool {
	permissions := &mockBashPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()}
	attribution := &config.Attribution{TrailerStyle: config.TrailerStyleNone}
	return NewBashTool(permissions, workingDir, workingDir, attribution, "test-model", config.DefaultMaxBackgroundJobs, shell.CoreutilsTurtle, nil, nil, nil, nil, hooks)
}

func runJobTool(t *testing.T, tool fantasy.AgentTool, ctx context.Context, params any) fantasy.ToolResponse {
	t.Helper()
	input, err := json.Marshal(params)
	require.NoError(t, err)
	resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "job-call", Name: tool.Info().Name, Input: string(input)})
	require.NoError(t, err)
	return resp
}

var shellIDPattern = regexp.MustCompile(`ID: ([0-9A-F]+)`)

func startedJobID(t *testing.T, resp fantasy.ToolResponse) string {
	t.Helper()
	m := shellIDPattern.FindStringSubmatch(resp.Content)
	require.Len(t, m, 2, "no job ID in %q", resp.Content)
	return m[1]
}

func TestBashParams_NotifyOnExitDefaults(t *testing.T) {
	t.Parallel()
	no, yes := false, true
	require.True(t, BashParams{RunInBackground: true}.notifyOnExit())
	require.False(t, BashParams{}.notifyOnExit(), "auto-backgrounded commands stay quiet")
	require.False(t, BashParams{RunInBackground: true, NotifyOnExit: &no}.notifyOnExit())
	require.True(t, BashParams{NotifyOnExit: &yes}.notifyOnExit())
}

func TestBashTool_BackgroundJobNotifiesOnceOnExit(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	fired := make(chan *shell.BackgroundShell, 4)
	tool := newBashToolWithHooks(t.TempDir(), &JobHooks{OnExit: func(job *shell.BackgroundShell) {
		calls.Add(1)
		fired <- job
	}})
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "notify-session")

	resp := runBashTool(t, tool, ctx, BashParams{Command: "sleep 1.5; echo finished", RunInBackground: true})
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "background-job-report")
	id := startedJobID(t, resp)

	select {
	case job := <-fired:
		require.Equal(t, id, job.ID)
		require.Equal(t, "notify-session", job.SessionID)
		require.Equal(t, shell.ExitReasonExited, job.Reason())
	case <-time.After(10 * time.Second):
		t.Fatal("exit notifier never fired")
	}
	time.Sleep(200 * time.Millisecond)
	require.Equal(t, int32(1), calls.Load())
}

func TestBashTool_NoNotificationWhenConsumed(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	hooks := &JobHooks{OnExit: func(*shell.BackgroundShell) { calls.Add(1) }}
	tool := newBashToolWithHooks(t.TempDir(), hooks)
	output := NewJobOutputTool(t.TempDir(), nil, hooks)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "consumed-session")

	resp := runBashTool(t, tool, ctx, BashParams{Command: "sleep 1.5", RunInBackground: true})
	id := startedJobID(t, resp)

	got := runJobTool(t, output, ctx, JobOutputParams{ShellID: id, Wait: true})
	require.False(t, got.IsError, got.Content)
	require.Contains(t, got.Content, "Status: completed")

	time.Sleep(jobNotifyGrace + 500*time.Millisecond)
	require.Zero(t, calls.Load(), "the model already saw the final status")
}

func TestBashTool_KilledByAgentDoesNotNotify(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	hooks := &JobHooks{OnExit: func(*shell.BackgroundShell) { calls.Add(1) }}
	tool := newBashToolWithHooks(t.TempDir(), hooks)
	kill := NewJobKillTool(hooks)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "kill-session")

	id := startedJobID(t, runBashTool(t, tool, ctx, BashParams{Command: "sleep 30", RunInBackground: true}))
	resp := runJobTool(t, kill, ctx, JobKillParams{ShellID: id})
	require.False(t, resp.IsError, resp.Content)

	job, ok := shell.GetBackgroundShellManager().Get(id)
	require.True(t, ok, "killed jobs stay listed")
	require.Equal(t, shell.ExitReasonKilledByAgent, job.Reason())
	time.Sleep(jobNotifyGrace + 300*time.Millisecond)
	require.Zero(t, calls.Load())
}

func TestJobTools_ScopedToSession(t *testing.T) {
	t.Parallel()
	var allowed atomic.Bool
	hooks := &JobHooks{CanAccess: func(_ context.Context, caller, job string) bool {
		return allowed.Load() && caller == "parent" && job == "child"
	}}
	tool := newBashToolWithHooks(t.TempDir(), hooks)
	output := NewJobOutputTool(t.TempDir(), nil, hooks)
	kill := NewJobKillTool(hooks)

	child := context.WithValue(context.Background(), SessionIDContextKey, "child")
	parent := context.WithValue(context.Background(), SessionIDContextKey, "parent")
	stranger := context.WithValue(context.Background(), SessionIDContextKey, "stranger")

	id := startedJobID(t, runBashTool(t, tool, child, BashParams{Command: "sleep 30", RunInBackground: true}))
	t.Cleanup(func() { _ = shell.GetBackgroundShellManager().Kill(context.Background(), id) })

	resp := runJobTool(t, output, stranger, JobOutputParams{ShellID: id})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "another session")
	resp = runJobTool(t, kill, stranger, JobKillParams{ShellID: id})
	require.True(t, resp.IsError)

	resp = runJobTool(t, output, parent, JobOutputParams{ShellID: id})
	require.True(t, resp.IsError, "not an ancestor yet")

	allowed.Store(true)
	resp = runJobTool(t, output, parent, JobOutputParams{ShellID: id})
	require.False(t, resp.IsError, resp.Content)
	resp = runJobTool(t, output, child, JobOutputParams{ShellID: id})
	require.False(t, resp.IsError, resp.Content)
}

func TestBashTool_TimeoutBoundsForegroundCommand(t *testing.T) {
	t.Parallel()
	tool := newBashToolWithHooks(t.TempDir(), nil)
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "timeout-session")

	start := time.Now()
	resp := runBashTool(t, tool, ctx, BashParams{Command: "sleep 30", Timeout: 1})
	require.Less(t, time.Since(start), 15*time.Second)
	require.Contains(t, resp.Content, "timed out after 1s")
}

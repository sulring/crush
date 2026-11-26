package shell

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func startTestJob(t *testing.T, m *BackgroundShellManager, opts JobOptions) *BackgroundShell {
	t.Helper()
	opts.WorkingDir = t.TempDir()
	opts.Coreutils = CoreutilsTurtle
	opts.MaxJobs = testMaxJobs
	bs, err := m.StartJob(context.Background(), opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Kill(context.Background(), bs.ID) })
	return bs
}

func TestJob_TimeoutKillsWithReason(t *testing.T) {
	t.Parallel()
	m := newBackgroundShellManager()
	bs := startTestJob(t, m, JobOptions{Command: "sleep 30", Timeout: 200 * time.Millisecond})

	select {
	case <-bs.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("timeout did not kill the job")
	}
	info := bs.Info()
	require.False(t, info.Running)
	require.Equal(t, ExitReasonTimeout, info.Reason)
	require.Less(t, info.Duration(time.Now()), 10*time.Second)
}

func TestJob_ExitedReason(t *testing.T) {
	t.Parallel()
	m := newBackgroundShellManager()
	bs := startTestJob(t, m, JobOptions{Command: "exit 3"})
	bs.Wait()
	info := bs.Info()
	require.Equal(t, ExitReasonExited, info.Reason)
	require.Equal(t, 3, info.ExitCode)
}

func TestJob_TerminateKeepsRecord(t *testing.T) {
	t.Parallel()
	m := newBackgroundShellManager()
	bs := startTestJob(t, m, JobOptions{Command: "sleep 30", SessionID: "s1"})
	bs.MarkBackground()

	require.NoError(t, m.Terminate(t.Context(), bs.ID, ExitReasonKilledByAgent))
	got, ok := m.Get(bs.ID)
	require.True(t, ok, "terminated jobs stay readable")
	require.Equal(t, ExitReasonKilledByAgent, got.Info().Reason)

	// The first cause wins and finished jobs cannot be terminated again.
	require.Error(t, m.Terminate(t.Context(), bs.ID, ExitReasonKilledByUser))
	require.Equal(t, ExitReasonKilledByAgent, got.Reason())
}

func TestJob_KillOwnedRecordsShutdown(t *testing.T) {
	t.Parallel()
	m := newBackgroundShellManager()
	bs := startTestJob(t, m, JobOptions{Command: "sleep 30", Owner: "app", NotifyOnExit: true})
	bs.MarkBackground()
	m.KillOwned(t.Context(), "app")
	bs.Wait()
	require.Equal(t, ExitReasonShutdown, bs.Reason())
	require.False(t, bs.ClaimNotification(), "shutdown never reports")
}

func TestJob_ListOnlyBackgroundAndBySession(t *testing.T) {
	t.Parallel()
	m := newBackgroundShellManager()
	fg := startTestJob(t, m, JobOptions{Command: "sleep 30", SessionID: "a"})
	a := startTestJob(t, m, JobOptions{Command: "sleep 30", SessionID: "a", Owner: "x"})
	b := startTestJob(t, m, JobOptions{Command: "sleep 30", SessionID: "b"})
	a.MarkBackground()
	b.MarkBackground()

	ids := func(infos []JobInfo) []string {
		var out []string
		for _, i := range infos {
			out = append(out, i.ID)
		}
		return out
	}
	require.Equal(t, []string{a.ID, b.ID}, ids(m.ListInfo()))
	require.Equal(t, []string{a.ID}, ids(m.ListBySession("a")))
	require.Equal(t, []string{a.ID}, ids(m.ListOwned("x")))
	require.NotContains(t, ids(m.ListInfo()), fg.ID)
}

func TestJob_ClaimNotification(t *testing.T) {
	t.Parallel()
	m := newBackgroundShellManager()

	notify := startTestJob(t, m, JobOptions{Command: "true", NotifyOnExit: true})
	require.False(t, notify.ClaimNotification() && !notify.IsDone(), "never before exit")
	notify.Wait()
	require.True(t, notify.ClaimNotification())
	require.False(t, notify.ClaimNotification(), "at most once")
	require.True(t, notify.Info().Notified)

	consumed := startTestJob(t, m, JobOptions{Command: "true", NotifyOnExit: true})
	consumed.Wait()
	consumed.MarkConsumed()
	require.False(t, consumed.ClaimNotification())

	silent := startTestJob(t, m, JobOptions{Command: "true"})
	silent.Wait()
	require.False(t, silent.ClaimNotification())
	require.NoError(t, m.SetNotifyOnExit(silent.ID, true))
	require.True(t, silent.ClaimNotification())
}

func TestJob_Events(t *testing.T) {
	t.Parallel()
	m := newBackgroundShellManager()
	events := m.SubscribeEvents(t.Context())

	bs := startTestJob(t, m, JobOptions{Command: "sleep 0.2", Owner: "me"})
	bs.MarkBackground()
	require.NoError(t, m.SetNotifyOnExit(bs.ID, true))

	var got []JobEventType
	timeout := time.After(10 * time.Second)
	for len(got) < 3 {
		select {
		case ev := <-events:
			require.True(t, ev.Payload.OwnedBy("me"))
			require.False(t, ev.Payload.OwnedBy("other"))
			got = append(got, ev.Payload.Type)
		case <-timeout:
			t.Fatalf("missing events, got %v", got)
		}
	}
	require.Equal(t, []JobEventType{JobEventCreated, JobEventUpdated, JobEventExited}, got)
}

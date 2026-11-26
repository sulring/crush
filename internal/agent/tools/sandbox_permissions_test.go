package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

// recordingPermissions records the last request it was asked about.
type recordingPermissions struct {
	permission.Service
	last permission.CreatePermissionRequest
}

func (r *recordingPermissions) Request(_ context.Context, opts permission.CreatePermissionRequest) (bool, error) {
	r.last = opts
	return true, nil
}

func TestSandboxPermissions(t *testing.T) {
	t.Parallel()

	sb, err := shell.NewSandbox(t.TempDir(), shell.SandboxOptions{Network: true})
	if err != nil {
		t.Skipf("Sandbox not available: %v", err)
	}
	work := sb.WorkingDir()
	outside := filepath.Join(string(filepath.Separator), "crush-sandbox-test-nonexistent", "file.txt")

	rec := &recordingPermissions{}
	svc := SandboxPermissions(rec, sb)

	tests := []struct {
		name   string
		req    permission.CreatePermissionRequest
		forced bool
	}{
		{
			name: "write inside the project",
			req: permission.CreatePermissionRequest{
				Action: "write", Path: work,
				Params: WritePermissionsParams{FilePath: filepath.Join(work, "a.go")},
			},
		},
		{
			name: "edit outside the project",
			req: permission.CreatePermissionRequest{
				Action: "write", Path: outside,
				Params: EditPermissionsParams{FilePath: outside},
			},
			forced: true,
		},
		{
			name: "multiedit outside the project",
			req: permission.CreatePermissionRequest{
				Action: "write", Path: outside,
				Params: MultiEditPermissionsParams{FilePath: outside},
			},
			forced: true,
		},
		{
			name: "download outside the project",
			req: permission.CreatePermissionRequest{
				Action: "download", Path: outside,
				Params: DownloadPermissionsParams{FilePath: "file.txt"},
			},
			forced: true,
		},
		{
			name: "reads are never forced",
			req: permission.CreatePermissionRequest{
				Action: "read", Path: outside,
			},
		},
	}
	for _, tt := range tests {
		_, err := svc.Request(t.Context(), tt.req)
		require.NoError(t, err, tt.name)
		require.Equal(t, tt.forced, rec.last.ForcePrompt, tt.name)
		if tt.forced {
			require.True(t, strings.Contains(rec.last.Danger, "outside the sandbox"), tt.name)
		}
	}

	require.Same(t, rec, SandboxPermissions(rec, nil))
}

func TestBashDescriptionSandbox(t *testing.T) {
	t.Parallel()
	attribution := &config.Attribution{}

	plain := bashDescription(attribution, "m", nil, nil)
	require.NotContains(t, plain, "<sandbox>")

	sb, err := shell.NewSandbox(t.TempDir(), shell.SandboxOptions{Network: false})
	if err != nil {
		t.Skipf("Sandbox not available: %v", err)
	}
	desc := bashDescription(attribution, "m", nil, sb)
	require.Contains(t, desc, "<sandbox>")
	require.Contains(t, desc, sb.WorkingDir())
	require.Contains(t, desc, "Network access is blocked")
}

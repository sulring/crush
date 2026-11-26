package permission

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPermissionService_ForcePrompt(t *testing.T) {
	t.Parallel()

	forced := CreatePermissionRequest{
		SessionID:   "s",
		ToolCallID:  "c",
		ToolName:    "write",
		Action:      "write",
		Description: "write outside the sandbox",
		Path:        "/home/u/.bashrc",
		ForcePrompt: true,
	}

	t.Run("yolo mode and the allow list still prompt", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", []string{"write"}, nil)
		service.SetPermissionMode(PermissionModeYolo)
		events := service.Subscribe(t.Context())

		result := make(chan bool, 1)
		errs := make(chan error, 1)
		go func() {
			ok, err := service.Request(t.Context(), forced)
			errs <- err
			result <- ok
		}()

		event := <-events
		require.Equal(t, "write", event.Payload.ToolName)
		service.Deny(event.Payload)
		require.NoError(t, <-errs)
		require.False(t, <-result)
	})

	t.Run("without force yolo approves", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		service.SetPermissionMode(PermissionModeYolo)
		req := forced
		req.ForcePrompt = false
		ok, err := service.Request(t.Context(), req)
		require.NoError(t, err)
		require.True(t, ok)
	})

	t.Run("sysadmin mode approves", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		service.SetPermissionMode(PermissionModeSysadmin)
		ok, err := service.Request(t.Context(), forced)
		require.NoError(t, err)
		require.True(t, ok)
	})

	t.Run("auto-approved sessions deny", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		service.AutoApproveSession("s")
		ok, err := service.Request(t.Context(), forced)
		require.NoError(t, err)
		require.False(t, ok)
	})
}

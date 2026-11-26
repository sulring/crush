package tools

import (
	"context"
	"path/filepath"

	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/shell"
)

// SandboxPermissions wraps svc so file writes that land outside the
// sandbox's writable paths always reach the user, even in yolo mode. The
// file tools write from Crush's own process, which the sandbox does not
// contain, so this prompt is what keeps them as confined as the commands.
// A nil sandbox returns svc unchanged.
func SandboxPermissions(svc permission.Service, sandbox *shell.Sandbox) permission.Service {
	if sandbox == nil {
		return svc
	}
	return &sandboxPermissions{Service: svc, sandbox: sandbox}
}

type sandboxPermissions struct {
	permission.Service
	sandbox *shell.Sandbox
}

func (s *sandboxPermissions) Request(ctx context.Context, opts permission.CreatePermissionRequest) (bool, error) {
	if target := writeTarget(opts); target != "" && !s.sandbox.AllowsWrite(target) {
		opts.ForcePrompt = true
		opts.Danger = "writes outside the sandbox (" + target + ")"
	}
	return s.Service.Request(ctx, opts)
}

// writeTarget returns the file a write or download request would write, or
// "" when the request does not write a file.
func writeTarget(opts permission.CreatePermissionRequest) string {
	if opts.Action != "write" && opts.Action != "download" {
		return ""
	}
	target := opts.Path
	switch p := opts.Params.(type) {
	case EditPermissionsParams:
		target = p.FilePath
	case MultiEditPermissionsParams:
		target = p.FilePath
	case WritePermissionsParams:
		target = p.FilePath
	}
	if !filepath.IsAbs(target) {
		return ""
	}
	return target
}

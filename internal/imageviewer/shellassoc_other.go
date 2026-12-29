//go:build !windows

package imageviewer

// DefaultAssociatedExtensions lists image extensions supported for Windows shell integration.
var DefaultAssociatedExtensions = []string{
	".png", ".jpg", ".jpeg", ".webp", ".avif",
	".gif", ".svg", ".bmp", ".ico", ".tif", ".tiff", ".jfif",
}

// ShellIntegrationStatus describes the current Windows shell registration state.
type ShellIntegrationStatus struct {
	Supported             bool
	ContextMenuRegistered bool
	DefaultAppRegistered  bool
	ExePath               string
	LastError             string
}

// QueryShellIntegration returns unsupported on non-Windows platforms.
func QueryShellIntegration() ShellIntegrationStatus {
	return ShellIntegrationStatus{Supported: false}
}

// RegisterShellIntegration is a no-op on non-Windows platforms.
func RegisterShellIntegration(_, _ string, _, _ bool) error {
	return nil
}

// UnregisterShellIntegration is a no-op on non-Windows platforms.
func UnregisterShellIntegration(_, _ bool) error {
	return nil
}

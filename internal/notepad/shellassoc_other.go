//go:build !windows

package notepad

type ShellIntegrationStatus struct {
	Supported             bool
	ContextMenuRegistered bool
	DefaultAppRegistered  bool
	ExePath               string
	LastError             string
}

var DefaultAssociatedExtensions = []string{
	".txt", ".log", ".json", ".jsonc", ".md", ".markdown", ".sql",
	".html", ".htm", ".xml", ".yaml", ".yml", ".ini", ".conf", ".cfg", ".csv",
	".py", ".go", ".js", ".ts", ".css", ".sh", ".bat", ".ps1",
}

func QueryShellIntegration() ShellIntegrationStatus {
	return ShellIntegrationStatus{Supported: false}
}

func RegisterShellIntegration(_, _ string, _, _ bool) error {
	return nil
}

func UnregisterShellIntegration(_, _ bool) error {
	return nil
}

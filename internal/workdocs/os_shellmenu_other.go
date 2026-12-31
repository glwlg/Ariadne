//go:build !windows

package workdocs

type SafeContextMenuStatus struct {
	Supported  bool   `json:"supported"`
	Registered bool   `json:"registered"`
	Command    string `json:"command,omitempty"`
}

func QuerySafeContextMenuStatus() SafeContextMenuStatus {
	return SafeContextMenuStatus{Supported: false}
}

func RegisterSafeContextMenu(exePath, iconPath string) error {
	return nil
}

func UnregisterSafeContextMenu() error {
	return nil
}

//go:build !windows

package setupstub

func setAutostart(productName string, exePath string) error {
	return nil
}

func cleanupAutostart(productName string) {}

func registerNotepadShellAssoc(productName string, exePath string, iconPath string) {}

func cleanupNotepadShellAssoc(productName string) {}

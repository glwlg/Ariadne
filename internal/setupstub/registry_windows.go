//go:build windows

package setupstub

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fancun/internal/imageviewer"
	"fancun/internal/notepad"

	"golang.org/x/sys/windows/registry"
)

func registerNotepadShellAssoc(productName string, exePath string, iconPath string) {
	if !strings.EqualFold(strings.TrimSpace(productName), "Fancun") {
		return
	}
	_ = notepad.RegisterShellIntegration(exePath, iconPath, true, true)
	viewerExe := filepath.Join(filepath.Dir(exePath), "fancun-viewer.exe")
	if info, err := os.Stat(viewerExe); err == nil && !info.IsDir() {
		_ = imageviewer.RegisterShellIntegration(viewerExe, iconPath, true, true)
	}
}

func cleanupNotepadShellAssoc(productName string) {
	if !strings.EqualFold(strings.TrimSpace(productName), "Fancun") {
		return
	}
	_ = notepad.UnregisterShellIntegration(true, true)
	_ = imageviewer.UnregisterShellIntegration(true, true)
}

func setAutostart(productName string, exePath string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if strings.EqualFold(strings.TrimSpace(productName), "Fancun") {
		if err := key.DeleteValue("Fancun"); err != nil && err != registry.ErrNotExist {
			return err
		}
	}
	return key.SetStringValue(autostartValueName(productName), fmt.Sprintf("%q --hidden", exePath))
}

func cleanupAutostart(productName string) {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer key.Close()
	_ = key.DeleteValue(autostartValueName(productName))
	if strings.EqualFold(strings.TrimSpace(productName), "Fancun") {
		_ = key.DeleteValue("Fancun")
	}
}

func autostartValueName(productName string) string {
	if strings.TrimSpace(productName) == "" {
		productName = "Fancun"
	}
	if strings.EqualFold(strings.TrimSpace(productName), "Fancun") {
		return "com.glwlg.fancun"
	}
	return productName
}

//go:build windows

package setupstub

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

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
	registerShareTargetPackage(filepath.Dir(exePath))
}

func cleanupNotepadShellAssoc(productName string) {
	if !strings.EqualFold(strings.TrimSpace(productName), "Fancun") {
		return
	}
	_ = notepad.UnregisterShellIntegration(true, true)
	_ = imageviewer.UnregisterShellIntegration(true, true)
	unregisterShareTargetPackage()
}

func registerShareTargetPackage(installDir string) {
	pkgDir := filepath.Join(installDir, "share-target")
	manifest := filepath.Join(pkgDir, "AppxManifest.xml")
	exe := filepath.Join(pkgDir, "FancunShareTarget.exe")
	if _, err := os.Stat(manifest); err != nil {
		return
	}
	if _, err := os.Stat(exe); err != nil {
		return
	}
	escManifest := strings.ReplaceAll(manifest, "'", "''")
	escDir := strings.ReplaceAll(pkgDir, "'", "''")
	script := fmt.Sprintf(
		"$ErrorActionPreference='SilentlyContinue'; "+
			"$existing = Get-AppxPackage -Name 'Fancun.ShareTarget'; "+
			"if ($existing) { $existing | Remove-AppxPackage }; "+
			"Add-AppxPackage -Register '%s' -ExternalLocation '%s'",
		escManifest, escDir,
	)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}

func unregisterShareTargetPackage() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	script := "$ErrorActionPreference='SilentlyContinue'; Get-AppxPackage -Name 'Fancun.ShareTarget' | Remove-AppxPackage"
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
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

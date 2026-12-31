//go:build windows

package workdocs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const shareTargetPackageName = "Fancun.ShareTarget"

func resolveShareTargetPaths() (pkgDir, exePath, manifestPath string) {
	if self, err := os.Executable(); err == nil && strings.TrimSpace(self) != "" {
		dir := filepath.Join(filepath.Dir(self), "share-target")
		if _, err := os.Stat(filepath.Join(dir, "AppxManifest.xml")); err == nil {
			return dir, filepath.Join(dir, "FancunShareTarget.exe"), filepath.Join(dir, "AppxManifest.xml")
		}
	}
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		dir := filepath.Join(local, "Programs", "Fancun", "share-target")
		if _, err := os.Stat(filepath.Join(dir, "AppxManifest.xml")); err == nil {
			return dir, filepath.Join(dir, "FancunShareTarget.exe"), filepath.Join(dir, "AppxManifest.xml")
		}
	}
	return "", "", ""
}

// QueryShareTargetStatus checks whether Fancun.ShareTarget is registered as a Windows Share Target.
func (s *Service) QueryShareTargetStatus() ShareTargetStatus {
	st := ShareTargetStatus{
		Supported: true,
	}
	_, exePath, manifestPath := resolveShareTargetPaths()
	if _, err := os.Stat(exePath); err == nil {
		st.ExecutablePath = exePath
	}
	if _, err := os.Stat(manifestPath); err == nil {
		st.ManifestPath = manifestPath
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(
		ctx,
		"powershell.exe",
		"-NoProfile",
		"-NonInteractive",
		"-Command",
		`(Get-AppxPackage -Name '`+shareTargetPackageName+`' -ErrorAction SilentlyContinue | Select-Object -First 1 -ExpandProperty PackageFullName)`,
	)
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err == nil {
		if pkg := strings.TrimSpace(string(out)); pkg != "" {
			st.Registered = true
			st.PackageFullName = pkg
			st.Message = "已注册为 Windows 系统共享目标（微信「转发 → 其他应用 → 方寸工作文档」可用）"
			return st
		}
	}
	st.Message = "尚未注册微信转发目标"
	return st
}

// RegisterShareTarget registers <installDir>\share-target\AppxManifest.xml for the current user.
func (s *Service) RegisterShareTarget() (ShareTargetStatus, error) {
	pkgDir, exePath, manifestPath := resolveShareTargetPaths()
	if pkgDir == "" || manifestPath == "" {
		return ShareTargetStatus{Supported: true, Message: "未找到 share-target 组件，请重新安装 Fancun"}, errors.New("未找到 share-target 组件，请重新安装 Fancun")
	}
	if _, err := os.Stat(exePath); err != nil {
		return ShareTargetStatus{Supported: true, Message: "缺少 FancunShareTarget.exe"}, errors.New("缺少 FancunShareTarget.exe")
	}

	escManifest := strings.ReplaceAll(manifestPath, "'", "''")
	escDir := strings.ReplaceAll(pkgDir, "'", "''")
	script := fmt.Sprintf(
		"$ErrorActionPreference='Stop'; "+
			"$existing = Get-AppxPackage -Name '%s' -ErrorAction SilentlyContinue; "+
			"if ($existing) { $existing | Remove-AppxPackage }; "+
			"Add-AppxPackage -Register '%s' -ExternalLocation '%s'",
		shareTargetPackageName, escManifest, escDir,
	)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return s.QueryShareTargetStatus(), fmt.Errorf("注册系统共享目标失败: %s", msg)
	}
	return s.QueryShareTargetStatus(), nil
}

// UnregisterShareTarget removes the Fancun.ShareTarget package registration for the current user.
func (s *Service) UnregisterShareTarget() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	script := "$ErrorActionPreference='Stop'; Get-AppxPackage -Name '" + shareTargetPackageName + "' -ErrorAction SilentlyContinue | Remove-AppxPackage"
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("移除系统共享目标失败: %s", msg)
	}
	return nil
}

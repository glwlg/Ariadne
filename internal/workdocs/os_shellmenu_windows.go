//go:build windows

package workdocs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

const (
	safeRedactContextMenuKey = `Software\Classes\*\shell\FancunSafeRedactCopy`
	safeRedactMenuLabel      = "方寸安全：脱敏并复制文件"
)

var (
	shell32SafeMenu           = syscall.NewLazyDLL("shell32.dll")
	procSHChangeNotifySafeMenu = shell32SafeMenu.NewProc("SHChangeNotify")
)

// SafeContextMenuStatus describes Windows Explorer right-click registration state.
type SafeContextMenuStatus struct {
	Supported  bool   `json:"supported"`
	Registered bool   `json:"registered"`
	Command    string `json:"command,omitempty"`
}

func QuerySafeContextMenuStatus() SafeContextMenuStatus {
	st := SafeContextMenuStatus{Supported: true}
	k, err := registry.OpenKey(registry.CURRENT_USER, safeRedactContextMenuKey+`\command`, registry.QUERY_VALUE)
	if err != nil {
		return st
	}
	defer k.Close()
	if val, _, err := k.GetStringValue(""); err == nil && strings.Contains(strings.ToLower(val), "--redact-copy") {
		st.Registered = true
		st.Command = val
	}
	return st
}

// RegisterSafeContextMenu registers the zero-admin HKCU Explorer right-click entry
// "方寸安全：脱敏并复制文件" pointing to exePath --redact-copy "%1".
func RegisterSafeContextMenu(exePath, iconPath string) error {
	if strings.TrimSpace(exePath) == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		exePath, _ = filepath.Abs(exe)
	}
	if strings.TrimSpace(exePath) == "" {
		return errors.New("无法定位可执行文件路径")
	}
	if strings.TrimSpace(iconPath) == "" {
		cand := filepath.Join(filepath.Dir(exePath), "logo-work-docs.ico")
		if _, err := os.Stat(cand); err == nil {
			iconPath = cand
		} else {
			iconPath = exePath + ",0"
		}
	}
	cmdLine := fmt.Sprintf(`"%s" --redact-copy "%%1"`, exePath)

	k, _, err := registry.CreateKey(registry.CURRENT_USER, safeRedactContextMenuKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	if err := k.SetStringValue("", safeRedactMenuLabel); err != nil {
		_ = k.Close()
		return err
	}
	_ = k.SetStringValue("Icon", iconPath)
	_ = k.SetStringValue("MultiSelectModel", "Player")
	_ = k.Close()

	ck, _, err := registry.CreateKey(registry.CURRENT_USER, safeRedactContextMenuKey+`\command`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	if err := ck.SetStringValue("", cmdLine); err != nil {
		_ = ck.Close()
		return err
	}
	_ = ck.Close()

	procSHChangeNotifySafeMenu.Call(0x08000000, 0, 0, 0)
	return nil
}

// UnregisterSafeContextMenu removes the HKCU Explorer right-click entry cleanly.
func UnregisterSafeContextMenu() error {
	_ = registry.DeleteKey(registry.CURRENT_USER, safeRedactContextMenuKey+`\command`)
	_ = registry.DeleteKey(registry.CURRENT_USER, safeRedactContextMenuKey)
	procSHChangeNotifySafeMenu.Call(0x08000000, 0, 0, 0)
	return nil
}

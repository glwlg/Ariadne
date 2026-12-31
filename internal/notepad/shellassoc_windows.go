//go:build windows

package notepad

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
	progIDName           = "Fancun.NotepadFile"
	contextMenuKeyPath   = `Software\Classes\*\shell\FancunNotepad`
	applicationKeyPath   = `Software\Classes\Applications\fancun.exe`
	progIDKeyPath        = `Software\Classes\` + progIDName
	capabilitiesKeyPath  = `Software\Fancun\Notepad\Capabilities`
	registeredAppsKey    = `Software\RegisteredApplications`
	registeredAppValName = "Fancun Notepad"
)

// DefaultAssociatedExtensions lists text/data/document extensions registered under Open With & Default Apps.
var DefaultAssociatedExtensions = []string{
	".txt", ".log", ".json", ".jsonc", ".md", ".markdown", ".sql",
	".html", ".htm", ".xml", ".yaml", ".yml", ".ini", ".conf", ".cfg", ".csv",
	".py", ".go", ".js", ".ts", ".css", ".sh", ".bat", ".ps1",
}

type ShellIntegrationStatus struct {
	Supported             bool
	ContextMenuRegistered bool
	DefaultAppRegistered  bool
	ExePath               string
	LastError             string
}

var (
	shell32DLL          = syscall.NewLazyDLL("shell32.dll")
	procSHChangeNotify  = shell32DLL.NewProc("SHChangeNotify")
	shcneAssocChanged   = uintptr(0x08000000)
	shcnfIDList         = uintptr(0x0000)
)

func notifyShellAssocChanged() {
	_, _, _ = procSHChangeNotify.Call(shcneAssocChanged, shcnfIDList, 0, 0)
}

func currentExeAndIcon() (string, string) {
	exe, err := os.Executable()
	if err != nil {
		return "", ""
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	dir := filepath.Dir(exe)
	icon := filepath.Join(dir, "logo-notepad.ico")
	if _, err := os.Stat(icon); err != nil {
		icon = filepath.Join(dir, "logo.ico")
		if _, err := os.Stat(icon); err != nil {
			icon = exe + ",0"
		}
	}
	return exe, icon
}

func openCommandForExe(exePath string) string {
	return fmt.Sprintf(`"%s" --open-notepad "%%1"`, exePath)
}

func QueryShellIntegration() ShellIntegrationStatus {
	exe, _ := currentExeAndIcon()
	st := ShellIntegrationStatus{
		Supported: true,
		ExePath:   exe,
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, contextMenuKeyPath+`\command`, registry.QUERY_VALUE); err == nil {
		if val, _, err := k.GetStringValue(""); err == nil && strings.Contains(strings.ToLower(val), "fancun.exe") {
			st.ContextMenuRegistered = true
		}
		_ = k.Close()
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, registeredAppsKey, registry.QUERY_VALUE); err == nil {
		if val, _, err := k.GetStringValue(registeredAppValName); err == nil && strings.EqualFold(strings.TrimSpace(val), capabilitiesKeyPath) {
			st.DefaultAppRegistered = true
		}
		_ = k.Close()
	}
	return st
}

// RegisterShellIntegration registers Fancun Notepad in HKCU (no admin required) for:
//   - contextMenu: Explorer right-click "使用 Fancun 记事本打开" on any file (*)
//   - defaultApp:  Windows "打开方式 (Open With)" + "设置 -> 默认应用" capabilities & ProgID
func RegisterShellIntegration(exePath, iconPath string, contextMenu, defaultApp bool) error {
	if strings.TrimSpace(exePath) == "" {
		exePath, iconPath = currentExeAndIcon()
	}
	if strings.TrimSpace(exePath) == "" {
		return errors.New("无法定位 Fancun 可执行文件路径")
	}
	if strings.TrimSpace(iconPath) == "" {
		iconPath = exePath + ",0"
	}
	cmdLine := openCommandForExe(exePath)

	if contextMenu {
		if err := setRegString(contextMenuKeyPath, "", "使用 Fancun 记事本打开"); err != nil {
			return err
		}
		if err := setRegString(contextMenuKeyPath, "Icon", iconPath); err != nil {
			return err
		}
		if err := setRegString(contextMenuKeyPath+`\command`, "", cmdLine); err != nil {
			return err
		}
	}

	if defaultApp {
		// 1. Applications\fancun.exe for Windows "打开方式" on any file type
		if err := setRegString(applicationKeyPath, "FriendlyAppName", "Fancun 记事本"); err != nil {
			return err
		}
		if err := setRegString(applicationKeyPath+`\DefaultIcon`, "", iconPath); err != nil {
			return err
		}
		if err := setRegString(applicationKeyPath+`\shell\open`, "FriendlyAppName", "Fancun 记事本"); err != nil {
			return err
		}
		if err := setRegString(applicationKeyPath+`\shell\open\command`, "", cmdLine); err != nil {
			return err
		}
		if err := setRegString(applicationKeyPath+`\SupportedTypes`, "*", ""); err != nil {
			return err
		}
		for _, ext := range DefaultAssociatedExtensions {
			_ = setRegString(applicationKeyPath+`\SupportedTypes`, ext, "")
		}

		// 2. ProgID Fancun.NotepadFile
		if err := setRegString(progIDKeyPath, "", "Fancun 记事本文档"); err != nil {
			return err
		}
		if err := setRegString(progIDKeyPath+`\DefaultIcon`, "", iconPath); err != nil {
			return err
		}
		if err := setRegString(progIDKeyPath+`\shell\open\command`, "", cmdLine); err != nil {
			return err
		}

		// 3. Capabilities + RegisteredApplications for Windows "默认应用" Settings
		if err := setRegString(capabilitiesKeyPath, "ApplicationName", "Fancun 记事本"); err != nil {
			return err
		}
		if err := setRegString(capabilitiesKeyPath, "ApplicationDescription", "方寸内置轻量极速多标签记事本，支持自动存档、大文件零拷贝、JSON/SQL/Markdown/HTML。"); err != nil {
			return err
		}
		for _, ext := range DefaultAssociatedExtensions {
			_ = setRegString(capabilitiesKeyPath+`\FileAssociations`, ext, progIDName)
			_ = setRegString(`Software\Classes\`+ext+`\OpenWithProgids`, progIDName, "")
		}
		if err := setRegString(registeredAppsKey, registeredAppValName, capabilitiesKeyPath); err != nil {
			return err
		}
	}

	notifyShellAssocChanged()
	return nil
}

// UnregisterShellIntegration cleanly removes HKCU context menu and/or Open With / Default Apps keys.
func UnregisterShellIntegration(contextMenu, defaultApp bool) error {
	if contextMenu {
		deleteRegTree(contextMenuKeyPath)
	}
	if defaultApp {
		if k, err := registry.OpenKey(registry.CURRENT_USER, registeredAppsKey, registry.SET_VALUE); err == nil {
			_ = k.DeleteValue(registeredAppValName)
			_ = k.Close()
		}
		for _, ext := range DefaultAssociatedExtensions {
			if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Classes\`+ext+`\OpenWithProgids`, registry.SET_VALUE); err == nil {
				_ = k.DeleteValue(progIDName)
				_ = k.Close()
			}
		}
		deleteRegTree(capabilitiesKeyPath)
		deleteRegTree(progIDKeyPath)
		deleteRegTree(applicationKeyPath)
	}
	notifyShellAssocChanged()
	return nil
}

func setRegString(subkey, name, value string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, subkey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(name, value)
}

func deleteRegTree(subkey string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, subkey, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
	if err != nil {
		return
	}
	names, _ := k.ReadSubKeyNames(-1)
	_ = k.Close()
	for _, child := range names {
		deleteRegTree(subkey + `\` + child)
	}
	_ = registry.DeleteKey(registry.CURRENT_USER, subkey)
}

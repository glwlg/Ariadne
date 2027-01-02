//go:build windows

package imageviewer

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
	progIDName           = "Fancun.ImageViewer"
	applicationKeyPath   = `Software\Classes\Applications\fancun-viewer.exe`
	progIDKeyPath        = `Software\Classes\` + progIDName
	capabilitiesKeyPath  = `Software\Fancun\ImageViewer\Capabilities`
	registeredAppsKey    = `Software\RegisteredApplications`
	registeredAppValName = "Fancun Image Viewer"
	contextMenuVerbName  = "FancunImageViewer"
	contextMenuLabel     = "使用 Fancun 看图打开"
)

// DefaultAssociatedExtensions lists image extensions registered under Windows Open With,
// Default Photo Viewer capabilities, and Explorer right-click menu.
var DefaultAssociatedExtensions = []string{
	".png", ".jpg", ".jpeg", ".webp", ".avif", ".heic", ".heif",
	".gif", ".svg", ".bmp", ".ico", ".tif", ".tiff", ".jfif",
}

// ShellIntegrationStatus describes the current HKCU Windows shell registration state.
type ShellIntegrationStatus struct {
	Supported             bool
	ContextMenuRegistered bool
	DefaultAppRegistered  bool
	ExePath               string
	LastError             string
}

var (
	shell32DLL         = syscall.NewLazyDLL("shell32.dll")
	procSHChangeNotify = shell32DLL.NewProc("SHChangeNotify")
	shcneAssocChanged  = uintptr(0x08000000)
	shcnfIDList        = uintptr(0x0000)
)

func notifyShellAssocChanged() {
	_, _, _ = procSHChangeNotify.Call(shcneAssocChanged, shcnfIDList, 0, 0)
}

func contextMenuKeyForExt(ext string) string {
	return `Software\Classes\SystemFileAssociations\` + ext + `\shell\` + contextMenuVerbName
}

// ResolveViewerExeAndIcon finds fancun-viewer.exe (preferring a sibling next to the current binary)
// and an appropriate icon path.
func ResolveViewerExeAndIcon() (string, string) {
	exe, err := os.Executable()
	if err != nil {
		return "", ""
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	dir := filepath.Dir(exe)
	if !strings.EqualFold(filepath.Base(exe), "fancun-viewer.exe") {
		candidate := filepath.Join(dir, "fancun-viewer.exe")
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			exe = candidate
		}
	}
	icon := filepath.Join(dir, "logo-image-viewer.ico")
	if _, err := os.Stat(icon); err != nil {
		icon = filepath.Join(dir, "logo.ico")
		if _, err := os.Stat(icon); err != nil {
			icon = exe + ",0"
		}
	}
	return exe, icon
}

func openCommandForExe(exePath string) string {
	return fmt.Sprintf(`"%s" "%%1"`, exePath)
}

// QueryShellIntegration inspects HKCU for Fancun Image Viewer shell registration.
func QueryShellIntegration() ShellIntegrationStatus {
	exe, _ := ResolveViewerExeAndIcon()
	st := ShellIntegrationStatus{
		Supported: true,
		ExePath:   exe,
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, contextMenuKeyForExt(".png")+`\command`, registry.QUERY_VALUE); err == nil {
		if val, _, err := k.GetStringValue(""); err == nil && strings.Contains(strings.ToLower(val), "fancun") {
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

// RegisterShellIntegration registers Fancun Image Viewer in HKCU (no admin required) for:
//   - contextMenu: Explorer right-click "使用 Fancun 看图打开" on image extensions
//   - defaultApp:  Windows "打开方式 (Open With)" + "设置 -> 默认应用" capabilities & ProgID
func RegisterShellIntegration(exePath, iconPath string, contextMenu, defaultApp bool) error {
	if strings.TrimSpace(exePath) == "" {
		exePath, iconPath = ResolveViewerExeAndIcon()
	}
	if strings.TrimSpace(exePath) == "" {
		return errors.New("无法定位 Fancun 看图可执行文件路径")
	}
	if strings.TrimSpace(iconPath) == "" {
		iconPath = exePath + ",0"
	}
	cmdLine := openCommandForExe(exePath)

	if contextMenu {
		for _, ext := range DefaultAssociatedExtensions {
			key := contextMenuKeyForExt(ext)
			if err := setRegString(key, "", contextMenuLabel); err != nil {
				return err
			}
			if err := setRegString(key, "Icon", iconPath); err != nil {
				return err
			}
			if err := setRegString(key+`\command`, "", cmdLine); err != nil {
				return err
			}
		}
	}

	if defaultApp {
		// 1. Applications\fancun-viewer.exe for Windows "打开方式"
		if err := setRegString(applicationKeyPath, "FriendlyAppName", "Fancun 看图"); err != nil {
			return err
		}
		_ = setRegString(applicationKeyPath, "Icon", iconPath)
		if err := setRegString(applicationKeyPath+`\DefaultIcon`, "", iconPath); err != nil {
			return err
		}
		if err := setRegString(applicationKeyPath+`\shell\open`, "FriendlyAppName", "Fancun 看图"); err != nil {
			return err
		}
		_ = setRegString(applicationKeyPath+`\shell\open`, "Icon", iconPath)
		if err := setRegString(applicationKeyPath+`\shell\open\command`, "", cmdLine); err != nil {
			return err
		}
		for _, ext := range DefaultAssociatedExtensions {
			_ = setRegString(applicationKeyPath+`\SupportedTypes`, ext, "")
		}

		// 2. ProgID Fancun.ImageViewer
		if err := setRegString(progIDKeyPath, "", "Fancun 看图图像"); err != nil {
			return err
		}
		if err := setRegString(progIDKeyPath+`\DefaultIcon`, "", iconPath); err != nil {
			return err
		}
		if err := setRegString(progIDKeyPath+`\shell\open\command`, "", cmdLine); err != nil {
			return err
		}

		// 3. Capabilities + RegisteredApplications for Windows "默认应用" Settings
		if err := setRegString(capabilitiesKeyPath, "ApplicationName", "Fancun 看图"); err != nil {
			return err
		}
		_ = setRegString(capabilitiesKeyPath, "ApplicationIcon", iconPath)
		if err := setRegString(capabilitiesKeyPath, "ApplicationDescription", "极速轻量原生看图工具，支持即时预解码切换、标注打码与双图卷帘对比。"); err != nil {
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

// UnregisterShellIntegration removes HKCU context menu and/or Open With / Default Apps entries.
func UnregisterShellIntegration(contextMenu, defaultApp bool) error {
	if contextMenu {
		for _, ext := range DefaultAssociatedExtensions {
			deleteRegTree(contextMenuKeyForExt(ext))
		}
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

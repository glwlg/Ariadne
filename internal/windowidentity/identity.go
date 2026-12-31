package windowidentity

import (
	"os"
	"path/filepath"
	"strings"

	"fancun/assets"

	"github.com/egoist/mygo"
)

// Apply sets a module's dedicated window icon and Windows taskbar identity
// (AppUserModelID + relaunch icon/name/command) when the view has one.
func Apply(win *mygo.Window, view string) {
	if win == nil || win.IsDestroyed() {
		return
	}
	id, ok := assets.ModuleIdentityForView(view)
	if !ok {
		return
	}
	if len(id.IconPNG) > 0 {
		_ = win.SetIcon(id.IconPNG)
	}
	applyNativeIdentity(win, id)
}

// ApplyAppIDOnly reapplies the native taskbar AppUserModelID properties without
// touching the window icon.
func ApplyAppIDOnly(win *mygo.Window, view string) {
	if win == nil || win.IsDestroyed() {
		return
	}
	id, ok := assets.ModuleIdentityForView(view)
	if !ok {
		return
	}
	applyNativeIdentity(win, id)
}

func resolveRelaunchProperties(id assets.ModuleIdentity, exePath string) (iconRes, relaunchCmd string) {
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		if exe, err := os.Executable(); err == nil {
			exePath = exe
		}
	}
	if abs, err := filepath.Abs(exePath); err == nil && exePath != "" {
		exePath = abs
	}
	if exePath == "" {
		return "", ""
	}
	dir := filepath.Dir(exePath)

	if id.IconFile != "" {
		candidate := filepath.Join(dir, id.IconFile)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			iconRes = candidate + ",0"
		}
	}

	switch id.View {
	case "image-viewer":
		viewerExe := filepath.Join(dir, "fancun-viewer.exe")
		if info, err := os.Stat(viewerExe); err == nil && !info.IsDir() {
			relaunchCmd = `"` + viewerExe + `"`
		} else {
			relaunchCmd = `"` + exePath + `" --view image-viewer`
		}
	default:
		relaunchCmd = `"` + exePath + `" --view ` + id.View
	}
	return iconRes, relaunchCmd
}

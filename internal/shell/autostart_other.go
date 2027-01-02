//go:build !windows

package shell

import (
	"fmt"
	"runtime"

	"github.com/egoist/mygo"
)

type autostartStatus struct {
	Supported bool
	Enabled   bool
	Path      string
}

func autostartSupportedPlatform() bool {
	return runtime.GOOS == "darwin" || runtime.GOOS == "linux"
}

func autostartPlatformPath() string {
	switch runtime.GOOS {
	case "darwin":
		return "macOS Login Items"
	case "linux":
		return "XDG Autostart"
	default:
		return ""
	}
}

func setAutostartEnabled(_ string, enabled bool) error {
	if !autostartSupportedPlatform() {
		return fmt.Errorf("autostart is not supported on %s", runtime.GOOS)
	}
	if !mygo.App.IsReady() {
		return fmt.Errorf("autostart requires running application")
	}
	return mygo.App.SetOpenAtLogin(enabled)
}

func queryAutostartStatus(_ string) (autostartStatus, error) {
	if !autostartSupportedPlatform() {
		return autostartStatus{Supported: false}, nil
	}
	if !mygo.App.IsReady() {
		return autostartStatus{
			Supported: true,
			Enabled:   false,
			Path:      autostartPlatformPath(),
		}, nil
	}
	return autostartStatus{
		Supported: true,
		Enabled:   mygo.App.OpenAtLogin(),
		Path:      autostartPlatformPath(),
	}, nil
}

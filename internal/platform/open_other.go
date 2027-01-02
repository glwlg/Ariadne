//go:build !windows

package platform

import (
	"errors"
	"net/url"
	"strings"

	"github.com/egoist/mygo"
)

func openWithShell(target string) error {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return errors.New("缺少打开路径")
	}
	if !mygo.App.IsReady() {
		return errors.New("桌面环境服务尚未就绪")
	}
	if isExternalURLTarget(trimmed) {
		return mygo.Shell.OpenExternal(trimmed)
	}
	return mygo.Shell.OpenPath(trimmed)
}

func isExternalURLTarget(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	// Distinguish URL schemes (http, https, mailto, etc.) from single-letter Windows drives.
	return len(u.Scheme) > 1
}

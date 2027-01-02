//go:build windows

package platform

import (
	"errors"
	"net/url"
	"os/exec"
	"strings"

	"github.com/egoist/mygo"
)

func openWithShell(target string) error {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return errors.New("缺少打开路径")
	}
	if mygo.App.IsReady() {
		if isExternalURLTarget(trimmed) {
			return mygo.Shell.OpenExternal(trimmed)
		}
		return mygo.Shell.OpenPath(trimmed)
	}
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", trimmed)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func isExternalURLTarget(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return len(u.Scheme) > 1
}

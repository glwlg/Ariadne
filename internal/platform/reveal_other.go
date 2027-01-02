//go:build !windows

package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
)

func revealInExplorer(path string) error {
	trimmed := strings.TrimSpace(path)
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		trimmed = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	}
	if trimmed == "" {
		return errors.New("缺少路径")
	}
	cleaned := filepath.Clean(trimmed)
	if !mygo.App.IsReady() {
		return errors.New("桌面环境服务尚未就绪")
	}
	if info, err := os.Stat(cleaned); err == nil {
		if info.IsDir() && cleaned == string(os.PathSeparator) {
			return mygo.Shell.OpenPath(cleaned)
		}
		mygo.Shell.ShowItemInFolder(cleaned)
		return nil
	}
	cur := cleaned
	for {
		parent := filepath.Dir(cur)
		if parent == "" || parent == cur {
			break
		}
		if info, err := os.Stat(parent); err == nil && info.IsDir() {
			return mygo.Shell.OpenPath(parent)
		}
		cur = parent
	}
	return fmt.Errorf("目标路径不存在: %s", cleaned)
}

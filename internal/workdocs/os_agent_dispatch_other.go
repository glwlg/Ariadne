//go:build !windows

package workdocs

import "errors"

// ListRunningAgentWindows returns currently detected running AI Agent windows (Windows only).
func ListRunningAgentWindows() []AgentWindowTarget {
	return nil
}

func focusWindowByHWND(_ uintptr) error {
	return errors.New("当前平台不支持自动切换目标窗口，请手动粘贴")
}

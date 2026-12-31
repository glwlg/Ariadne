//go:build darwin

package workdocs

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// WriteFilesToSystemClipboard puts redacted file URL(s) onto macOS NSPasteboard so
// browsers and Finder accept immediate Cmd+V upload/paste.
func WriteFilesToSystemClipboard(paths []string) error {
	if len(paths) == 0 {
		return errors.New("文件列表为空")
	}
	abs, err := filepath.Abs(paths[0])
	if err != nil {
		abs = paths[0]
	}
	esc := strings.ReplaceAll(abs, `\`, `\\`)
	esc = strings.ReplaceAll(esc, `"`, `\"`)
	script := fmt.Sprintf(`set the clipboard to POSIX file "%s"`, esc)
	if out, err := exec.Command("osascript", "-e", script).CombinedOutput(); err != nil {
		return fmt.Errorf("写入 macOS 剪贴板失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func ReadSystemClipboardText() (string, error) {
	out, err := exec.Command("pbpaste").Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func WriteSystemClipboardText(text string) error {
	cmd := exec.Command("pbcopy")
	cmd.Stdin = bytes.NewBufferString(text)
	return cmd.Run()
}

func SimulatePasteKeystroke() error {
	return exec.Command("osascript", "-e", `tell application "System Events" to keystroke "v" using command down`).Run()
}

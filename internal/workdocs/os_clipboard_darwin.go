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

// WriteFilesToSystemClipboard puts all redacted file URLs onto macOS NSPasteboard so
// browsers and Finder accept immediate Cmd+V multi-file upload/paste.
func WriteFilesToSystemClipboard(paths []string) error {
	if len(paths) == 0 {
		return errors.New("文件列表为空")
	}
	absPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		absPaths = append(absPaths, abs)
	}
	if len(absPaths) == 0 {
		return errors.New("文件列表为空")
	}
	const jxaScript = `ObjC.import('AppKit');
function run(argv) {
  var pb = $.NSPasteboard.generalPasteboard;
  pb.clearContents;
  var urls = $.NSMutableArray.alloc.init;
  for (var i = 0; i < argv.length; i++) {
    urls.addObject($.NSURL.fileURLWithPath(argv[i]));
  }
  if (!pb.writeObjects(urls)) {
    throw new Error('NSPasteboard.writeObjects failed');
  }
}`
	args := make([]string, 0, 5+len(absPaths))
	args = append(args, "-l", "JavaScript", "-e", jxaScript, "--")
	args = append(args, absPaths...)
	if out, err := exec.Command("osascript", args...).CombinedOutput(); err != nil {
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

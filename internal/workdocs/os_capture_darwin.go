//go:build darwin

package workdocs

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// CaptureAndRedactScreenshotMacOS launches macOS native interactive region capture
// (`screencapture -i`), runs the Fail-Closed unified OCR visual redaction pipeline when
// autoRedact is enabled, and places the resulting PNG onto the macOS clipboard.
func (s *Service) CaptureAndRedactScreenshotMacOS(autoRedact bool) (int, error) {
	tmpIn, err := os.CreateTemp("", "fancun-macshot-in-*.png")
	if err != nil {
		return 0, err
	}
	inPath := tmpIn.Name()
	_ = tmpIn.Close()
	_ = os.Remove(inPath)
	defer os.Remove(inPath)

	// Interactive selection; user pressing Esc leaves inPath absent.
	if err := exec.Command("screencapture", "-i", "-x", inPath).Run(); err != nil {
		return 0, err
	}
	raw, err := os.ReadFile(inPath)
	if err != nil || len(raw) == 0 {
		return 0, nil // cancelled by user
	}

	outBytes := raw
	hits := 0
	if autoRedact {
		s.mu.RLock()
		imgRedactor := s.imageRedactor
		s.mu.RUnlock()
		if imgRedactor == nil {
			reason := "未配置可用的 OCR 视觉打码服务，已按 Fail-Closed 策略阻止复制未打码截图"
			s.RecordScreenshotRedactionEvent(0, reason)
			return 0, errors.New(reason)
		}
		redacted, count, err := imgRedactor(raw)
		if err != nil {
			s.RecordScreenshotRedactionEvent(0, err.Error())
			return 0, fmt.Errorf("自动打码失败，已阻止复制原图: %w", err)
		}
		outBytes = redacted
		hits = count
		s.RecordScreenshotRedactionEvent(hits, "")
	}

	tmpOut, err := os.CreateTemp("", "fancun-macshot-out-*.png")
	if err != nil {
		return 0, err
	}
	outPath := tmpOut.Name()
	_ = tmpOut.Close()
	defer os.Remove(outPath)
	if err := os.WriteFile(outPath, outBytes, 0o600); err != nil {
		return 0, err
	}
	esc := strings.ReplaceAll(strings.ReplaceAll(outPath, `\`, `\\`), `"`, `\"`)
	script := fmt.Sprintf(`set the clipboard to (read (POSIX file "%s") as «class PNGf»)`, esc)
	if out, err := exec.Command("osascript", "-e", script).CombinedOutput(); err != nil {
		return hits, fmt.Errorf("写入 macOS 图片剪贴板失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return hits, nil
}

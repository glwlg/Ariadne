//go:build !darwin

package workdocs

import "errors"

func (s *Service) CaptureAndRedactScreenshotMacOS(autoRedact bool) (int, error) {
	return 0, errors.New("仅在 macOS 上使用原生 screencapture 路径")
}

//go:build !windows && !darwin

package workdocs

import "errors"

func WriteFilesToSystemClipboard(paths []string) error {
	if len(paths) == 0 {
		return errors.New("文件列表为空")
	}
	return nil
}

func ReadSystemClipboardText() (string, error) {
	return "", nil
}

func WriteSystemClipboardText(text string) error {
	return nil
}

func SimulatePasteKeystroke() error {
	return nil
}

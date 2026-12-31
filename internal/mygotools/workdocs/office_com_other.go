//go:build !windows

package workdocsui

import (
	"context"
	"errors"
)

func officeCOMSupported() bool { return false }

func convertOfficeToPDFPlatform(_ context.Context, _, _, _ string) error {
	return errors.New("当前系统不支持本机 Office 渲染")
}

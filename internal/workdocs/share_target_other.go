//go:build !windows

package workdocs

import "errors"

func (s *Service) QueryShareTargetStatus() ShareTargetStatus {
	return ShareTargetStatus{
		Supported: false,
		Message:   "微信转发到其他应用（Windows Share Target）仅支持 Windows",
	}
}

func (s *Service) RegisterShareTarget() (ShareTargetStatus, error) {
	return s.QueryShareTargetStatus(), errors.New("仅 Windows 支持注册系统共享目标")
}

func (s *Service) UnregisterShareTarget() error {
	return nil
}

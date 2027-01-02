//go:build !windows

package workdocs

import "errors"

// ConfigureMCPFirewall is only applicable on Windows Defender Firewall.
func (s *Service) ConfigureMCPFirewall() error {
	return errors.New("当前系统无需配置 Windows 防火墙规则，请在系统网络防火墙中放行本地局域网端口")
}

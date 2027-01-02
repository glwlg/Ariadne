//go:build windows

package workdocs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fancun/internal/elevation"
)

// ConfigureMCPFirewall creates or updates a scoped Windows Defender Firewall inbound rule
// allowing LAN/private-subnet devices to reach Fancun's MCP port.
func (s *Service) ConfigureMCPFirewall() error {
	cfg := s.MCPConfig()
	port := cfg.Port
	if port <= 0 || port > 65535 {
		port = 18765
	}
	exePath, err := os.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return errors.New("无法定位当前程序路径")
	}
	escaped := strings.ReplaceAll(filepath.Clean(exePath), "'", "''")
	script := fmt.Sprintf(
		"$ErrorActionPreference='Stop'; "+
			"$rule=Get-NetFirewallRule -Name 'Fancun-WorkDocs-MCP' -ErrorAction SilentlyContinue; "+
			"if ($rule) { $rule | Remove-NetFirewallRule }; "+
			"New-NetFirewallRule -Name 'Fancun-WorkDocs-MCP' -DisplayName 'Fancun 工作文档 MCP 局域网服务' "+
			"-Direction Inbound -Action Allow -Enabled True -Protocol TCP -LocalPort %d "+
			"-Profile Private,Domain,Public -RemoteAddress LocalSubnet,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,100.64.0.0/10 "+
			"-Program '%s' | Out-Null",
		port, escaped,
	)
	return elevation.RunasWait("powershell.exe", []string{"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script})
}

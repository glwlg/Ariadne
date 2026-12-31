//go:build !windows

package workdocs

// ResetWeChatShareSender is a no-op outside Windows.
func ResetWeChatShareSender() WeChatHealResult {
	return WeChatHealResult{
		Attempted: false,
		Detail:    "仅 Windows 支持微信转发服务自愈",
	}
}

package workdocs

import (
	"path/filepath"
	"strings"
)

const (
	wechatTransferTargetSampleText = "hello from a win32 app using transfertarget."
	wechatTransferTargetSampleHTML = "hello <b>html</b> from win32"
)

// WeChatHealResult records whether a stale WeChat shareSender.exe helper process
// was terminated to recover its Cloud Files placeholder sync root.
type WeChatHealResult struct {
	Attempted  bool     `json:"attempted"`
	KilledPIDs []uint32 `json:"killedPids,omitempty"`
	Detail     string   `json:"detail,omitempty"`
}

// IsWeChatTransferTargetStub detects the known WeChat Windows 4.x shareSender.exe
// fallback payload emitted when its %TEMP%\WeixinShare\Placeholders Cloud Files sync
// root becomes invalid or missing.
func IsWeChatTransferTargetStub(title, description, text, htmlStr, urlStr string, fileCount int) bool {
	if fileCount > 0 || strings.TrimSpace(urlStr) != "" {
		return false
	}
	normText := strings.ToLower(strings.TrimSpace(text))
	normHTML := strings.ToLower(htmlStr)
	normTitle := strings.ToLower(strings.TrimSpace(title))
	normDesc := strings.ToLower(strings.TrimSpace(description))

	hasSampleMeta := normTitle == "win32 transfertarget sample" ||
		normTitle == "transfertarget sample" ||
		normDesc == "shared via transfertargetwatcher" ||
		strings.Contains(normHTML, wechatTransferTargetSampleHTML)

	if normText == wechatTransferTargetSampleText && hasSampleMeta {
		return true
	}
	if normText == "" && strings.Contains(normHTML, wechatTransferTargetSampleHTML) && hasSampleMeta {
		return true
	}
	return false
}

// IsWeChatShareSenderImagePath confirms a process belongs to WeChat's WinWeixinShare
// plugin helper before terminating it.
func IsWeChatShareSenderImagePath(exeName, fullPath string) bool {
	base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(exeName), "\\", "/"))
	if !strings.EqualFold(base, "shareSender.exe") {
		return false
	}
	if strings.TrimSpace(fullPath) == "" {
		return false
	}
	lowerPath := strings.ToLower(strings.ReplaceAll(fullPath, "\\", "/"))
	return strings.Contains(lowerPath, "winweixinshare") ||
		strings.Contains(lowerPath, "weixinshare") ||
		strings.Contains(lowerPath, "xwechat")
}

package workdocs

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// AgentWindowTarget represents a detected running AI Agent or web AI desktop window
// capable of receiving a document MCP reference or Fail-Closed redacted file via paste.
type AgentWindowTarget struct {
	HWND        uintptr `json:"hwnd"`
	AppID       string  `json:"appId"`
	Label       string  `json:"label"`
	Title       string  `json:"title"`
	ProcessName string  `json:"processName"`
	SupportsMCP bool    `json:"supportsMcp"`
}

// BuildAgentMCPPrompt builds a zero-plaintext MCP reference prompt for a document,
// carrying only the stable doc_id and redacted virtual path so Agents always read via
// fancun-workdocs MCP instead of touching raw host files.
func (s *Service) BuildAgentMCPPrompt(doc Document) string {
	redPath := s.redactor.RedactRelPath(doc.RelPath)
	if strings.TrimSpace(redPath) == "" {
		redPath = s.redactor.RedactRelPath(doc.Name)
	}
	return fmt.Sprintf("请通过 fancun-workdocs MCP 读取并处理工作文档：doc_id=%s（虚拟路径：%s）", doc.ID, redPath)
}

// SendDocumentToAgent dispatches a document cleanly into a running Agent client's input box:
//   - MCP-capable Agents (Astrorder / Antigravity / Cursor / Claude / Trae / Windsurf / WorkBuddy / 千问办公 / Cherry Studio):
//     writes the redacted MCP doc_id prompt to clipboard, focuses the target window, and simulates Ctrl+V.
//   - Non-MCP Chat AI windows (豆包 / DeepSeek / Kimi / ChatGPT):
//     runs the Fail-Closed file redactor into clipboard, focuses the target window, and simulates Ctrl+V to attach it.
//   - If target.HWND == 0 (no running window or macOS fallback), copies the redacted MCP prompt to clipboard.
func (s *Service) SendDocumentToAgent(target AgentWindowTarget, doc Document) (string, error) {
	if s.ResolveDirAccess(doc.WorkspaceID, doc.RelPath) == AccessDeny {
		return "", errors.New("该文档位于禁止 AI 访问的隔离目录，已拦截发送")
	}

	if target.HWND == 0 || target.SupportsMCP {
		prompt := s.BuildAgentMCPPrompt(doc)
		if err := WriteSystemClipboardText(prompt); err != nil {
			return "", fmt.Errorf("写入剪贴板失败: %w", err)
		}
		if target.HWND == 0 {
			return "已复制文档 MCP 引用，切到 Agent 输入框直接 Ctrl+V", nil
		}
		if err := focusWindowByHWND(target.HWND); err != nil {
			return "已复制文档 MCP 引用（未能切换窗口，请手动切到 Agent 按 Ctrl+V）", nil
		}
		time.Sleep(160 * time.Millisecond)
		if err := SimulatePasteKeystroke(); err != nil {
			return fmt.Sprintf("已切到「%s」并复制 MCP 引用，请按 Ctrl+V 粘贴", target.Label), nil
		}
		return fmt.Sprintf("已将文档 MCP 引用发送到「%s」输入框", target.Label), nil
	}

	if doc.CloudOnly {
		return "", errors.New("该文件为 OneDrive 云端占位文件，请先点击「同步到本地」再发送给 AI")
	}
	res, err := s.CopyRedactedFilesToClipboard([]string{doc.FullPath}, "open_in_agent")
	if err != nil {
		return "", err
	}
	if err := focusWindowByHWND(target.HWND); err != nil {
		return fmt.Sprintf("已生成脱敏副本写入剪贴板（%s），请切到「%s」按 Ctrl+V 上传", res.FormatReceiptSummary(), target.Label), nil
	}
	time.Sleep(180 * time.Millisecond)
	if err := SimulatePasteKeystroke(); err != nil {
		return fmt.Sprintf("已切到「%s」并写入脱敏副本，请按 Ctrl+V 上传", target.Label), nil
	}
	return fmt.Sprintf("已将脱敏副本发送到「%s」（%s）", target.Label, res.FormatReceiptSummary()), nil
}

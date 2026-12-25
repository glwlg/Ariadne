package fluidlauncher

import (
	"fmt"
	"strings"
	"time"

	"fancun/internal/capturehistory"
	"fancun/internal/captureoverlay"
	"fancun/internal/clipboardhistory"
	"fancun/internal/contracts"
	"fancun/internal/imageindex"
	"fancun/internal/pinnedimage"
	"fancun/internal/platform"
	"fancun/internal/qrscan"
	"fancun/internal/toolregistry"
	"fancun/internal/workflows"
)

type ActionDeps struct {
	Platform           *platform.Service
	Capture            *capturehistory.Service
	Clipboard          *clipboardhistory.Service
	Pinned             *pinnedimage.Service
	QRScan             *qrscan.Service
	ImageIndex         *imageindex.Service
	Workflow           *workflows.Service
	CaptureOverlay     *captureoverlay.Service
	OpenToolView       func(view string) bool
	RecordResultUse    func(resultID string)
	SetResultFavorite  func(resultID string, favorite bool) bool
	ReadClipboardText  func() string
	WriteClipboardText func(text string) bool
}

func (c *Controller) triggerAction(action contracts.PreviewAction) {
	c.mu.Lock()
	active := c.selected
	pendingKey := c.pendingConfirmKey
	c.mu.Unlock()

	resultID := payloadString(action.Payload, "targetId")
	if resultID == "" && active != nil {
		resultID = active.ID
	}
	command := payloadString(action.Payload, "command")
	confirmKey := actionConfirmationKey(action, active)
	defaultDur := actionDuration(action, 1400*time.Millisecond)

	if action.ID == "prepare_command" || (action.Kind == contracts.ActionRun && active != nil && active.Type == contracts.ResultPluginTrigger) {
		if command != "" {
			if !strings.HasSuffix(command, " ") {
				command += " "
			}
			c.applyCommandSuggestion(command)
			return
		}
	}

	if action.ID == "open_tool" || action.ID == "open_mini" || action.ID == "open_center" {
		if command == "open_capture_overlay" {
			if c.deps.CaptureOverlay == nil {
				c.setLastAction(contracts.ActionResult{OK: false, Message: "截图服务不可用"}, defaultDur)
				return
			}
			c.requestHide()
			resp := c.deps.CaptureOverlay.Open()
			msg := resp.Message
			if msg == "" {
				if resp.OK {
					msg = "已打开截图覆盖层"
				} else {
					msg = "打开截图覆盖层失败"
				}
			}
			c.setLastAction(contracts.ActionResult{OK: resp.OK, Message: msg}, defaultDur)
			return
		}
		if view, ok := toolregistry.ViewForCommand(command); ok && c.deps.OpenToolView != nil {
			opened := c.deps.OpenToolView(view)
			if opened {
				c.setLastAction(contracts.ActionResult{OK: true, Message: feedbackSuccessLabel(action, action.Label+" 已打开")}, defaultDur)
				c.requestHide()
			} else {
				c.setLastAction(contracts.ActionResult{OK: false, Message: action.Label + " 打开失败：工具窗口服务不可用"}, defaultDur)
			}
			return
		}
		c.setLastAction(contracts.ActionResult{OK: false, Message: action.Label + " 打开失败：未知工具视图"}, defaultDur)
		return
	}

	if (action.ID == "capture_pin" || action.ID == "capture_unpin") && payloadString(action.Payload, "captureId") != "" {
		if c.deps.Capture == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "截图历史服务不可用"}, defaultDur)
			return
		}
		status := c.deps.Capture.TogglePin(payloadString(action.Payload, "captureId"))
		if status.LastSaveError != "" {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "置顶操作失败：" + status.LastSaveError}, defaultDur)
		} else {
			fallback := "已取消置顶"
			if action.ID == "capture_pin" {
				fallback = "已置顶"
			}
			c.setLastAction(contracts.ActionResult{OK: true, Message: feedbackSuccessLabel(action, fallback)}, defaultDur)
		}
		c.refreshCurrentQuery()
		return
	}

	if action.ID == "pin_capture_image" && payloadString(action.Payload, "captureId") != "" {
		if c.deps.Pinned == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "贴图服务不可用"}, defaultDur)
			return
		}
		resp := c.deps.Pinned.OpenCapture(payloadString(action.Payload, "captureId"))
		msg := resp.Message
		if msg == "" {
			if resp.OK {
				msg = "已创建贴图"
			} else {
				msg = "创建贴图失败"
			}
		}
		c.setLastAction(contracts.ActionResult{OK: resp.OK, Message: msg}, defaultDur)
		if resp.OK && active != nil {
			c.recordUse(active.ID)
			c.requestHide()
		}
		return
	}

	if action.ID == "recognize_qr" && payloadString(action.Payload, "captureId") != "" {
		if c.deps.QRScan == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "二维码服务不可用"}, defaultDur)
			return
		}
		res := c.deps.QRScan.DecodeCapture(payloadString(action.Payload, "captureId"))
		if res.OK && res.Text != "" {
			copied := c.writeClipboardText(res.Text)
			msg := "已识别二维码: " + clipText(res.Text, 42)
			if copied {
				msg = "已识别并复制二维码: " + clipText(res.Text, 42)
			}
			c.setLastAction(contracts.ActionResult{OK: copied, Message: msg}, actionDuration(action, 1800*time.Millisecond))
		} else {
			msg := res.Error
			if msg == "" {
				msg = "未识别到二维码"
			}
			c.setLastAction(contracts.ActionResult{OK: false, Message: msg}, actionDuration(action, 1800*time.Millisecond))
		}
		return
	}

	if action.ID == "pin_qr" && payloadString(action.Payload, "text") != "" {
		if c.deps.Pinned == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "贴图服务不可用"}, defaultDur)
			return
		}
		resp := c.deps.Pinned.OpenQRText(payloadString(action.Payload, "text"))
		msg := resp.Message
		if msg == "" {
			if resp.OK {
				msg = "已创建贴图"
			} else {
				msg = "创建贴图失败"
			}
		}
		c.setLastAction(contracts.ActionResult{OK: resp.OK, Message: msg}, defaultDur)
		if resp.OK && active != nil {
			c.recordUse(active.ID)
		}
		return
	}

	if action.ID == "image_index_recent" {
		if c.deps.ImageIndex == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "图片索引服务不可用"}, defaultDur)
			return
		}
		limit := payloadInt(action.Payload, "limit", 30)
		resp := c.deps.ImageIndex.IndexRecent(imageindex.IndexRequest{Limit: limit})
		if resp.OK {
			c.setLastAction(contracts.ActionResult{
				OK:      true,
				Message: fmt.Sprintf("已索引 %d 张，跳过 %d 张", resp.Indexed, resp.Skipped),
			}, actionDuration(action, 1800*time.Millisecond))
			if active != nil {
				c.recordUse(active.ID)
			}
		} else {
			errSuffix := ""
			if resp.LastError != "" {
				errSuffix = "：" + resp.LastError
			}
			c.setLastAction(contracts.ActionResult{
				OK:      false,
				Message: fmt.Sprintf("图片索引失败 %d 张%s", resp.Failed, errSuffix),
			}, actionDuration(action, 1800*time.Millisecond))
		}
		c.refreshCurrentQuery()
		return
	}

	if (action.ID == "favorite" || action.ID == "unfavorite") && resultID != "" {
		fav := payloadBool(action.Payload, "favorite")
		saved := c.deps.SetResultFavorite != nil && c.deps.SetResultFavorite(resultID, fav)
		fallback := "已取消收藏"
		if fav {
			fallback = "已收藏"
		}
		if saved {
			c.setLastAction(contracts.ActionResult{OK: true, Message: feedbackSuccessLabel(action, fallback)}, defaultDur)
		} else {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "收藏失败"}, defaultDur)
		}
		c.refreshCurrentQuery()
		return
	}

	if (action.ID == "clipboard_pin" || action.ID == "clipboard_unpin") && payloadString(action.Payload, "clipboardId") != "" {
		if c.deps.Clipboard == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "剪贴板服务不可用"}, defaultDur)
			return
		}
		status := c.deps.Clipboard.TogglePin(payloadString(action.Payload, "clipboardId"))
		if status.LastSaveError != "" {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "置顶操作失败：" + status.LastSaveError}, defaultDur)
		} else {
			fallback := "已取消置顶"
			if action.ID == "clipboard_pin" {
				fallback = "已置顶"
			}
			c.setLastAction(contracts.ActionResult{OK: true, Message: feedbackSuccessLabel(action, fallback)}, defaultDur)
		}
		c.refreshCurrentQuery()
		return
	}

	if action.ID == "clipboard_delete" && payloadString(action.Payload, "clipboardId") != "" {
		if pendingKey != confirmKey {
			c.setPendingConfirmation(confirmKey, confirmTimeout(action))
			c.setLastAction(contracts.ActionResult{
				OK:                   false,
				Message:              "再次点击或按 Enter 确认：删除剪贴板记录",
				RequiresConfirmation: true,
			}, confirmTimeout(action))
			return
		}
		c.clearPendingConfirmation()
		if c.deps.Clipboard == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "剪贴板服务不可用"}, defaultDur)
			return
		}
		status := c.deps.Clipboard.Delete(payloadString(action.Payload, "clipboardId"))
		if status.LastSaveError != "" {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "删除失败：" + status.LastSaveError}, defaultDur)
		} else {
			c.setLastAction(contracts.ActionResult{OK: true, Message: feedbackSuccessLabel(action, "已删除")}, defaultDur)
		}
		c.refreshCurrentQuery()
		return
	}

	if action.ID == "clear_unpinned" {
		if pendingKey != confirmKey {
			c.setPendingConfirmation(confirmKey, confirmTimeout(action))
			label := "清空未置顶剪贴板历史"
			if strings.HasPrefix(command, "capture:") {
				label = "清空未置顶捕获历史"
			}
			c.setLastAction(contracts.ActionResult{
				OK:                   false,
				Message:              "再次点击或按 Enter 确认：" + label,
				RequiresConfirmation: true,
			}, confirmTimeout(action))
			return
		}
		c.clearPendingConfirmation()
		switch command {
		case "clipboard:clear_unpinned":
			if c.deps.Clipboard != nil {
				status := c.deps.Clipboard.ClearUnpinned()
				if status.LastSaveError != "" {
					c.setLastAction(contracts.ActionResult{OK: false, Message: "清理失败：" + status.LastSaveError}, defaultDur)
				} else {
					c.setLastAction(contracts.ActionResult{OK: true, Message: feedbackSuccessLabel(action, "已清空未置顶剪贴板历史")}, defaultDur)
				}
				c.refreshCurrentQuery()
				return
			}
		case "capture:clear_unpinned":
			if c.deps.Capture != nil {
				status := c.deps.Capture.ClearUnpinned()
				if status.LastSaveError != "" {
					c.setLastAction(contracts.ActionResult{OK: false, Message: "清理失败：" + status.LastSaveError}, defaultDur)
				} else {
					c.setLastAction(contracts.ActionResult{OK: true, Message: feedbackSuccessLabel(action, "已清空未置顶捕获历史")}, defaultDur)
				}
				c.refreshCurrentQuery()
				return
			}
		}
		c.setLastAction(contracts.ActionResult{OK: false, Message: "不支持的清理命令"}, 1800*time.Millisecond)
		return
	}

	if action.ID == "recognize_clipboard_qr" && payloadString(action.Payload, "clipboardId") != "" {
		if c.deps.Clipboard == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "剪贴板服务不可用"}, defaultDur)
			return
		}
		res := c.deps.Clipboard.DecodeImageQRCode(payloadString(action.Payload, "clipboardId"))
		if res.OK && res.Text != "" {
			copied := c.writeClipboardText(res.Text)
			msg := "已识别二维码: " + clipText(res.Text, 42)
			if copied {
				msg = "已识别并复制二维码: " + clipText(res.Text, 42)
			}
			c.setLastAction(contracts.ActionResult{OK: copied, Message: msg}, actionDuration(action, 1800*time.Millisecond))
			if active != nil {
				c.recordUse(active.ID)
			}
		} else {
			msg := res.Error
			if msg == "" {
				msg = "未识别到二维码"
			}
			c.setLastAction(contracts.ActionResult{OK: false, Message: msg}, actionDuration(action, 1800*time.Millisecond))
		}
		return
	}

	if action.ID == "clipboard_image_to_capture" && payloadString(action.Payload, "clipboardId") != "" {
		if c.deps.Clipboard == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "剪贴板服务不可用"}, defaultDur)
			return
		}
		status := c.deps.Clipboard.AddImageToCapture(payloadString(action.Payload, "clipboardId"))
		errMsg := status.LastCaptureError
		if errMsg == "" {
			errMsg = status.LastSaveError
		}
		if errMsg != "" {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "加入截图历史失败：" + errMsg}, defaultDur)
		} else {
			c.setLastAction(contracts.ActionResult{OK: true, Message: feedbackSuccessLabel(action, "已加入截图历史")}, defaultDur)
			if active != nil {
				c.recordUse(active.ID)
			}
		}
		return
	}

	if action.ID == "pin_clipboard_image" && payloadString(action.Payload, "clipboardId") != "" {
		if c.deps.Pinned == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "贴图服务不可用"}, defaultDur)
			return
		}
		resp := c.deps.Pinned.OpenClipboardImage(payloadString(action.Payload, "clipboardId"))
		msg := resp.Message
		if msg == "" {
			if resp.OK {
				msg = "已创建贴图"
			} else {
				msg = "创建贴图失败"
			}
		}
		c.setLastAction(contracts.ActionResult{OK: resp.OK, Message: msg}, defaultDur)
		if resp.OK && active != nil {
			c.recordUse(active.ID)
			c.requestHide()
		}
		return
	}

	if action.ID == "copy_clipboard_image" && payloadString(action.Payload, "clipboardId") != "" {
		if c.deps.Clipboard == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "剪贴板服务不可用"}, defaultDur)
			return
		}
		resp := c.deps.Clipboard.CopyImage(payloadString(action.Payload, "clipboardId"))
		c.setLastAction(resp, defaultDur)
		if resp.OK && active != nil {
			c.recordUse(active.ID)
		}
		return
	}

	if action.ID == "run_workflow" && payloadString(action.Payload, "workflowId") != "" {
		if c.deps.Workflow == nil {
			c.setLastAction(contracts.ActionResult{OK: false, Message: "工作流服务不可用"}, defaultDur)
			return
		}
		clipStr := ""
		if c.deps.ReadClipboardText != nil {
			clipStr = c.deps.ReadClipboardText()
		}
		res := c.deps.Workflow.Run(workflows.RunRequest{
			WorkflowID:    payloadString(action.Payload, "workflowId"),
			Input:         payloadString(action.Payload, "input"),
			ClipboardText: clipStr,
			Confirmed:     pendingKey == confirmKey,
		})
		if res.OK && res.Output != "" {
			copied := c.writeClipboardText(res.Output)
			msg := res.Message + "，复制失败"
			if copied {
				msg = res.Message + "，结果已复制"
			}
			c.setLastAction(contracts.ActionResult{OK: copied, Message: msg}, actionDuration(action, 1800*time.Millisecond))
			if copied {
				if c.deps.Clipboard != nil {
					go c.deps.Clipboard.AddText(res.Output, "workflow")
				}
				if active != nil {
					c.recordUse(active.ID)
				}
			}
		} else {
			dur := actionDuration(action, 1800*time.Millisecond)
			if res.RequiresConfirmation {
				dur = confirmTimeout(action)
			}
			c.setLastAction(contracts.ActionResult{
				OK:                   res.OK,
				Message:              res.Message,
				RequiresConfirmation: res.RequiresConfirmation,
				RiskReasons:          res.RiskReasons,
			}, dur)
		}
		if res.RequiresConfirmation {
			c.setPendingConfirmation(confirmKey, confirmTimeout(action))
		} else {
			c.clearPendingConfirmation()
		}
		return
	}

	if action.Kind == contracts.ActionCopy {
		text := payloadString(action.Payload, "text")
		if text == "" && active != nil {
			if active.Detail != "" {
				text = active.Detail
			} else {
				text = active.Title
			}
		}
		copied := c.writeClipboardText(text)
		resp := contracts.ActionResult{OK: copied, Message: feedbackSuccessLabel(action, "已复制")}
		if c.deps.Platform != nil {
			if pResp := c.deps.Platform.ExecuteAction(action); pResp.Message != "" {
				resp = pResp
			}
		}
		if !copied {
			resp = contracts.ActionResult{OK: false, Message: "复制失败"}
		}
		c.setLastAction(resp, defaultDur)
		if copied && active != nil {
			c.recordUse(active.ID)
			if c.deps.Clipboard != nil {
				go c.deps.Clipboard.AddText(text, "action")
			}
		}
		return
	}

	if c.deps.Platform == nil {
		c.setLastAction(contracts.ActionResult{OK: false, Message: action.Label + " 执行失败：平台服务不可用"}, defaultDur)
		return
	}
	toExec := action
	if pendingKey == confirmKey {
		cloned := make(map[string]interface{}, len(action.Payload)+2)
		for k, v := range action.Payload {
			cloned[k] = v
		}
		cloned["confirmed"] = true
		cloned["confirm"] = true
		toExec.Payload = cloned
	}
	resp := c.deps.Platform.ExecuteAction(toExec)
	dur := defaultDur
	if resp.RequiresConfirmation {
		dur = confirmTimeout(action)
		c.setPendingConfirmation(confirmKey, dur)
	} else {
		c.clearPendingConfirmation()
	}
	c.setLastAction(resp, dur)
	if resp.OK {
		if active != nil {
			c.recordUse(active.ID)
		}
		if action.Kind == contracts.ActionOpen || action.Kind == contracts.ActionOpenParent {
			c.requestHide()
		}
	}
}

func actionConfirmationKey(action contracts.PreviewAction, result *contracts.SearchResult) string {
	resID := ""
	if result != nil {
		resID = result.ID
	}
	return strings.Join([]string{
		resID,
		action.ID,
		string(action.Kind),
		payloadString(action.Payload, "command"),
		payloadString(action.Payload, "arguments"),
		payloadString(action.Payload, "workingDir"),
		payloadString(action.Payload, "workflowId"),
		payloadString(action.Payload, "input"),
	}, "|")
}

func actionDuration(action contracts.PreviewAction, fallback time.Duration) time.Duration {
	if action.Feedback != nil && action.Feedback.DurationMS > 0 {
		return time.Duration(action.Feedback.DurationMS) * time.Millisecond
	}
	return fallback
}

func confirmTimeout(action contracts.PreviewAction) time.Duration {
	requested := 0
	if action.Feedback != nil {
		requested = action.Feedback.DurationMS
	}
	ms := requested + 2600
	if ms < 5000 {
		ms = 5000
	}
	return time.Duration(ms) * time.Millisecond
}

func feedbackSuccessLabel(action contracts.PreviewAction, fallback string) string {
	if action.Feedback != nil && strings.TrimSpace(action.Feedback.SuccessLabel) != "" {
		return strings.TrimSpace(action.Feedback.SuccessLabel)
	}
	return fallback
}

func payloadString(payload map[string]interface{}, key string) string {
	if payload == nil {
		return ""
	}
	v, ok := payload[key]
	if !ok || v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return s
	default:
		return fmt.Sprint(s)
	}
}

func payloadBool(payload map[string]interface{}, key string) bool {
	if payload == nil {
		return false
	}
	v, ok := payload[key]
	if !ok || v == nil {
		return false
	}
	b, _ := v.(bool)
	return b
}

func payloadInt(payload map[string]interface{}, key string, fallback int) int {
	if payload == nil {
		return fallback
	}
	v, ok := payload[key]
	if !ok || v == nil {
		return fallback
	}
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return fallback
	}
}

func clipText(text string, maxRunes int) string {
	normalized := strings.Join(strings.Fields(text), " ")
	runes := []rune(normalized)
	if len(runes) <= maxRunes {
		return normalized
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

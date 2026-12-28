package apitestingui

import (
	"fmt"
	"strings"
	"time"

	"fancun/internal/mygoui"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

const (
	ssePreviewRuneLimit = 480
	sseMaxRenderedCards = 100
)

type sseEventItem struct {
	Seq        int
	Event      string
	ID         string
	Data       string
	Bytes      int
	Partial    bool
	ReceivedAt time.Time
}

// ParseSSEEvents parses raw text/event-stream content into discrete SSE events
// according to the W3C EventSource framing rules, preserving any in-flight trailing event.
func ParseSSEEvents(raw string) []sseEventItem {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	lines := strings.Split(normalized, "\n")
	var events []sseEventItem
	var curEvent, curID string
	var dataLines []string
	hasFields := false

	flush := func(partial bool) {
		if !hasFields {
			return
		}
		evName := strings.TrimSpace(curEvent)
		if evName == "" {
			evName = "message"
		}
		data := strings.Join(dataLines, "\n")
		events = append(events, sseEventItem{
			Seq:     len(events) + 1,
			Event:   evName,
			ID:      strings.TrimSpace(curID),
			Data:    data,
			Bytes:   len(data),
			Partial: partial,
		})
		curEvent = ""
		curID = ""
		dataLines = nil
		hasFields = false
	}

	for _, line := range lines {
		if line == "" {
			flush(false)
			continue
		}
		if strings.HasPrefix(line, ":") {
			// SSE comment / keepalive line
			continue
		}
		fieldName := line
		fieldVal := ""
		if idx := strings.IndexByte(line, ':'); idx >= 0 {
			fieldName = line[:idx]
			fieldVal = line[idx+1:]
			if strings.HasPrefix(fieldVal, " ") {
				fieldVal = fieldVal[1:]
			}
		}
		switch fieldName {
		case "event":
			curEvent = fieldVal
			hasFields = true
		case "data":
			dataLines = append(dataLines, fieldVal)
			hasFields = true
		case "id":
			curID = fieldVal
			hasFields = true
		case "retry":
			hasFields = true
		}
	}
	flush(true)
	return events
}

func (w *workbench) syncSSEEventsFromBody(body string) {
	parsed := ParseSSEEvents(body)
	now := time.Now()
	prev := w.uiSSEEvents
	for i := range parsed {
		if i < len(prev) && !prev[i].ReceivedAt.IsZero() && prev[i].Event == parsed[i].Event {
			parsed[i].ReceivedAt = prev[i].ReceivedAt
		} else {
			parsed[i].ReceivedAt = now
		}
	}
	w.uiSSEEvents = parsed
}

func sseEventTagColor(eventName string) display.TagColor {
	switch strings.ToLower(strings.TrimSpace(eventName)) {
	case "ping", "heartbeat", "keepalive":
		return display.TagGray
	case "error", "fail", "failed":
		return display.TagError
	case "done", "complete", "completed", "end":
		return display.TagSuccess
	case "message", "data":
		return display.TagBlue
	default:
		return display.TagPurple
	}
}

func formatSSEEventPreview(data string, expanded bool) (string, bool, bool) {
	trimmed := strings.TrimSpace(data)
	if trimmed == "" {
		return "(空 data)", false, false
	}
	isJSON := mygoui.LooksLikeJSON(trimmed)
	runes := []rune(trimmed)
	isLarge := len(runes) > ssePreviewRuneLimit
	if !expanded && isLarge {
		snippet := string(runes[:ssePreviewRuneLimit]) + " ..."
		return snippet, true, isJSON
	}
	if isJSON {
		if pretty, ok := mygoui.FormatJSONLossless(trimmed); ok {
			return pretty, isLarge, true
		}
	}
	return trimmed, isLarge, isJSON
}

func (w *workbench) renderSSEResponseBody(c *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	events := w.uiSSEEvents
	totalCount := len(events)
	pingCount := 0
	for _, ev := range events {
		if strings.EqualFold(ev.Event, "ping") || strings.EqualFold(ev.Event, "heartbeat") {
			pingCount++
		}
	}

	// Live SSE status & control strip
	pulseAlpha := float32(1.0)
	if snap.runningReq && (time.Now().UnixMilli()/450)%2 == 1 {
		pulseAlpha = 0.35
	}
	dotColor := tk.TextTertiary
	liveText := fmt.Sprintf("SSE 已结束 · 共 %d 条事件", totalCount)
	if snap.runningReq {
		dotColor = tk.Success
		liveText = fmt.Sprintf("SSE 实时接收中 · 已收 %d 条事件", totalCount)
		if !snap.runningStartedAt.IsZero() {
			liveText += fmt.Sprintf(" · %.1fs", time.Since(snap.runningStartedAt).Seconds())
		}
	}
	if totalCount > 0 {
		last := events[totalCount-1]
		if !last.ReceivedAt.IsZero() {
			liveText += " · 最新 " + last.ReceivedAt.Format("15:04:05")
		}
	}

	ui.Row(c).
		Padding(8, 10).
		Gap(8).
		AlignItems(ui.Center).
		Radius(tk.BorderRadius).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Shrink(0).
		Children(func() {
			ui.Box(c).Size(8, 8).Radius(4).Background(dotColor).Opacity(pulseAlpha).Shrink(0)
			ui.Text(c, liveText).FontSize(12).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()

			if pingCount > 0 && !w.uiSSERawMode {
				pingVar := action.Text
				pingLabel := fmt.Sprintf("隐藏 ping (%d)", pingCount)
				if w.uiSSEHidePing {
					pingVar = action.Filled
					pingLabel = fmt.Sprintf("已隐藏 ping (%d)", pingCount)
				}
				if action.Button(c, pingLabel, action.ButtonProps{Variant: pingVar, Size: theme.Small}).Shrink(0).Clicked() {
					w.uiSSEHidePing = !w.uiSSEHidePing
				}
			}

			if !w.uiSSERawMode {
				orderLabel := "最新在前"
				if w.uiSSEChronological {
					orderLabel = "时间正序"
				}
				if action.Button(c, orderLabel, action.ButtonProps{Variant: action.Default, Size: theme.Small}).Shrink(0).Clicked() {
					w.uiSSEChronological = !w.uiSSEChronological
				}
			}

			modeLabel := "原始流"
			modeVar := action.Default
			if w.uiSSERawMode {
				modeLabel = "事件流"
				modeVar = action.Filled
			}
			if action.Button(c, modeLabel, action.ButtonProps{Variant: modeVar, Size: theme.Small}).Shrink(0).Clicked() {
				w.uiSSERawMode = !w.uiSSERawMode
			}
		})

	if w.uiSSERawMode {
		field.TextArea(c, &w.uiRespBody, field.TextAreaProps{
			Placeholder: "等待 SSE 原始数据流...",
			MinRows:     14,
			MaxRows:     32,
		}).Font("monospace").FontSize(12.5).ReadOnly(true).Label("响应正文")
		if snap.runningReq {
			sentinel := ui.Box(c.Key("sse-raw-tail")).Height(1)
			sentinel.ScrollIntoView()
		}
		return
	}

	// Filter events
	visible := make([]sseEventItem, 0, totalCount)
	for _, ev := range events {
		if w.uiSSEHidePing && (strings.EqualFold(ev.Event, "ping") || strings.EqualFold(ev.Event, "heartbeat")) {
			continue
		}
		visible = append(visible, ev)
	}

	if len(visible) == 0 {
		msg := "已建立 SSE 连接，等待服务端推送事件..."
		if !snap.runningReq {
			msg = "暂无可展示的 SSE 事件"
		}
		ui.Row(c).
			Padding(20, 12).
			Justify(ui.Center).
			AlignItems(ui.Center).
			Radius(tk.BorderRadius).
			Background(tk.BgContainer).
			Border(1, tk.BorderSecondary).
			AlignSelf(ui.Stretch).
			Children(func() {
				ui.Text(c, msg).FontSize(12.5).TextColor(tk.TextSecondary)
			})
		return
	}

	truncatedCount := 0
	if len(visible) > sseMaxRenderedCards {
		truncatedCount = len(visible) - sseMaxRenderedCards
		visible = visible[truncatedCount:]
	}
	if truncatedCount > 0 {
		ui.Text(c, fmt.Sprintf("仅展示最新 %d 条事件（已折叠更早的 %d 条，切换「原始流」或点击「复制」查看完整内容）", len(visible), truncatedCount)).
			FontSize(11.5).TextColor(tk.TextTertiary)
	}

	if w.uiSSEExpanded == nil {
		w.uiSSEExpanded = make(map[int]bool)
	}

	// Render newest-first by default so incoming SSE events immediately appear at the top.
	startIdx, endIdx, step := len(visible)-1, -1, -1
	if w.uiSSEChronological {
		startIdx, endIdx, step = 0, len(visible), 1
	}
	for i := startIdx; i != endIdx; i += step {
		ev := visible[i]
		isNewest := ev.Seq == totalCount
		w.renderSSEEventCard(c.Key(fmt.Sprintf("sse-ev-%d", ev.Seq)), tk, ev, isNewest && snap.runningReq)
	}
	if w.uiSSEChronological && snap.runningReq {
		sentinel := ui.Box(c.Key("sse-list-tail")).Height(1)
		sentinel.ScrollIntoView()
	}
}

func (w *workbench) renderSSEEventCard(c *ui.Context, tk *theme.Tokens, ev sseEventItem, highlightLive bool) {
	expanded := w.uiSSEExpanded[ev.Seq]
	previewText, isLarge, isJSON := formatSSEEventPreview(ev.Data, expanded)

	borderColor := tk.BorderSecondary
	if highlightLive {
		borderColor = tk.PrimaryBorder
	}

	ui.Column(c).
		Padding(8, 10).
		Gap(6).
		Radius(tk.BorderRadius).
		Background(tk.BgContainer).
		Border(1, borderColor).
		AlignSelf(ui.Stretch).
		Shrink(0).
		Children(func() {
			// Card Header
			ui.Row(c).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
				ui.Text(c, fmt.Sprintf("#%d", ev.Seq)).
					Font("monospace").FontSize(11.5).FontWeight(700).TextColor(tk.TextSecondary).Shrink(0).SingleLine()

				display.Tag(c, ev.Event, display.TagProps{
					Color: sseEventTagColor(ev.Event),
					Size:  theme.Small,
				}).Shrink(0)

				if ev.ID != "" {
					ui.Text(c, "id:"+ev.ID).Font("monospace").FontSize(11).TextColor(tk.TextTertiary).Shrink(0).SingleLine()
				}
				if ev.Partial {
					display.Tag(c, "接收中", display.TagProps{Color: display.TagWarning, Size: theme.Small}).Shrink(0)
				}

				ui.Box(c).Grow(1).MinWidth(0)

				if !ev.ReceivedAt.IsZero() {
					ui.Text(c, ev.ReceivedAt.Format("15:04:05")).
						Font("monospace").FontSize(11).TextColor(tk.TextTertiary).Shrink(0).SingleLine()
				}
				ui.Text(c, mygoui.FormatBytes(int64(ev.Bytes))).
					Font("monospace").FontSize(11).TextColor(tk.TextTertiary).Shrink(0).SingleLine()

				if isLarge {
					toggleText := "展开"
					if expanded {
						toggleText = "收起"
					}
					if action.Button(c, toggleText, action.ButtonProps{Variant: action.Text, Size: theme.Small}).Shrink(0).Clicked() {
						w.uiSSEExpanded[ev.Seq] = !expanded
					}
				}
				if action.ActionIcon(c, lucide.Copy(), action.ActionIconProps{
					Size:  theme.Small,
					Title: "复制事件数据",
				}).Shrink(0).Clicked() {
					if w.deps.CopyText != nil && w.deps.CopyText(ev.Data) {
						w.notifySuccess(fmt.Sprintf("已复制事件 #%d", ev.Seq))
					}
				}
			})

			// Event Data Payload (JSON syntax-highlighted when JSON)
			if isJSON {
				mygoui.JSONBlock(c.Key("json"), previewText, 12)
			} else {
				ui.Column(c).
					Padding(8, 10).
					Radius(tk.BorderRadiusSM).
					Background(tk.BgLayout).
					Border(1, tk.BorderSecondary).
					AlignSelf(ui.Stretch).
					Children(func() {
						ui.Text(c, previewText).
							Font("monospace").
							FontSize(12).
							TextColor(tk.Text).
							AlignSelf(ui.Stretch)
					})
			}

			if isLarge && !expanded {
				ui.Row(c).Justify(ui.End).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
					label := fmt.Sprintf("展开完整内容 (%s)", mygoui.FormatBytes(int64(ev.Bytes)))
					if isJSON {
						label = fmt.Sprintf("展开完整 JSON (%s)", mygoui.FormatBytes(int64(ev.Bytes)))
					}
					if action.Button(c, label, action.ButtonProps{Variant: action.Link, Size: theme.Small}).Clicked() {
						w.uiSSEExpanded[ev.Seq] = true
					}
				})
			}
		})
}

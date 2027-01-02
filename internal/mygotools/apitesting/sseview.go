package apitestingui

import (
	"fmt"
	"strings"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const ssePreviewRuneLimit = 480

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

func sseEventTagColor(eventName string) mygoui.TagColor {
	switch strings.ToLower(strings.TrimSpace(eventName)) {
	case "ping", "heartbeat", "keepalive":
		return mygoui.TagDefault
	case "error", "fail", "failed":
		return mygoui.TagError
	case "done", "complete", "completed", "end":
		return mygoui.TagSuccess
	case "message", "data":
		return mygoui.TagBlue
	default:
		return mygoui.TagPurple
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

func (w *workbench) renderSSEStreamTab() {
	liveTextMemo := ui.NewMemo(func() string {
		events := w.sseEventsSig.Get()
		total := len(events)
		running := w.runningReqSig.Get()
		var base string
		if running {
			base = fmt.Sprintf("SSE 实时接收中 · 已收 %d 条事件", total)
		} else {
			base = fmt.Sprintf("SSE 已结束 · 共 %d 条事件", total)
		}
		if total > 0 {
			last := events[total-1]
			if !last.ReceivedAt.IsZero() {
				base += " · 最新 " + last.ReceivedAt.Format("15:04:05")
			}
		}
		return base
	})

	pingCountMemo := ui.NewMemo(func() int {
		n := 0
		for _, ev := range w.sseEventsSig.Get() {
			if strings.EqualFold(ev.Event, "ping") || strings.EqualFold(ev.Event, "heartbeat") {
				n++
			}
		}
		return n
	})

	hasPingMemo := ui.NewMemo(func() bool {
		return pingCountMemo.Get() > 0 && !w.sseRawModeSig.Get()
	})

	pingLabelMemo := ui.NewMemo(func() string {
		cnt := pingCountMemo.Get()
		if w.sseHidePingSig.Get() {
			return fmt.Sprintf("已隐藏 ping (%d)", cnt)
		}
		return fmt.Sprintf("隐藏 ping (%d)", cnt)
	})

	orderLabelMemo := ui.NewMemo(func() string {
		if w.sseChronologicalSig.Get() {
			return "时间正序"
		}
		return "最新在前"
	})

	modeLabelMemo := ui.NewMemo(func() string {
		if w.sseRawModeSig.Get() {
			return "事件流"
		}
		return "原始流"
	})

	visibleEventsMemo := ui.NewMemoFunc(func() []sseEventItem {
		events := w.sseEventsSig.Get()
		hidePing := w.sseHidePingSig.Get()
		chrono := w.sseChronologicalSig.Get()
		visible := make([]sseEventItem, 0, len(events))
		for _, ev := range events {
			if hidePing && (strings.EqualFold(ev.Event, "ping") || strings.EqualFold(ev.Event, "heartbeat")) {
				continue
			}
			visible = append(visible, ev)
		}
		if !chrono && len(visible) > 1 {
			for i, j := 0, len(visible)-1; i < j; i, j = i+1, j-1 {
				visible[i], visible[j] = visible[j], visible[i]
			}
		}
		return visible
	}, nil)

	hasVisibleMemo := ui.NewMemo(func() bool {
		return len(visibleEventsMemo.Get()) > 0
	})

	emptyTextMemo := ui.NewMemo(func() string {
		if w.runningReqSig.Get() {
			return "已建立 SSE 连接，等待服务端推送事件..."
		}
		return "暂无可展示的 SSE 事件"
	})

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
		// Control Strip
		ui.Row().Style(
			s.Padding(8, 10),
			s.Gap(8),
			s.Align(s.Center),
			s.Radius(8),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.AlignSelf(s.Stretch),
			s.NoShrink(true),
		).Children(func() {
			mygoui.PulseDot(s.Palette.Success, w.runningReqSig)
			ui.Text(liveTextMemo).Style(
				s.FontSize(12),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)

			ui.Show(hasPingMemo, func() {
				smallReactiveButton(pingLabelMemo, nil, func() {
					w.sseHidePingSig.Set(!w.sseHidePingSig.Peek())
				})
			})

			ui.Show(func() bool { return !w.sseRawModeSig.Get() }, func() {
				smallReactiveButton(orderLabelMemo, nil, func() {
					w.sseChronologicalSig.Set(!w.sseChronologicalSig.Peek())
				})
			})

			smallReactiveButton(modeLabelMemo, nil, func() {
				w.sseRawModeSig.Set(!w.sseRawModeSig.Peek())
			})
		})

		// Body: Raw editor or virtualized ui.List of SSE event cards
		ui.Show(w.sseRawModeSig, func() {
			ui.Box().Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
				s.Radius(8),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.Background(s.Palette.Surface),
				s.Overflow(s.Clip),
			).Children(func() {
				editor.View(w.sseRawState).Style(s.Width(s.Fill), s.Height(s.Fill))
			})
		}, func() {
			ui.Show(hasVisibleMemo, func() {
				ui.List(visibleEventsMemo, func(ev sseEventItem) int { return ev.Seq }, func(ev sseEventItem, _ ui.ListRow) {
					w.renderSSEEventCard(ev)
				}).
					EstimatedRowHeight(96).
					Label("SSE 事件列表").
					Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
			}, func() {
				mygoui.EmptyState(lucide.Activity(), "SSE 事件流", "", func() {
					ui.Text(emptyTextMemo).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				})
			})
		})
	})
}

func (w *workbench) renderSSEEventCard(ev sseEventItem) {
	expandedMemo := ui.NewMemo(func() bool {
		return w.sseExpandedSet.Has(ev.Seq)
	})
	_, isLarge, isJSON := formatSSEEventPreview(ev.Data, false)

	previewMemo := ui.NewMemo(func() string {
		text, _, _ := formatSSEEventPreview(ev.Data, expandedMemo.Get())
		return text
	})

	toggleLabelMemo := ui.NewMemo(func() string {
		if expandedMemo.Get() {
			return "收起"
		}
		return "展开"
	})

	ui.Box().Style(s.Padding(0, 0, 6, 0), s.AlignSelf(s.Stretch)).Children(func() {
		ui.Column().Style(
			s.Padding(8, 10),
			s.Gap(6),
			s.Radius(8),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.AlignSelf(s.Stretch),
		).Children(func() {
			// Card Header
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
				ui.Text(fmt.Sprintf("#%d", ev.Seq)).Style(
					s.Font(mygoui.MonoFont),
					s.FontSize(12),
					s.FontWeight(s.Bold),
					s.TextColor(s.Palette.TextMuted),
					s.NoShrink(true),
					s.NoWrap(true),
				)
				mygoui.Tag(ev.Event, sseEventTagColor(ev.Event))
				if ev.ID != "" {
					ui.Text("id:"+ev.ID).Style(
						s.Font(mygoui.MonoFont),
						s.FontSize(11),
						s.TextColor(s.Palette.TextMuted),
						s.NoShrink(true),
						s.NoWrap(true),
					)
				}
				if ev.Partial {
					mygoui.Tag("接收中", mygoui.TagWarning)
				}
				ui.Box().Style(s.Grow(1), s.MinWidth(0))
				if !ev.ReceivedAt.IsZero() {
					ui.Text(ev.ReceivedAt.Format("15:04:05")).Style(
						s.Font(mygoui.MonoFont),
						s.FontSize(11),
						s.TextColor(s.Palette.TextMuted),
						s.NoShrink(true),
						s.NoWrap(true),
					)
				}
				ui.Text(mygoui.FormatBytes(int64(ev.Bytes))).Style(
					s.Font(mygoui.MonoFont),
					s.FontSize(11),
					s.TextColor(s.Palette.TextMuted),
					s.NoShrink(true),
					s.NoWrap(true),
				)
				if isLarge {
					smallReactiveButton(toggleLabelMemo, nil, func() {
						w.sseExpandedSet.Toggle(ev.Seq)
					})
				}
				mygoui.ActionIcon(lucide.Copy(), mygoui.ActionIconProps{
					Size:  mygoui.SizeSmall,
					Title: "复制事件数据",
					OnClick: func() {
						if w.deps.CopyText != nil && w.deps.CopyText(ev.Data) {
							w.notifySuccess(fmt.Sprintf("已复制事件 #%d", ev.Seq))
						}
					},
				})
			})

			// Event Payload
			if isJSON {
				mygoui.JSONBlock(previewMemo.Get, 12)
			} else {
				ui.Column().Style(
					s.Padding(8, 10),
					s.Radius(6),
					s.Background(s.Palette.Background),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
					s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Text(previewMemo).Style(
						s.Font(mygoui.MonoFont),
						s.FontSize(12),
						s.TextColor(s.Palette.Text),
						s.AlignSelf(s.Stretch),
					)
				})
			}
		})
	})
}

func smallReactiveButton(label ui.Reader[string], disabled ui.Reader[bool], onClick func()) ui.Element {
	btn := ui.ButtonBase().Style(
		s.Padding(4, 9),
		s.Gap(5),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.TextColor(s.Palette.Text),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.Accent)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	if disabled != nil {
		btn.Disabled(disabled.Get)
	}
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		ui.Text(label.Get).Style(s.NoWrap(true))
	})
	return btn
}

package jsoncmp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"fancun/internal/jsoncompare"
	"fancun/internal/mygoui"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/nav"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

const (
	defaultSampleLeft = `{
  "app": "Fancun",
  "version": "1.0",
  "features": ["launcher", "clipboard", "netmon"],
  "window": {
    "width": 1080,
    "theme": "light"
  }
}`
	defaultSampleRight = `{
  "app": "Fancun",
  "version": 2,
  "features": ["launcher", "clipboard", "netmon", "airplay"],
  "window": {
    "width": 1200,
    "theme": "light",
    "native": true
  }
}`
)

type Deps struct {
	Compare  *jsoncompare.Service
	CopyText func(string) bool
}

type diffRow struct {
	Key        string
	Path       string
	Kind       string // added | removed | changed | type
	LeftValue  string
	RightValue string
}

type unifiedDiffLine struct {
	Kind   string // meta | added | removed | context | info
	LineNo int
	Text   string
}

type controller struct {
	deps Deps

	mu   sync.Mutex
	win  *mygo.Window
	stop bool

	// UI-bound inputs (stable addresses across frames)
	leftText         string
	rightText        string
	sortKeys         bool
	ignoreArrayOrder bool
	activeTab        int

	// Comparison state
	lastResult   jsoncompare.CompareResult
	hasResult    bool
	statusBadge  string
	statusTone   display.TagColor
	countsBadge  string
	diffRows     []diffRow
	lineDiffRows []unifiedDiffLine
	emptyMsg     string
	footerInfo   string

	toasts mygoui.ToastQueue
}

// NewView builds the MyGo + Lobe MyGo JSON compare & formatter view.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := newController(deps)
	content = ui.View(ctrl.render)
	bindWindow = func(w *mygo.Window) {
		ctrl.mu.Lock()
		if !ctrl.stop {
			ctrl.win = w
		}
		ctrl.mu.Unlock()
	}
	refresh = ctrl.refresh
	cleanup = ctrl.cleanup
	return content, bindWindow, refresh, cleanup
}

func newController(deps Deps) *controller {
	c := &controller{
		deps:        deps,
		leftText:    defaultSampleLeft,
		rightText:   defaultSampleRight,
		sortKeys:    true,
		statusBadge: "待对比",
		countsBadge: "+0 / -0 / ~0",
		emptyMsg:    "点击「对比」开始语义差异分析",
		footerInfo:  "对象字段顺序不影响语义对比 · 点击差异行可复制单条记录",
	}
	c.compare(false)
	return c
}

func (c *controller) cleanup() {
	c.mu.Lock()
	c.stop = true
	c.win = nil
	c.mu.Unlock()
}

func (c *controller) window() *mygo.Window {
	c.mu.Lock()
	w := c.win
	c.mu.Unlock()
	return w
}

func (c *controller) invalidate() {
	mygoui.Invalidate(c.window())
}

func (c *controller) service() *jsoncompare.Service {
	if c.deps.Compare != nil {
		return c.deps.Compare
	}
	return jsoncompare.NewService()
}

func (c *controller) refresh() {
	c.mu.Lock()
	hasBoth := strings.TrimSpace(c.leftText) != "" && strings.TrimSpace(c.rightText) != ""
	c.mu.Unlock()
	if hasBoth {
		c.compare(false)
	} else {
		c.invalidate()
	}
}

func (c *controller) compare(notify bool) {
	c.mu.Lock()
	left := c.leftText
	right := c.rightText
	sortKeys := c.sortKeys
	ignoreArr := c.ignoreArrayOrder
	c.mu.Unlock()

	reqLeft, reqRight := left, right
	if ignoreArr {
		if normalized, ok := normalizeArraysInJSON(left); ok {
			reqLeft = normalized
		}
		if normalized, ok := normalizeArraysInJSON(right); ok {
			reqRight = normalized
		}
	}

	res := c.service().Compare(jsoncompare.CompareRequest{
		LeftText:  reqLeft,
		RightText: reqRight,
		SortKeys:  sortKeys,
	})

	win := c.window()
	if !res.OK {
		errMsg := strings.TrimSpace(res.Error)
		if errMsg == "" {
			errMsg = res.Summary
		}
		c.mu.Lock()
		c.lastResult = res
		c.hasResult = true
		c.statusBadge = "解析失败"
		c.statusTone = display.TagError
		c.countsBadge = "+0 / -0 / ~0"
		c.diffRows = nil
		c.lineDiffRows = nil
		c.emptyMsg = "JSON 解析失败，请修正输入后重试"
		c.footerInfo = "请检查 JSON 语法（引号、逗号、括号匹配）"
		c.mu.Unlock()
		if notify && errMsg != "" {
			c.toasts.Error(win, errMsg)
		}
		c.invalidate()
		return
	}

	rows := buildDiffRows(res.Differences)
	lineRows := parseUnifiedDiff(res.UnifiedDiff)

	c.mu.Lock()
	c.lastResult = res
	c.hasResult = true
	c.diffRows = rows
	c.lineDiffRows = lineRows
	c.countsBadge = fmt.Sprintf("+%d / -%d / ~%d", res.Added, res.Removed, res.Changed)
	if len(rows) == 0 {
		c.statusBadge = "语义一致"
		c.statusTone = display.TagSuccess
		c.emptyMsg = "两个 JSON 语义完全一致，无差异"
		c.footerInfo = "两个 JSON 语义完全一致 · 对象字段顺序不影响对比"
	} else {
		c.statusBadge = fmt.Sprintf("%d 处差异", len(rows))
		c.statusTone = display.TagWarning
		c.emptyMsg = ""
		note := ""
		if res.PerformanceNote != "" {
			note = " · " + res.PerformanceNote
		}
		c.footerInfo = fmt.Sprintf("共 %d 处差异（新增 %d · 删除 %d · 变更/类型 %d）· 点击差异行复制%s", len(rows), res.Added, res.Removed, res.Changed, note)
	}
	c.mu.Unlock()

	if notify {
		if len(rows) == 0 {
			c.toasts.Success(win, res.Summary)
		} else {
			msg := res.Summary
			if res.PerformanceNote != "" {
				msg += " · " + res.PerformanceNote
			}
			c.toasts.Warning(win, msg)
		}
	}
	c.invalidate()
}

func (c *controller) formatSide(isLeft bool) {
	c.mu.Lock()
	sortKeys := c.sortKeys
	text := c.rightText
	label := "右侧 JSON"
	if isLeft {
		text = c.leftText
		label = "左侧 JSON"
	}
	c.mu.Unlock()

	res := c.service().Format(jsoncompare.FormatRequest{
		Text:     text,
		SortKeys: sortKeys,
		Label:    label,
	})
	win := c.window()
	if !res.OK {
		c.toasts.Error(win, res.Error)
		c.invalidate()
		return
	}
	c.mu.Lock()
	if isLeft {
		c.leftText = res.Text
	} else {
		c.rightText = res.Text
	}
	c.mu.Unlock()
	c.toasts.Success(win, "已格式化"+label)
	c.invalidate()
}

func (c *controller) formatBoth() {
	c.mu.Lock()
	left := c.leftText
	right := c.rightText
	sortKeys := c.sortKeys
	c.mu.Unlock()

	svc := c.service()
	win := c.window()

	leftRes := svc.Format(jsoncompare.FormatRequest{Text: left, SortKeys: sortKeys, Label: "左侧 JSON"})
	if !leftRes.OK {
		c.toasts.Error(win, leftRes.Error)
		c.invalidate()
		return
	}
	rightRes := svc.Format(jsoncompare.FormatRequest{Text: right, SortKeys: sortKeys, Label: "右侧 JSON"})
	if !rightRes.OK {
		c.mu.Lock()
		c.leftText = leftRes.Text
		c.mu.Unlock()
		c.toasts.Error(win, rightRes.Error)
		c.invalidate()
		return
	}

	c.mu.Lock()
	c.leftText = leftRes.Text
	c.rightText = rightRes.Text
	c.mu.Unlock()
	c.toasts.Success(win, "已格式化两侧 JSON")
	c.compare(false)
}

func (c *controller) swapSides() {
	c.mu.Lock()
	c.leftText, c.rightText = c.rightText, c.leftText
	hasBoth := strings.TrimSpace(c.leftText) != "" && strings.TrimSpace(c.rightText) != ""
	c.mu.Unlock()

	c.toasts.Info(c.window(), "已交换左右两侧 JSON")
	if hasBoth {
		c.compare(false)
		return
	}
	c.invalidate()
}

func (c *controller) loadSample() {
	c.mu.Lock()
	c.leftText = defaultSampleLeft
	c.rightText = defaultSampleRight
	c.mu.Unlock()
	c.toasts.Info(c.window(), "已载入示例 JSON")
	c.compare(false)
}

func (c *controller) clearAll() {
	c.mu.Lock()
	c.leftText = ""
	c.rightText = ""
	c.lastResult = jsoncompare.CompareResult{}
	c.hasResult = false
	c.statusBadge = "待对比"
	c.statusTone = ""
	c.countsBadge = "+0 / -0 / ~0"
	c.diffRows = nil
	c.lineDiffRows = nil
	c.emptyMsg = "已清空，请输入两侧 JSON 后点击「对比」"
	c.footerInfo = "对象字段顺序不影响语义对比"
	c.mu.Unlock()

	c.toasts.Info(c.window(), "已清空输入与对比结果")
	c.invalidate()
}

func (c *controller) copySummary() {
	c.mu.Lock()
	has := c.hasResult
	res := c.lastResult
	c.mu.Unlock()

	if !has {
		c.compare(false)
		c.mu.Lock()
		res = c.lastResult
		c.mu.Unlock()
	}

	text := strings.TrimSpace(res.Report)
	if text == "" {
		text = strings.TrimSpace(res.Summary)
	}
	c.copyToClipboard(text, "差异摘要")
}

func (c *controller) copyUnifiedDiff() {
	c.mu.Lock()
	text := strings.TrimSpace(c.lastResult.UnifiedDiff)
	c.mu.Unlock()
	c.copyToClipboard(text, "规范化行差异")
}

func (c *controller) copyRow(row diffRow) {
	var line string
	switch row.Kind {
	case "added":
		line = fmt.Sprintf("+ %s: %s", row.Path, row.RightValue)
	case "removed":
		line = fmt.Sprintf("- %s: %s", row.Path, row.LeftValue)
	default:
		line = fmt.Sprintf("~ %s (%s): %s -> %s", row.Path, kindLabel(row.Kind), row.LeftValue, row.RightValue)
	}
	c.copyToClipboard(line, "差异 "+row.Path)
}

func (c *controller) copyToClipboard(text, label string) {
	win := c.window()
	if strings.TrimSpace(text) == "" {
		c.toasts.Warning(win, "当前无可复制的"+label)
		return
	}
	if c.deps.CopyText == nil {
		c.toasts.Error(win, "当前环境未接入剪贴板复制能力")
		return
	}
	if c.deps.CopyText(text) {
		c.toasts.Success(win, "已复制"+label+"到剪贴板")
	} else {
		c.toasts.Error(win, "复制"+label+"失败")
	}
}

func (c *controller) render(ctx *ui.Context) {
	mygoui.ApplyPreset(ctx, mygoui.PresetSlate)
	tk := mygoui.Tokens(ctx)

	c.mu.Lock()
	statusBadge := c.statusBadge
	statusTone := c.statusTone
	countsBadge := c.countsBadge
	diffRows := c.diffRows
	lineRows := c.lineDiffRows
	emptyMsg := c.emptyMsg
	footerInfo := c.footerInfo
	res := c.lastResult
	hasResult := c.hasResult
	c.mu.Unlock()

	ui.Column(ctx).Fill().Background(tk.BgLayout).Children(func() {
		mygoui.PageHeader(ctx, "JSON 对比与格式化", "语义级 JSON 结构比对、格式化与规范化行差异视图", func() {
			display.Tag(ctx, statusBadge, display.TagProps{
				Color: statusTone,
				Size:  theme.Middle,
			})
			display.Tag(ctx, countsBadge, display.TagProps{
				Variant: display.TagOutlined,
				Size:    theme.Middle,
			})
		})
		mygoui.DividerH(ctx)

		ui.Column(ctx).Padding(14, 18).Gap(10).Grow(1).MinHeight(0).Children(func() {
			c.renderToolbar(ctx, tk)
			c.renderStatsRow(ctx, res, hasResult, statusBadge)
			c.renderEditorsRow(ctx, tk)
			c.renderDiffCard(ctx, tk, diffRows, lineRows, emptyMsg)
		})

		mygoui.DividerH(ctx)
		ui.Row(ctx).Padding(8, 18).Gap(10).AlignItems(ui.Center).Background(tk.BgContainer).Shrink(0).Children(func() {
			ui.Text(ctx, mygoui.SingleLineText(footerInfo)).FontSize(11.5).TextColor(tk.TextSecondary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Text(ctx, "JSON 语义对比").FontSize(11.5).TextColor(tk.TextTertiary).Shrink(0).SingleLine()
		})

		c.toasts.FlushAndRender(ctx)
	})
}

func (c *controller) renderToolbar(ctx *ui.Context, tk *theme.Tokens) {
	bar := ui.Row(ctx).
		Padding(10, 14).
		Gap(8).
		AlignItems(ui.Center).
		Wrap().
		Radius(10).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary)
	if !tk.Dark {
		bar.Shadow(0, 1, 3, 0, ui.RGBA(15, 23, 42, 0.035))
	}
	bar.
		AlignSelf(ui.Stretch).
		Shrink(0).
		Children(func() {
			if action.Button(ctx, "对比", action.ButtonProps{Variant: action.Primary, Size: theme.Small}).Clicked() {
				c.compare(true)
			}
			if action.Button(ctx, "格式化两侧", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Clicked() {
				c.formatBoth()
			}
			if action.Button(ctx, "交换", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Clicked() {
				c.swapSides()
			}
			if action.Button(ctx, "示例", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Clicked() {
				c.loadSample()
			}
			if action.Button(ctx, "清空", action.ButtonProps{Variant: action.Default, Size: theme.Small}).TextColor(tk.Error).Clicked() {
				c.clearAll()
			}
			if action.Button(ctx, "复制差异摘要", action.ButtonProps{Variant: action.Filled, Size: theme.Small}).Clicked() {
				c.copySummary()
			}

			ui.Box(ctx).Width(1).Height(18).Background(tk.BorderSecondary).Margin(0, 4).Shrink(0)

			if choice.Checkbox(ctx, &c.sortKeys, "格式化时排序键", choice.CheckboxProps{Size: 15}).Changed() {
				c.refresh()
			}
			if choice.Checkbox(ctx, &c.ignoreArrayOrder, "忽略数组顺序", choice.CheckboxProps{Size: 15}).Changed() {
				c.refresh()
			}
		})
}

func (c *controller) renderStatsRow(ctx *ui.Context, res jsoncompare.CompareResult, hasResult bool, statusBadge string) {
	totalVal := statusBadge
	addedVal := "+0"
	removedVal := "-0"
	changedVal := "~0"
	if hasResult && res.OK {
		totalVal = fmt.Sprintf("%d 处", len(res.Differences))
		if len(res.Differences) == 0 {
			totalVal = "无差异"
		}
		addedVal = fmt.Sprintf("+%d", res.Added)
		removedVal = fmt.Sprintf("-%d", res.Removed)
		changedVal = fmt.Sprintf("~%d", res.Changed)
	}
	ui.Row(ctx).Gap(10).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
		mygoui.StatCard(ctx, "对比结果", totalVal)
		mygoui.StatCard(ctx, "新增字段", addedVal)
		mygoui.StatCard(ctx, "删除字段", removedVal)
		mygoui.StatCard(ctx, "变更 / 类型", changedVal)
	})
}

func (c *controller) renderEditorsRow(ctx *ui.Context, tk *theme.Tokens) {
	ui.Row(ctx).Gap(12).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
		c.renderEditorPane(ctx, tk, true, "左侧 JSON", "输入或粘贴左侧 JSON...", &c.leftText)
		c.renderEditorPane(ctx, tk, false, "右侧 JSON", "输入或粘贴右侧 JSON...", &c.rightText)
	})
}

func (c *controller) renderEditorPane(ctx *ui.Context, tk *theme.Tokens, isLeft bool, title, placeholder string, value *string) {
	accent := tk.Primary
	if !isLeft {
		accent = tk.Info
	}
	ui.Column(ctx).
		Grow(1).
		Basis(0).
		MinWidth(0).
		Radius(tk.BorderRadiusLG).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		Clip().
		Children(func() {
			ui.Row(ctx).
				Padding(7, 12).
				Gap(8).
				AlignItems(ui.Center).
				Background(tk.BgContainerSecondary).
				AlignSelf(ui.Stretch).
				Shrink(0).
				Children(func() {
					ui.Icon(ctx, lucide.Braces()).FontSize(14).TextColor(accent).Shrink(0)
					ui.Text(ctx, title).FontSize(12.5).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
					if action.Button(ctx, "格式化", action.ButtonProps{Variant: action.Text, Size: theme.Small}).Clicked() {
						c.formatSide(isLeft)
					}
				})
			mygoui.DividerH(ctx)
			field.TextArea(ctx, value, field.TextAreaProps{
				Variant:     field.InputBorderless,
				Placeholder: placeholder,
				MinRows:     7,
				MaxRows:     9,
			}).Label(title).Font("monospace").FontSize(12.5).AlignSelf(ui.Stretch)
		})
}

func (c *controller) renderDiffCard(ctx *ui.Context, tk *theme.Tokens, diffRows []diffRow, lineRows []unifiedDiffLine, emptyMsg string) {
	ui.Column(ctx).
		Grow(1).
		MinHeight(170).
		Radius(tk.BorderRadiusLG).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Clip().
		Children(func() {
			ui.Row(ctx).
				Padding(8, 12).
				Gap(10).
				AlignItems(ui.Center).
				Background(tk.BgContainerSecondary).
				AlignSelf(ui.Stretch).
				Shrink(0).
				Children(func() {
					nav.Tabs(ctx, &c.activeTab, nav.TabsProps{
						Variant: nav.TabsRounded,
						Size:    theme.Small,
						Items: []nav.TabItem{
							{Label: fmt.Sprintf("语义差异 (%d)", len(diffRows))},
							{Label: "规范化行差异"},
						},
					}, nil)
					ui.Box(ctx).Grow(1)
					if c.activeTab == 1 {
						if action.Button(ctx, "复制行差异", action.ButtonProps{Variant: action.Text, Size: theme.Small}).Clicked() {
							c.copyUnifiedDiff()
						}
					}
				})
			mygoui.DividerH(ctx)

			if c.activeTab == 0 {
				c.renderSemanticDiffPanel(ctx, tk, diffRows, emptyMsg)
			} else {
				c.renderLineDiffPanel(ctx, tk, lineRows, emptyMsg)
			}
		})
}

func (c *controller) renderSemanticDiffPanel(ctx *ui.Context, tk *theme.Tokens, rows []diffRow, emptyMsg string) {
	ui.Row(ctx).
		Padding(7, 12).
		Gap(10).
		AlignItems(ui.Center).
		Background(tk.FillQuaternary).
		AlignSelf(ui.Stretch).
		Shrink(0).
		Children(func() {
			ui.Text(ctx, "类型").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Width(64).Shrink(0).SingleLine()
			ui.Text(ctx, "JSON 路径").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Width(200).Shrink(0).SingleLine()
			ui.Text(ctx, "左侧值").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Grow(1).Basis(0).MinWidth(0).SingleLine()
			ui.Text(ctx, "右侧值").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Grow(1).Basis(0).MinWidth(0).SingleLine()
		})
	mygoui.DividerH(ctx)

	if len(rows) == 0 {
		ui.Column(ctx).Grow(1).Center().Children(func() {
			display.Empty(ctx, display.EmptyProps{
				Icon:  lucide.Check(),
				Title: emptyMsg,
			})
		})
		return
	}

	layout.ScrollArea(ctx, layout.ScrollAreaProps{}, func() {
		ui.Column(ctx).Padding(4, 6).Gap(2).AlignSelf(ui.Stretch).Children(func() {
			for _, r := range rows {
				row := r
				btn := ui.ButtonBase(ctx.Key(row.Key)).
					Padding(6, 8).
					Gap(10).
					AlignItems(ui.Center).
					AlignSelf(ui.Stretch).
					Radius(tk.BorderRadiusSM).
					Cursor(ui.CursorPointer)
				if btn.Hovered() {
					btn.Background(tk.FillQuaternary)
				}
				if btn.Clicked() {
					c.copyRow(row)
				}
				btn.Children(func() {
					ui.Box(ctx).Width(64).Shrink(0).Children(func() {
						display.Tag(ctx, kindLabel(row.Kind), display.TagProps{
							Color: kindTagColor(row.Kind),
							Size:  theme.Small,
						})
					})
					ui.Text(ctx, mygoui.SingleLineText(row.Path)).
						Font("monospace").
						FontSize(12).
						FontWeight(600).
						TextColor(tk.Text).
						Width(200).
						Shrink(0).
						SingleLine().
						Ellipsis("…")
					ui.RichText(ctx, mygoui.JSONSpans(tk, mygoui.SingleLineText(row.LeftValue))...).
						Font("monospace").
						FontSize(12).
						Grow(1).
						Basis(0).
						MinWidth(0).
						SingleLine().
						Ellipsis("…")
					ui.RichText(ctx, mygoui.JSONSpans(tk, mygoui.SingleLineText(row.RightValue))...).
						Font("monospace").
						FontSize(12).
						Grow(1).
						Basis(0).
						MinWidth(0).
						SingleLine().
						Ellipsis("…")
				})
			}
		})
	}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)
}

func (c *controller) renderLineDiffPanel(ctx *ui.Context, tk *theme.Tokens, lines []unifiedDiffLine, emptyMsg string) {
	if len(lines) == 0 {
		msg := emptyMsg
		if msg == "" {
			msg = "暂无规范化行差异"
		}
		ui.Column(ctx).Grow(1).Center().Children(func() {
			display.Empty(ctx, display.EmptyProps{
				Icon:  lucide.Check(),
				Title: msg,
			})
		})
		return
	}

	layout.ScrollArea(ctx, layout.ScrollAreaProps{}, func() {
		ui.Column(ctx).Padding(6, 8).Gap(2).AlignSelf(ui.Stretch).Children(func() {
			for i, ln := range lines {
				row := ui.Row(ctx.Key(i)).
					Padding(3, 8).
					Gap(8).
					AlignItems(ui.Center).
					AlignSelf(ui.Stretch).
					Radius(tk.BorderRadiusXS)
				var marker string
				var tagColor display.TagColor
				textColor := tk.Text
				switch ln.Kind {
				case "added":
					row.Background(tk.SuccessFillQuaternary)
					marker = "+"
					tagColor = display.TagSuccess
					textColor = tk.SuccessText
				case "removed":
					row.Background(tk.ErrorFillQuaternary)
					marker = "-"
					tagColor = display.TagError
					textColor = tk.ErrorText
				case "meta":
					row.Background(tk.FillQuaternary)
					marker = "@@"
					tagColor = display.TagInfo
					textColor = tk.InfoText
				case "info":
					row.Background(tk.FillQuaternary)
					marker = "提示"
					tagColor = display.TagWarning
					textColor = tk.TextSecondary
				default:
					marker = "·"
					textColor = tk.TextSecondary
				}
				row.Children(func() {
					ui.Text(ctx, strconv.Itoa(ln.LineNo)).
						Font("monospace").
						FontSize(11).
						TextColor(tk.TextTertiary).
						Width(34).
						TextAlign(ui.End).
						Shrink(0).
						SingleLine()
					ui.Box(ctx).Width(42).Shrink(0).Children(func() {
						display.Tag(ctx, marker, display.TagProps{
							Color: tagColor,
							Size:  theme.Small,
						})
					})
					ui.Text(ctx, mygoui.SingleLineText(ln.Text)).
						Font("monospace").
						FontSize(12).
						TextColor(textColor).
						Grow(1).
						MinWidth(0).
						SingleLine().
						Ellipsis("…")
				})
			}
		})
	}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)
}

func buildDiffRows(diffs []jsoncompare.Difference) []diffRow {
	if len(diffs) == 0 {
		return nil
	}
	rows := make([]diffRow, 0, len(diffs))
	for i, d := range diffs {
		kind := classifyKind(d)
		leftText := "-"
		rightText := "-"
		switch d.Kind {
		case "added":
			rightText = formatCompactValue(d.Right)
		case "removed":
			leftText = formatCompactValue(d.Left)
		default:
			leftText = formatCompactValue(d.Left)
			rightText = formatCompactValue(d.Right)
		}
		rows = append(rows, diffRow{
			Key:        fmt.Sprintf("%d:%s:%s", i, kind, d.Path),
			Path:       d.Path,
			Kind:       kind,
			LeftValue:  leftText,
			RightValue: rightText,
		})
	}
	return rows
}

func parseUnifiedDiff(unified string) []unifiedDiffLine {
	trimmed := strings.TrimSpace(unified)
	if trimmed == "" {
		return nil
	}
	rawLines := strings.Split(strings.ReplaceAll(unified, "\r\n", "\n"), "\n")
	out := make([]unifiedDiffLine, 0, len(rawLines))
	for i, raw := range rawLines {
		if i == len(rawLines)-1 && raw == "" {
			continue
		}
		kind := "context"
		text := raw
		switch {
		case strings.HasPrefix(raw, "--- ") || strings.HasPrefix(raw, "+++ ") || strings.HasPrefix(raw, "@@"):
			kind = "meta"
		case strings.HasPrefix(raw, "+"):
			kind = "added"
			text = strings.TrimPrefix(raw, "+")
		case strings.HasPrefix(raw, "-"):
			kind = "removed"
			text = strings.TrimPrefix(raw, "-")
		case strings.HasPrefix(raw, " "):
			kind = "context"
			text = strings.TrimPrefix(raw, " ")
		default:
			kind = "info"
		}
		out = append(out, unifiedDiffLine{
			Kind:   kind,
			LineNo: i + 1,
			Text:   text,
		})
	}
	return out
}

func normalizeArraysInJSON(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw, false
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return raw, false
	}
	// Reject trailing tokens so jsoncompare reports the real parse error.
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return raw, false
	}
	normalized := canonicalizeArrays(val)
	out, err := json.Marshal(normalized)
	if err != nil {
		return raw, false
	}
	return string(out), true
}

func canonicalizeArrays(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, item := range typed {
			out[k] = canonicalizeArrays(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		keys := make([]string, len(typed))
		for i, item := range typed {
			c := canonicalizeArrays(item)
			out[i] = c
			if raw, err := json.Marshal(c); err == nil {
				keys[i] = string(raw)
			} else {
				keys[i] = fmt.Sprint(c)
			}
		}
		idx := make([]int, len(out))
		for i := range idx {
			idx[i] = i
		}
		sort.SliceStable(idx, func(i, j int) bool {
			return keys[idx[i]] < keys[idx[j]]
		})
		sorted := make([]any, len(out))
		for i, pos := range idx {
			sorted[i] = out[pos]
		}
		return sorted
	default:
		return v
	}
}

func classifyKind(d jsoncompare.Difference) string {
	switch d.Kind {
	case "added":
		return "added"
	case "removed":
		return "removed"
	default:
		if valueTypeName(d.Left) != valueTypeName(d.Right) {
			return "type"
		}
		return "changed"
	}
}

func valueTypeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case string:
		return "string"
	case json.Number, float64, int, int64:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", v)
	}
}

func formatCompactValue(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	text := string(raw)
	const limit = 140
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit-3]) + "..."
	}
	return text
}

func kindLabel(kind string) string {
	switch kind {
	case "added":
		return "新增"
	case "removed":
		return "删除"
	case "type":
		return "类型"
	default:
		return "变更"
	}
}

func kindTagColor(kind string) display.TagColor {
	switch kind {
	case "added":
		return display.TagSuccess
	case "removed":
		return display.TagError
	case "type":
		return display.TagWarning
	default:
		return display.TagInfo
	}
}

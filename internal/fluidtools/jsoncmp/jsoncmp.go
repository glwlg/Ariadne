package jsoncmp

import (
	"encoding/json"
	"fmt"
	"image/color"
	"strings"
	"sync"
	"time"

	"fancun/internal/fluiduiapp"
	"fancun/internal/jsoncompare"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	fluidwin "github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

const (
	leftInputID  = "jsoncmp-left-input"
	rightInputID = "jsoncmp-right-input"
	bannerTextID = "jsoncmp-banner-text"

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

type controller struct {
	deps Deps

	mu         sync.Mutex
	view       *fluidwin.View
	lastResult jsoncompare.CompareResult
	hasResult  bool

	leftProp       *fluidui.Property[string]
	rightProp      *fluidui.Property[string]
	sortKeysProp   *fluidui.Property[bool]
	statusBadge    *fluidui.Property[string]
	countsBadge    *fluidui.Property[string]
	bannerTextProp *fluidui.Property[string]
	bannerVisProp  *fluidui.Property[bool]
	bannerColor    *fluidui.Property[color.NRGBA]
	bannerTimer    *time.Timer
	diffsProp      *fluidui.Property[[]diffRow]
	showEmptyProp  *fluidui.Property[bool]
	emptyMsgProp   *fluidui.Property[string]
	footerInfoProp *fluidui.Property[string]
}

// NewContent builds the FluidUI JSON compare & formatter view and returns a refresh callback.
func NewContent(deps Deps) (application.Content, func()) {
	ctrl := newController(deps)
	content := fluidwin.Content(
		ctrl.buildTree,
		fluidwin.WithView(func(v *fluidwin.View) {
			v.ShowTheme(fluiduiapp.LightTheme())
			ctrl.attach(v)
		}),
	)
	return content, ctrl.refresh
}

func newController(deps Deps) *controller {
	return &controller{
		deps:           deps,
		leftProp:       fluidui.NewProperty(defaultSampleLeft),
		rightProp:      fluidui.NewProperty(defaultSampleRight),
		sortKeysProp:   fluidui.NewProperty(true),
		statusBadge:    fluidui.NewProperty("待对比"),
		countsBadge:    fluidui.NewProperty("+0 / -0 / ~0"),
		bannerTextProp: fluidui.NewProperty("输入或粘贴两侧 JSON，点击「对比」查看结构差异。"),
		bannerVisProp:  fluidui.NewProperty(true),
		bannerColor:    fluidui.NewProperty(fluiduiapp.ColorPrimaryInk),
		diffsProp:      fluidui.NewProperty([]diffRow(nil)),
		showEmptyProp:  fluidui.NewProperty(true),
		emptyMsgProp:   fluidui.NewProperty("点击「对比」开始语义差异分析"),
		footerInfoProp: fluidui.NewProperty("对象字段顺序不影响语义对比 · 点击差异行可复制单条记录"),
	}
}

func (c *controller) attach(v *fluidwin.View) {
	c.mu.Lock()
	c.view = v
	c.mu.Unlock()

	fluiduiapp.BindAccentColor(v.UI, bannerTextID, c.bannerColor)
	prevClose := v.Close
	v.Close = func() {
		c.mu.Lock()
		if c.bannerTimer != nil {
			c.bannerTimer.Stop()
			c.bannerTimer = nil
		}
		c.view = nil
		c.mu.Unlock()
		if prevClose != nil {
			prevClose()
		}
	}
	c.compare()
}

func (c *controller) refresh() {
	if strings.TrimSpace(c.leftProp.Get()) != "" && strings.TrimSpace(c.rightProp.Get()) != "" {
		c.compare()
	} else {
		c.invalidate()
	}
}

func (c *controller) service() *jsoncompare.Service {
	if c.deps.Compare != nil {
		return c.deps.Compare
	}
	return jsoncompare.NewService()
}

func (c *controller) compare() {
	svc := c.service()
	req := jsoncompare.CompareRequest{
		LeftText:  c.leftProp.Get(),
		RightText: c.rightProp.Get(),
		SortKeys:  c.sortKeysProp.Get(),
	}
	res := svc.Compare(req)

	c.mu.Lock()
	c.lastResult = res
	c.hasResult = true
	c.mu.Unlock()

	if !res.OK {
		c.statusBadge.Set("解析失败")
		c.countsBadge.Set("+0 / -0 / ~0")
		c.diffsProp.Set(nil)
		c.emptyMsgProp.Set("JSON 解析失败，请修正输入后重试")
		c.showEmptyProp.Set(true)
		errMsg := res.Error
		if errMsg == "" {
			errMsg = res.Summary
		}
		c.showBanner(errMsg, fluiduiapp.ColorDanger)
		c.footerInfoProp.Set("请检查 JSON 语法（引号、逗号、括号匹配）")
		c.invalidate()
		return
	}

	rows := buildDiffRows(res.Differences)
	c.diffsProp.Set(rows)
	c.countsBadge.Set(fmt.Sprintf("+%d / -%d / ~%d", res.Added, res.Removed, res.Changed))

	if len(rows) == 0 {
		c.statusBadge.Set("语义一致")
		c.emptyMsgProp.Set("两个 JSON 语义完全一致，无差异")
		c.showEmptyProp.Set(true)
		c.showBanner(res.Summary, fluiduiapp.ColorPrimaryInk)
	} else {
		c.statusBadge.Set(fmt.Sprintf("%d 处差异", len(rows)))
		c.showEmptyProp.Set(false)
		msg := res.Summary
		if res.PerformanceNote != "" {
			msg += " · " + res.PerformanceNote
		}
		c.showBanner(msg, fluiduiapp.ColorWarning)
	}

	c.footerInfoProp.Set(fmt.Sprintf("共 %d 处差异（新增 %d · 删除 %d · 变更/类型 %d）· 点击行复制", len(rows), res.Added, res.Removed, res.Changed))
	c.invalidate()
}

func (c *controller) formatSide(isLeft bool) {
	label := "右侧 JSON"
	prop := c.rightProp
	if isLeft {
		label = "左侧 JSON"
		prop = c.leftProp
	}
	res := c.service().Format(jsoncompare.FormatRequest{
		Text:     prop.Get(),
		SortKeys: c.sortKeysProp.Get(),
		Label:    label,
	})
	if !res.OK {
		c.showBanner(res.Error, fluiduiapp.ColorDanger)
		c.invalidate()
		return
	}
	prop.Set(res.Text)
	c.showBanner("已格式化"+label, fluiduiapp.ColorPrimaryInk)
	c.invalidate()
}

func (c *controller) swapSides() {
	left := c.leftProp.Get()
	right := c.rightProp.Get()
	c.leftProp.Set(right)
	c.rightProp.Set(left)
	c.showBanner("已交换左右两侧 JSON", fluiduiapp.ColorPrimaryInk)
	if strings.TrimSpace(left) != "" && strings.TrimSpace(right) != "" {
		c.compare()
		return
	}
	c.invalidate()
}

func (c *controller) clearAll() {
	c.leftProp.Set("")
	c.rightProp.Set("")
	c.mu.Lock()
	c.lastResult = jsoncompare.CompareResult{}
	c.hasResult = false
	c.mu.Unlock()

	c.statusBadge.Set("待对比")
	c.countsBadge.Set("+0 / -0 / ~0")
	c.diffsProp.Set(nil)
	c.emptyMsgProp.Set("已清空，请输入两侧 JSON 后点击「对比」")
	c.showEmptyProp.Set(true)
	c.showBanner("已清空输入与对比结果", fluiduiapp.ColorPrimaryInk)
	c.footerInfoProp.Set("对象字段顺序不影响语义对比")
	c.invalidate()
}

func (c *controller) copySummary() {
	c.mu.Lock()
	has := c.hasResult
	res := c.lastResult
	c.mu.Unlock()

	if !has {
		c.compare()
		c.mu.Lock()
		res = c.lastResult
		c.mu.Unlock()
	}

	text := strings.TrimSpace(res.Report)
	if text == "" {
		text = strings.TrimSpace(res.Summary)
	}
	if text == "" {
		c.showBanner("当前无可复制的差异摘要", fluiduiapp.ColorWarning)
		c.invalidate()
		return
	}
	if c.deps.CopyText == nil {
		c.showBanner("当前环境未接入剪贴板复制能力", fluiduiapp.ColorDanger)
		c.invalidate()
		return
	}
	if c.deps.CopyText(text) {
		c.showBanner("已复制差异摘要到剪贴板", fluiduiapp.ColorPrimaryInk)
	} else {
		c.showBanner("复制差异摘要失败", fluiduiapp.ColorDanger)
	}
	c.invalidate()
}

func (c *controller) copyRow(row diffRow) {
	if c.deps.CopyText == nil {
		return
	}
	var line string
	switch row.Kind {
	case "added":
		line = fmt.Sprintf("+ %s: %s", row.Path, row.RightValue)
	case "removed":
		line = fmt.Sprintf("- %s: %s", row.Path, row.LeftValue)
	default:
		line = fmt.Sprintf("~ %s (%s): %s -> %s", row.Path, kindLabel(row.Kind), row.LeftValue, row.RightValue)
	}
	if c.deps.CopyText(line) {
		c.showBanner("已复制差异："+row.Path, fluiduiapp.ColorPrimaryInk)
		c.invalidate()
	}
}

func (c *controller) showBanner(msg string, col color.NRGBA) {
	msg = strings.TrimSpace(msg)
	c.bannerTextProp.Set(msg)
	c.bannerColor.Set(col)
	visible := msg != ""
	c.bannerVisProp.Set(visible)
	c.invalidate()

	c.mu.Lock()
	if c.bannerTimer != nil {
		c.bannerTimer.Stop()
		c.bannerTimer = nil
	}
	if visible {
		wait := 3500 * time.Millisecond
		if col == fluiduiapp.ColorDanger {
			wait = 5 * time.Second
		}
		c.bannerTimer = time.AfterFunc(wait, func() {
			c.bannerVisProp.Set(false)
			c.invalidate()
		})
	}
	c.mu.Unlock()
}

func (c *controller) invalidate() {
	c.mu.Lock()
	v := c.view
	c.mu.Unlock()
	if v != nil {
		v.Invalidate()
	}
}

func (c *controller) buildTree() fluidui.Element {
	header := fluiduiapp.PageHeader(
		"JSON 对比与格式化",
		"语义级 JSON 结构比对、格式化与差异明细视图",
		fluidui.NewBadge("待对比", fluidui.Secondary).BindText(c.statusBadge),
		fluidui.NewBadge("+0 / -0 / ~0", fluidui.Outline).BindText(c.countsBadge),
	)

	toolbar := fluidui.FlexRow(
		fluidui.Button("对比").Variant(fluidui.Default).Small().OnClick(c.compare),
		fluidui.Button("格式化左侧").Variant(fluidui.Outline).Small().OnClick(func() { c.formatSide(true) }),
		fluidui.Button("格式化右侧").Variant(fluidui.Outline).Small().OnClick(func() { c.formatSide(false) }),
		fluidui.Button("交换").Variant(fluidui.Outline).Small().OnClick(c.swapSides),
		fluidui.Button("清空").Variant(fluidui.Destructive).Small().OnClick(c.clearAll),
		fluidui.Button("复制差异摘要").Variant(fluidui.Secondary).Small().OnClick(c.copySummary),
		fluidui.FlexRow(
			fluidui.Checkbox().BindChecked(c.sortKeysProp),
			fluidui.Text("格式化时排序键").FontSize(12).Muted().NoShrink(),
		).Gap(6).Align(fluidui.AlignCenter).NoShrink(),
	).
		Padding(10, 14).
		Gap(8).
		Align(fluidui.AlignCenter).
		Wrap().
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	leftEditor := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Braces, fluidui.IconOptions{Color: fluiduiapp.ColorPrimary, StrokeWidth: 1.9}).
				Width(fluidui.Px(14)).Height(fluidui.Px(14)).NoShrink(),
			fluidui.Text("左侧 JSON").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
		).Padding(7, 12).Gap(6).Align(fluidui.AlignCenter).Background(fluidui.Solid(fluiduiapp.ColorSubtleBg)).NoShrink(),
		fluiduiapp.DividerH(),
		fluidui.Textarea().
			ID(leftInputID).
			Placeholder("输入或粘贴左侧 JSON...").
			BindValue(c.leftProp).
			FontSize(12.5).
			WithFontFamily(fluidui.MonospaceFont).
			Grow(1),
	).
		Grow(1).
		MinWidth(fluidui.Px(0)).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		ClipContent(true)

	rightEditor := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Braces, fluidui.IconOptions{Color: fluiduiapp.ColorInfo, StrokeWidth: 1.9}).
				Width(fluidui.Px(14)).Height(fluidui.Px(14)).NoShrink(),
			fluidui.Text("右侧 JSON").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
		).Padding(7, 12).Gap(6).Align(fluidui.AlignCenter).Background(fluidui.Solid(fluiduiapp.ColorSubtleBg)).NoShrink(),
		fluiduiapp.DividerH(),
		fluidui.Textarea().
			ID(rightInputID).
			Placeholder("输入或粘贴右侧 JSON...").
			BindValue(c.rightProp).
			FontSize(12.5).
			WithFontFamily(fluidui.MonospaceFont).
			Grow(1),
	).
		Grow(1).
		MinWidth(fluidui.Px(0)).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		ClipContent(true)

	editorsRow := fluidui.FlexRow(leftEditor, rightEditor).
		Gap(12).
		Height(fluidui.Px(260)).
		NoShrink()

	diffHead := fluidui.FlexRow(
		fluidui.Text("类型").FontSize(11.5).Weight(600).Muted().Width(fluidui.Px(68)).NoShrink(),
		fluidui.Text("JSON 路径").FontSize(11.5).Weight(600).Muted().Width(fluidui.Px(200)).NoShrink(),
		fluidui.Text("左侧值").FontSize(11.5).Weight(600).Muted().Grow(1).MinWidth(fluidui.Px(0)),
		fluidui.Text("右侧值").FontSize(11.5).Weight(600).Muted().Grow(1).MinWidth(fluidui.Px(0)),
	).
		Padding(8, 12).
		Gap(10).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSubtleBg)).
		NoShrink()

	diffList := fluidui.List(c.diffsProp, renderDiffRow).
		Key(func(r diffRow) string { return r.Key }).
		OnRow(func(r diffRow) error {
			c.copyRow(r)
			return nil
		}).
		Grow(1)

	diffEmpty := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Check, fluidui.IconOptions{Color: fluiduiapp.ColorPrimary}).Width(fluidui.Px(22)).Height(fluidui.Px(22)),
		fluidui.Text("").BindText(c.emptyMsgProp).FontSize(13).Muted(),
	).Center().Gap(8).Grow(1).BindVisible(c.showEmptyProp)

	diffCard := fluidui.FlexColumn(
		diffHead,
		fluiduiapp.DividerH(),
		diffList,
		diffEmpty,
	).
		Grow(1).
		MinHeight(fluidui.Px(160)).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		ClipContent(true)

	body := fluidui.FlexColumn(
		toolbar,
		editorsRow,
		diffCard,
	).
		Padding(14, 18).
		Gap(10).
		Grow(1).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		ClipContent(true)

	footer := fluidui.FlexRow(
		fluidui.Text("").BindText(c.footerInfoProp).FontSize(11.5).Muted().Grow(1).Truncate(true),
		fluidui.Text("JSON 语义对比").FontSize(11.5).Muted().NoShrink(),
	).
		Padding(8, 18).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()

	return fluidui.FlexColumn(
		header,
		fluiduiapp.DividerH(),
		body,
		fluiduiapp.DividerH(),
		footer,
		fluiduiapp.FloatingTip(bannerTextID, c.bannerTextProp, c.bannerVisProp),
	).Fill().Background(fluidui.Solid(fluiduiapp.ColorShellBg))
}

func renderDiffRow(r diffRow) fluidui.Element {
	fg, bg := kindColors(r.Kind)
	badge := fluidui.FlexRow(
		fluidui.Text(kindLabel(r.Kind)).FontSize(11).Weight(600).Color(fg),
	).
		Width(fluidui.Px(68)).
		Padding(3, 8).
		Center().
		Radius(6).
		Background(fluidui.Solid(bg)).
		NoShrink()

	return fluidui.FlexRow(
		badge,
		fluidui.Text(r.Path).
			FontSize(12).
			Weight(600).
			Color(fluiduiapp.ColorForeground).
			WithFontFamily(fluidui.MonospaceFont).
			Width(fluidui.Px(200)).
			Truncate(true).
			NoShrink(),
		fluidui.Text(r.LeftValue).
			FontSize(12).
			Color(fluiduiapp.ColorMuted).
			WithFontFamily(fluidui.MonospaceFont).
			Grow(1).
			MinWidth(fluidui.Px(0)).
			Truncate(true),
		fluidui.Text(r.RightValue).
			FontSize(12).
			Color(fluiduiapp.ColorForeground).
			WithFontFamily(fluidui.MonospaceFont).
			Grow(1).
			MinWidth(fluidui.Px(0)).
			Truncate(true),
	).
		Padding(5, 6).
		Gap(10).
		Align(fluidui.AlignCenter).
		Fluid()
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

func kindColors(kind string) (color.NRGBA, color.NRGBA) {
	switch kind {
	case "added":
		return fluiduiapp.ColorInfo, fluiduiapp.ColorInfoSoft
	case "removed":
		return fluiduiapp.ColorDanger, fluiduiapp.ColorDangerSoft
	case "type":
		return fluiduiapp.ColorWarning, fluiduiapp.ColorWarningSoft
	default:
		return fluiduiapp.ColorPrimaryInk, fluiduiapp.ColorPrimarySoft
	}
}

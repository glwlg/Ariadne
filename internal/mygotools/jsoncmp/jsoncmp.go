package jsoncmp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fancun/internal/jsoncompare"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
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
	maxOpenFileBytes       = 32 * 1024 * 1024
	liveDebounceThreshold  = 64 * 1024
	liveDebounceDuration   = 160 * time.Millisecond
)

type Deps struct {
	Compare  *jsoncompare.Service
	CopyText func(string) bool
}

type diffRow struct {
	Key        string
	Index      int
	Path       string
	Kind       string // added | removed | changed | type
	LeftValue  string
	RightValue string
}

type controller struct {
	deps   Deps
	toasts mygoui.ToastQueue

	mu               sync.Mutex
	win              *mygo.Window
	ctx              *ui.Context
	closed           bool
	suppressEditSync bool
	debounceTimer    *time.Timer
	offOldEdit       func()
	offNewEdit       func()

	// Dual-editable native diff viewer buffers & state
	oldBuf    *editor.Buffer
	newBuf    *editor.Buffer
	diffState *editor.DiffState

	// Reactive signals
	sortKeysSig         *ui.Signal[bool]
	ignoreArrayOrderSig *ui.Signal[bool]
	layoutTabSig        *ui.Signal[int] // 0 = DiffSplit, 1 = DiffUnified
	expandUnchangedSig  *ui.Signal[bool]
	splitPctSig         *ui.Signal[float32]

	// Semantic diffs table filter/sort/selection signals
	kindFilterSig  *ui.Signal[string] // all | added | removed | changed | type
	pathQuerySig   *ui.Signal[string]
	sortOrderSig   *ui.Signal[ui.SortOrder]
	selectedRowSig *ui.Signal[string]

	// Comparison result signals
	lastResultSig    *ui.Signal[jsoncompare.CompareResult]
	hasResultSig     *ui.Signal[bool]
	statusBadgeSig   *ui.Signal[string]
	statusToneSig    *ui.Signal[mygoui.TagColor]
	countsBadgeSig   *ui.Signal[string]
	diffRowsSig      *ui.Signal[[]diffRow]
	errorBannerSig   *ui.Signal[string]
	warningBannerSig *ui.Signal[string]
	warningCountSig  *ui.Signal[int]
	emptyMsgSig      *ui.Signal[string]
	footerInfoSig    *ui.Signal[string]
}

// NewView builds the retained mygo 1.0 JSON Compare & Formatter view.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := newController(deps)
	content = ui.View(ctrl.render)
	bindWindow = ctrl.bindWindow
	refresh = ctrl.refresh
	cleanup = ctrl.cleanup
	return content, bindWindow, refresh, cleanup
}

func newController(deps Deps) *controller {
	jsonLang := editor.LanguageNamed("json")
	oldBuf := editor.NewBuffer(defaultSampleLeft)
	newBuf := editor.NewBuffer(defaultSampleRight)
	if jsonLang != nil {
		oldBuf.SetLanguage(jsonLang)
		newBuf.SetLanguage(jsonLang)
	}

	diffState := &editor.DiffState{
		Old:              oldBuf,
		New:              newBuf,
		Layout:           editor.DiffSplit,
		Editable:         true,
		EditableOriginal: true,
		Inline:           editor.DiffInlineWordAlt,
		Connectors:       true,
		HunkActions:      true,
		BracketColors:    true,
		ContextLines:     3,
		ScrollPastEnd:    true,
		Font:             editor.Font{Family: mygoui.MonoFont, Size: 12.5},
		LineHeight:       1.55,
	}

	c := &controller{
		deps:                deps,
		oldBuf:              oldBuf,
		newBuf:              newBuf,
		diffState:           diffState,
		sortKeysSig:         ui.NewSignal(true),
		ignoreArrayOrderSig: ui.NewSignal(false),
		layoutTabSig:        ui.NewSignal(0),
		expandUnchangedSig:  ui.NewSignal(false),
		splitPctSig:         ui.NewSignal[float32](60),
		kindFilterSig:       ui.NewSignal("all"),
		pathQuerySig:        ui.NewSignal(""),
		sortOrderSig:        ui.NewSignal(ui.SortOrder{}),
		selectedRowSig:      ui.NewSignal(""),
		lastResultSig:       ui.NewSignalFunc(jsoncompare.CompareResult{}, nil),
		hasResultSig:        ui.NewSignal(false),
		statusBadgeSig:      ui.NewSignal("待对比"),
		statusToneSig:       ui.NewSignal(mygoui.TagDefault),
		countsBadgeSig:      ui.NewSignal("+0 / -0 / ~0"),
		diffRowsSig:         ui.NewSignalFunc([]diffRow(nil), nil),
		errorBannerSig:      ui.NewSignal(""),
		warningBannerSig:    ui.NewSignal(""),
		warningCountSig:     ui.NewSignal(0),
		emptyMsgSig:         ui.NewSignal("输入或粘贴两侧 JSON 开始语义差异分析"),
		footerInfoSig:       ui.NewSignal("支持双栏直接编辑、拖入 JSON 文件 · Ctrl+Enter 快速对比"),
	}

	onBufEdit := func(_, _ editor.Snapshot, _ []editor.Change) {
		c.mu.Lock()
		suppressed := c.suppressEditSync || c.closed
		c.mu.Unlock()
		if suppressed {
			return
		}
		c.scheduleLiveCompare()
	}
	c.offOldEdit = oldBuf.OnEdit(onBufEdit)
	c.offNewEdit = newBuf.OnEdit(onBufEdit)

	c.compare(false)
	return c
}

func (c *controller) bindWindow(w *mygo.Window) {
	c.mu.Lock()
	if !c.closed {
		c.win = w
	}
	c.mu.Unlock()
}

func (c *controller) cleanup() {
	c.mu.Lock()
	c.closed = true
	c.win = nil
	c.ctx = nil
	if c.debounceTimer != nil {
		c.debounceTimer.Stop()
		c.debounceTimer = nil
	}
	offOld := c.offOldEdit
	offNew := c.offNewEdit
	c.offOldEdit = nil
	c.offNewEdit = nil
	c.mu.Unlock()

	if offOld != nil {
		offOld()
	}
	if offNew != nil {
		offNew()
	}
}

func (c *controller) window() *mygo.Window {
	c.mu.Lock()
	w := c.win
	c.mu.Unlock()
	return w
}

func (c *controller) post(fn func()) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	ctx := c.ctx
	c.mu.Unlock()
	if ctx != nil {
		ctx.Post(fn)
		return
	}
	fn()
}

func (c *controller) service() *jsoncompare.Service {
	if c.deps.Compare != nil {
		return c.deps.Compare
	}
	return jsoncompare.NewService()
}

func (c *controller) scheduleLiveCompare() {
	totalLen := c.oldBuf.Len() + c.newBuf.Len()
	if totalLen < liveDebounceThreshold {
		c.post(func() {
			c.compare(false)
		})
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.debounceTimer != nil {
		c.debounceTimer.Stop()
	}
	c.debounceTimer = time.AfterFunc(liveDebounceDuration, func() {
		c.post(func() {
			c.compare(false)
		})
	})
	c.mu.Unlock()
}

func (c *controller) refresh() {
	c.post(func() {
		if strings.TrimSpace(c.oldBuf.String()) != "" || strings.TrimSpace(c.newBuf.String()) != "" {
			c.compare(false)
		}
	})
}

func (c *controller) editBuffers(fn func()) {
	c.mu.Lock()
	c.suppressEditSync = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.suppressEditSync = false
		c.mu.Unlock()
	}()
	fn()
}

func replaceBufferUndoable(buf *editor.Buffer, newText, stepName string) {
	if buf.String() == newText {
		return
	}
	buf.Transact(func() {
		buf.Edit(editor.Edit{Start: 0, End: buf.Len(), Text: newText})
	})
	if stepName != "" {
		buf.NameStep(stepName)
	}
	buf.EndGroup()
}

func (c *controller) leftText() string {
	return c.oldBuf.String()
}

func (c *controller) rightText() string {
	return c.newBuf.String()
}

func (c *controller) setLeftText(text string, stepName string) {
	c.editBuffers(func() {
		replaceBufferUndoable(c.oldBuf, text, stepName)
	})
}

func (c *controller) setRightText(text string, stepName string) {
	c.editBuffers(func() {
		replaceBufferUndoable(c.newBuf, text, stepName)
	})
}

func (c *controller) compare(notify bool) {
	left := c.oldBuf.String()
	right := c.newBuf.String()
	sortKeys := c.sortKeysSig.Peek()
	ignoreArr := c.ignoreArrayOrderSig.Peek()

	if strings.TrimSpace(left) == "" && strings.TrimSpace(right) == "" {
		c.lastResultSig.Set(jsoncompare.CompareResult{})
		c.hasResultSig.Set(false)
		c.diffRowsSig.Set(nil)
		c.selectedRowSig.Set("")
		c.statusBadgeSig.Set("待对比")
		c.statusToneSig.Set(mygoui.TagDefault)
		c.countsBadgeSig.Set("+0 / -0 / ~0")
		c.errorBannerSig.Set("")
		c.warningBannerSig.Set("")
		c.warningCountSig.Set(0)
		c.emptyMsgSig.Set("输入、粘贴或拖入两侧 JSON 后自动进行语义对比")
		c.footerInfoSig.Set("支持双栏直接编辑、拖入 JSON 文件 · Ctrl+Enter 快速对比")
		c.applyGutterMarks(nil)
		return
	}

	res := c.service().Compare(jsoncompare.CompareRequest{
		LeftText:         left,
		RightText:        right,
		SortKeys:         sortKeys,
		IgnoreArrayOrder: ignoreArr,
	})

	c.applyGutterMarks(res.Diagnostics)

	win := c.window()
	if !res.OK {
		errMsg := strings.TrimSpace(res.Error)
		if errMsg == "" {
			errMsg = res.Summary
		}
		// Summarize all syntax errors if both sides failed.
		var errLines []string
		for _, d := range res.Diagnostics {
			if d.Severity == "error" && d.Message != "" {
				errLines = append(errLines, d.Message)
			}
		}
		bannerErr := errMsg
		if len(errLines) > 1 {
			bannerErr = strings.Join(errLines, "  |  ")
		}

		c.lastResultSig.Set(res)
		c.hasResultSig.Set(true)
		c.statusBadgeSig.Set("解析失败")
		c.statusToneSig.Set(mygoui.TagError)
		c.countsBadgeSig.Set("+0 / -0 / ~0")
		c.diffRowsSig.Set(nil)
		c.selectedRowSig.Set("")
		c.errorBannerSig.Set(bannerErr)
		c.updateWarningSignals(res.Warnings)
		c.emptyMsgSig.Set("JSON 语法有误，请依据行号标记修正后查看语义差异")
		c.footerInfoSig.Set(errMsg)
		if notify && errMsg != "" {
			c.toasts.Error(win, errMsg)
		}
		return
	}

	rows := buildDiffRows(res.Differences)
	total := res.Added + res.Removed + res.Changed

	c.lastResultSig.Set(res)
	c.hasResultSig.Set(true)
	c.diffRowsSig.Set(rows)
	c.errorBannerSig.Set("")
	c.updateWarningSignals(res.Warnings)
	c.countsBadgeSig.Set(fmt.Sprintf("+%d / -%d / ~%d", res.Added, res.Removed, res.Changed))

	if total == 0 {
		c.statusBadgeSig.Set("语义一致")
		c.statusToneSig.Set(mygoui.TagSuccess)
		c.emptyMsgSig.Set("两个 JSON 语义完全一致，无差异")
		footer := "两个 JSON 语义完全一致 · 对象字段顺序不影响对比"
		if len(res.Warnings) > 0 {
			footer += fmt.Sprintf(" · %d 个重复键警告", len(res.Warnings))
		}
		c.footerInfoSig.Set(footer)
	} else {
		c.statusBadgeSig.Set(fmt.Sprintf("%d 处差异", total))
		c.statusToneSig.Set(mygoui.TagWarning)
		c.emptyMsgSig.Set("")
		var notes []string
		if res.PerformanceNote != "" {
			notes = append(notes, res.PerformanceNote)
		}
		if len(res.Warnings) > 0 {
			notes = append(notes, fmt.Sprintf("%d 个重复键警告", len(res.Warnings)))
		}
		suffix := ""
		if len(notes) > 0 {
			suffix = " · " + strings.Join(notes, " · ")
		}
		c.footerInfoSig.Set(fmt.Sprintf(
			"共 %d 处差异（新增 %d · 删除 %d · 变更/类型 %d）· 点击行定位到 Diff，双击复制%s",
			total, res.Added, res.Removed, res.Changed, suffix,
		))
	}

	if notify {
		if total == 0 {
			c.toasts.Success(win, res.Summary)
		} else {
			msg := res.Summary
			if res.PerformanceNote != "" {
				msg += " · " + res.PerformanceNote
			}
			c.toasts.Warning(win, msg)
		}
	}
}

func (c *controller) updateWarningSignals(warnings []string) {
	c.warningCountSig.Set(len(warnings))
	if len(warnings) == 0 {
		c.warningBannerSig.Set("")
		return
	}
	if len(warnings) <= 3 {
		c.warningBannerSig.Set(strings.Join(warnings, "；"))
		return
	}
	c.warningBannerSig.Set(fmt.Sprintf("%s 等共 %d 处重复对象键（按最后出现值生效）", strings.Join(warnings[:2], "；"), len(warnings)))
}

func (c *controller) applyGutterMarks(diags []jsoncompare.Diagnostic) {
	if len(diags) == 0 {
		if len(c.diffState.GutterMarks) > 0 {
			c.diffState.GutterMarks = nil
			c.diffState.Refresh()
		}
		return
	}
	marks := make([]editor.DiffGutterMark, 0, len(diags))
	for _, d := range diags {
		side := editor.DiffOld
		if d.Side == "right" {
			side = editor.DiffNew
		}
		line := d.Line - 1
		if line < 0 {
			line = 0
		}
		icon := editor.GutterWarning
		col := s.Palette.Warning
		if d.Severity == "error" {
			icon = editor.GutterError
			col = s.Palette.Danger
		}
		marks = append(marks, editor.DiffGutterMark{
			Side: side,
			GutterMark: editor.GutterMark{
				Line:    line,
				Color:   col,
				Icon:    icon,
				Tooltip: d.Message,
			},
		})
	}
	c.diffState.GutterMarks = marks
	c.diffState.Refresh()
}

func (c *controller) formatSide(isLeft bool) {
	sortKeys := c.sortKeysSig.Peek()
	text := c.rightText()
	label := "右侧 JSON"
	if isLeft {
		text = c.leftText()
		label = "左侧 JSON"
	}
	res := c.service().Format(jsoncompare.FormatRequest{
		Text:     text,
		SortKeys: sortKeys,
		Label:    label,
	})
	win := c.window()
	if !res.OK {
		c.toasts.Error(win, res.Error)
		c.compare(false)
		return
	}
	if isLeft {
		c.setLeftText(res.Text, "格式化左侧 JSON")
	} else {
		c.setRightText(res.Text, "格式化右侧 JSON")
	}
	c.toasts.Success(win, "已格式化"+label)
	c.compare(false)
}

func (c *controller) minifySide(isLeft bool) {
	sortKeys := c.sortKeysSig.Peek()
	text := c.rightText()
	label := "右侧 JSON"
	if isLeft {
		text = c.leftText()
		label = "左侧 JSON"
	}
	res := c.service().Minify(jsoncompare.FormatRequest{
		Text:     text,
		SortKeys: sortKeys,
		Label:    label,
	})
	win := c.window()
	if !res.OK {
		c.toasts.Error(win, res.Error)
		c.compare(false)
		return
	}
	if isLeft {
		c.setLeftText(res.Text, "压缩左侧 JSON")
	} else {
		c.setRightText(res.Text, "压缩右侧 JSON")
	}
	c.toasts.Success(win, "已压缩"+label)
	c.compare(false)
}

func (c *controller) formatBoth() {
	left := c.leftText()
	right := c.rightText()
	sortKeys := c.sortKeysSig.Peek()
	svc := c.service()
	win := c.window()

	leftRes := svc.Format(jsoncompare.FormatRequest{Text: left, SortKeys: sortKeys, Label: "左侧 JSON"})
	if !leftRes.OK {
		c.toasts.Error(win, leftRes.Error)
		c.compare(false)
		return
	}
	rightRes := svc.Format(jsoncompare.FormatRequest{Text: right, SortKeys: sortKeys, Label: "右侧 JSON"})
	if !rightRes.OK {
		c.setLeftText(leftRes.Text, "格式化左侧 JSON")
		c.toasts.Error(win, rightRes.Error)
		c.compare(false)
		return
	}

	c.editBuffers(func() {
		replaceBufferUndoable(c.oldBuf, leftRes.Text, "格式化左侧 JSON")
		replaceBufferUndoable(c.newBuf, rightRes.Text, "格式化右侧 JSON")
	})
	c.toasts.Success(win, "已格式化两侧 JSON")
	c.compare(false)
}

func (c *controller) swapSides() {
	left := c.leftText()
	right := c.rightText()
	c.editBuffers(func() {
		replaceBufferUndoable(c.oldBuf, right, "交换左右 JSON")
		replaceBufferUndoable(c.newBuf, left, "交换左右 JSON")
	})
	c.toasts.Info(c.window(), "已交换左右两侧 JSON")
	c.compare(false)
}

func (c *controller) loadSample() {
	c.editBuffers(func() {
		replaceBufferUndoable(c.oldBuf, defaultSampleLeft, "载入示例 JSON")
		replaceBufferUndoable(c.newBuf, defaultSampleRight, "载入示例 JSON")
	})
	c.toasts.Info(c.window(), "已载入示例 JSON")
	c.compare(false)
}

func (c *controller) clearAll() {
	c.editBuffers(func() {
		replaceBufferUndoable(c.oldBuf, "", "清空左侧 JSON")
		replaceBufferUndoable(c.newBuf, "", "清空右侧 JSON")
	})
	c.kindFilterSig.Set("all")
	c.pathQuerySig.Set("")
	c.selectedRowSig.Set("")
	c.compare(false)
	c.toasts.Info(c.window(), "已清空输入与对比结果")
}

func (c *controller) copySide(isLeft bool) {
	if isLeft {
		c.copyToClipboard(c.leftText(), "左侧 JSON")
	} else {
		c.copyToClipboard(c.rightText(), "右侧 JSON")
	}
}

func (c *controller) copySummary() {
	if !c.hasResultSig.Peek() {
		c.compare(false)
	}
	res := c.lastResultSig.Peek()
	text := strings.TrimSpace(res.Report)
	if text == "" {
		text = strings.TrimSpace(res.Summary)
	}
	c.copyToClipboard(text, "差异摘要")
}

func (c *controller) copyJSONPatch() {
	win := c.window()
	patchText, err := c.service().BuildJSONPatch(c.leftText(), c.rightText())
	if err != nil {
		c.toasts.Error(win, err.Error())
		return
	}
	c.copyToClipboard(patchText, "RFC 6902 JSON Patch")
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

func (c *controller) openFile(isLeft bool) {
	win := c.window()
	title := "打开右侧 JSON 文件"
	if isLeft {
		title = "打开左侧 JSON 文件"
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: win,
			Title:  title,
			Filters: []mygo.FileFilter{
				{Name: "JSON 文件", Extensions: []string{"json", "jsonc", "jsonl", "txt"}},
				{Name: "所有文件", Extensions: []string{"*"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		c.loadFilePath(paths[0], isLeft)
	}()
}

func (c *controller) loadFilePath(path string, isLeft bool) {
	info, err := os.Stat(path)
	if err != nil {
		c.post(func() {
			c.toasts.Error(c.window(), fmt.Sprintf("读取文件失败: %v", err))
		})
		return
	}
	if info.IsDir() {
		c.post(func() {
			c.toasts.Warning(c.window(), "请选择 JSON 文件而非目录")
		})
		return
	}
	if info.Size() > maxOpenFileBytes {
		c.post(func() {
			c.toasts.Error(c.window(), fmt.Sprintf("文件超过 %d MB 限制", maxOpenFileBytes/(1024*1024)))
		})
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		c.post(func() {
			c.toasts.Error(c.window(), fmt.Sprintf("读取文件失败: %v", err))
		})
		return
	}
	content := string(raw)
	base := filepath.Base(path)
	c.post(func() {
		if isLeft {
			c.setLeftText(content, "打开左侧文件 "+base)
			c.toasts.Success(c.window(), "已载入左侧文件："+base)
		} else {
			c.setRightText(content, "打开右侧文件 "+base)
			c.toasts.Success(c.window(), "已载入右侧文件："+base)
		}
		c.compare(false)
	})
}

func (c *controller) handleFileDrop(files []string) {
	var regular []string
	for _, p := range files {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			regular = append(regular, p)
		}
	}
	if len(regular) == 0 {
		return
	}
	if len(regular) == 1 {
		loadLeft := c.diffState.ActiveSide() != editor.DiffNew
		c.loadFilePath(regular[0], loadLeft)
		return
	}
	// Load first two dropped files into Left and Right respectively.
	leftPath, rightPath := regular[0], regular[1]
	leftBytes, leftErr := os.ReadFile(leftPath)
	rightBytes, rightErr := os.ReadFile(rightPath)
	if leftErr != nil || rightErr != nil {
		c.toasts.Error(c.window(), "读取拖入的 JSON 文件失败")
		return
	}
	c.editBuffers(func() {
		replaceBufferUndoable(c.oldBuf, string(leftBytes), "拖入左侧文件")
		replaceBufferUndoable(c.newBuf, string(rightBytes), "拖入右侧文件")
	})
	c.toasts.Success(c.window(), fmt.Sprintf("已载入 %s 与 %s", filepath.Base(leftPath), filepath.Base(rightPath)))
	c.compare(false)
}

func (c *controller) jumpToFirstError() {
	res := c.lastResultSig.Peek()
	for _, d := range res.Diagnostics {
		if d.Severity == "error" {
			side := editor.DiffOld
			if d.Side == "right" {
				side = editor.DiffNew
			}
			c.jumpToLine(side, d.Line)
			return
		}
	}
}

func (c *controller) jumpToDiffRow(row diffRow) {
	leftLine := jsoncompare.LocatePathLine(c.leftText(), row.Path)
	rightLine := jsoncompare.LocatePathLine(c.rightText(), row.Path)

	var side editor.DiffSide
	var line1 int
	switch row.Kind {
	case "added":
		if rightLine > 0 {
			side, line1 = editor.DiffNew, rightLine
		}
	case "removed":
		if leftLine > 0 {
			side, line1 = editor.DiffOld, leftLine
		}
	default:
		if rightLine > 0 {
			side, line1 = editor.DiffNew, rightLine
		} else if leftLine > 0 {
			side, line1 = editor.DiffOld, leftLine
		}
	}
	if line1 <= 0 {
		return
	}
	c.jumpToLine(side, line1)
}

func (c *controller) jumpToLine(side editor.DiffSide, line1 int) {
	line0 := line1 - 1
	if line0 < 0 {
		line0 = 0
	}
	hunks := c.diffState.Hunks()
	matchedHunk := -1
	for i, h := range hunks {
		if side == editor.DiffNew {
			if line0 >= h.NewStart && (line0 < h.NewEnd || (h.NewStart == h.NewEnd && line0 == h.NewStart)) {
				matchedHunk = i
				break
			}
		} else {
			if line0 >= h.OldStart && (line0 < h.OldEnd || (h.OldStart == h.OldEnd && line0 == h.OldStart)) {
				matchedHunk = i
				break
			}
		}
	}
	if matchedHunk >= 0 {
		c.diffState.GoToHunk(matchedHunk)
	} else {
		top := c.diffState.LineTop(side, line0)
		target := top - c.diffState.ViewportHeight()*0.25
		if target < 0 {
			target = 0
		}
		c.diffState.SetScrollY(target)
	}
	c.diffState.SetSelectedLines(editor.DiffLineRange{
		Side:  side,
		Start: line0,
		End:   line0,
	}, true)
	c.diffState.Refresh()
}

func (c *controller) render() {
	mygoui.ApplyPreset(mygoui.PresetSlate)
	ctx := ui.Current()
	c.mu.Lock()
	c.ctx = ctx
	c.mu.Unlock()
	ui.OnCleanup(func() {
		c.mu.Lock()
		if c.ctx == ctx {
			c.ctx = nil
		}
		c.mu.Unlock()
	})

	ui.Shortcut(ui.Cmd, ui.KeyEnter, func() {
		c.compare(true)
	})

	// Reactive watchers for options (skip initial mount run to avoid redundant work or writes).
	initIgnoreArr := true
	ui.Watch(c.ignoreArrayOrderSig.Get, func(_, _ bool) {
		if initIgnoreArr {
			initIgnoreArr = false
			return
		}
		c.compare(false)
	})

	initLayout := true
	ui.Watch(c.layoutTabSig.Get, func(tab, _ int) {
		if initLayout {
			initLayout = false
			return
		}
		if tab == 1 {
			c.diffState.Layout = editor.DiffUnified
		} else {
			c.diffState.Layout = editor.DiffSplit
		}
		c.diffState.Refresh()
	})

	initExpand := true
	ui.Watch(c.expandUnchangedSig.Get, func(expanded, _ bool) {
		if initExpand {
			initExpand = false
			return
		}
		c.diffState.ExpandUnchanged = expanded
		if expanded {
			c.diffState.ExpandAll()
		} else {
			c.diffState.CollapseAll()
		}
		c.diffState.Refresh()
	})

	initSelRow := true
	ui.Watch(c.selectedRowSig.Get, func(key, _ string) {
		if initSelRow {
			initSelRow = false
			return
		}
		if key == "" {
			return
		}
		for _, r := range c.diffRowsSig.Peek() {
			if r.Key == key {
				c.jumpToDiffRow(r)
				return
			}
		}
	})

	filteredRows := ui.NewMemoFunc(func() []diffRow {
		rows := c.diffRowsSig.Get()
		kind := c.kindFilterSig.Get()
		query := strings.ToLower(strings.TrimSpace(c.pathQuerySig.Get()))
		order := c.sortOrderSig.Get()

		out := make([]diffRow, 0, len(rows))
		for _, r := range rows {
			if kind != "" && kind != "all" && r.Kind != kind {
				continue
			}
			if query != "" {
				if !strings.Contains(strings.ToLower(r.Path), query) &&
					!strings.Contains(strings.ToLower(r.LeftValue), query) &&
					!strings.Contains(strings.ToLower(r.RightValue), query) {
					continue
				}
			}
			out = append(out, r)
		}
		if order.Column != "" {
			sort.SliceStable(out, func(i, j int) bool {
				var cmp int
				switch order.Column {
				case "kind":
					cmp = strings.Compare(kindLabel(out[i].Kind), kindLabel(out[j].Kind))
				case "path":
					cmp = strings.Compare(out[i].Path, out[j].Path)
				case "left":
					cmp = strings.Compare(out[i].LeftValue, out[j].LeftValue)
				case "right":
					cmp = strings.Compare(out[i].RightValue, out[j].RightValue)
				default:
					cmp = out[i].Index - out[j].Index
				}
				if order.Descending {
					return cmp > 0
				}
				return cmp < 0
			})
		}
		return out
	}, nil)

	root := ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
	)
	root.OnFileDrop(c.handleFileDrop)
	root.Children(func() {
		mygoui.PageHeader("JSON 对比与格式化", "双栏可编辑语义对比、行内差异高亮、RFC 6902 Patch 与语法诊断", func() {
			ui.Dynamic(func() {
				mygoui.Tag(c.statusBadgeSig.Get(), c.statusToneSig.Get())
			})
			ui.Dynamic(func() {
				mygoui.Tag(c.countsBadgeSig.Get(), mygoui.TagDefault)
			})
			ui.Show(func() bool { return c.warningCountSig.Get() > 0 }, func() {
				ui.Dynamic(func() {
					mygoui.Tag(fmt.Sprintf("%d 重复键", c.warningCountSig.Get()), mygoui.TagWarning, lucide.AlertTriangle())
				})
			})
		})
		mygoui.DividerH()

		ui.Column().Style(
			s.Padding(10, 14),
			s.Gap(8),
			s.Grow(1),
			s.MinHeight(0),
			s.Width(s.Fill),
		).Children(func() {
			c.renderToolbar()
			c.renderBanners()

			ui.SplitVerticalPercent(
				c.splitPctSig,
				func() { c.renderDiffPane() },
				func() { c.renderSemanticDrawer(filteredRows) },
			).
				Limits(ui.SplitLimits{FirstMin: 180, SecondMin: 140}).
				Gap(8).
				Label("调整 Diff 视图与语义差异表高度").
				Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		})

		mygoui.DividerH()
		ui.Row().Style(
			s.Padding(6, 16),
			s.Gap(10),
			s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.NoShrink(true),
		).Children(func() {
			ui.Text(c.footerInfoSig).Style(
				s.FontSize(11.5),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				mygoui.KbdChip("Ctrl+Enter", false)
				ui.Text("快速对比").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
			})
		})

		c.toasts.Bind()
	})
}

func (c *controller) renderToolbar() {
	ui.Row().Style(
		s.Padding(8, 12),
		s.Gap(8),
		s.Align(s.Center),
		s.Wrap(true),
		s.Radius(10),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	).Children(func() {
		mygoui.Button("对比", mygoui.ButtonProps{
			Variant: mygoui.BtnPrimary,
			Size:    mygoui.SizeSmall,
			Icon:    lucide.Play(),
			OnClick: func() { c.compare(true) },
		})
		mygoui.Button("格式化两侧", mygoui.ButtonProps{
			Variant: mygoui.BtnDefault,
			Size:    mygoui.SizeSmall,
			Icon:    lucide.Braces(),
			OnClick: c.formatBoth,
		})
		mygoui.Button("交换", mygoui.ButtonProps{
			Variant: mygoui.BtnDefault,
			Size:    mygoui.SizeSmall,
			Icon:    lucide.ArrowLeftRight(),
			OnClick: c.swapSides,
		})
		mygoui.Button("示例", mygoui.ButtonProps{
			Variant: mygoui.BtnDefault,
			Size:    mygoui.SizeSmall,
			Icon:    lucide.Sparkles(),
			OnClick: c.loadSample,
		})
		mygoui.Button("清空", mygoui.ButtonProps{
			Variant: mygoui.BtnText,
			Size:    mygoui.SizeSmall,
			Icon:    lucide.Trash2(),
			OnClick: c.clearAll,
		})

		ui.Box().Style(s.Width(1), s.Height(18), s.Background(s.Palette.Border), s.NoShrink(true))

		mygoui.Button("复制 Patch", mygoui.ButtonProps{
			Variant: mygoui.BtnFilled,
			Size:    mygoui.SizeSmall,
			Icon:    lucide.FileCode(),
			OnClick: c.copyJSONPatch,
		}).Tooltip("复制 RFC 6902 JSON Patch")
		mygoui.Button("复制差异摘要", mygoui.ButtonProps{
			Variant: mygoui.BtnDefault,
			Size:    mygoui.SizeSmall,
			Icon:    lucide.FileText(),
			OnClick: c.copySummary,
		})

		ui.Box().Style(s.Width(1), s.Height(18), s.Background(s.Palette.Border), s.NoShrink(true))

		ui.Segmented(c.layoutTabSig, "分栏 Diff", "统一 Diff").Label("Diff 布局")
		ui.Checkbox(c.sortKeysSig, "格式化排序键")
		ui.Checkbox(c.ignoreArrayOrderSig, "忽略数组顺序")
		ui.Checkbox(c.expandUnchangedSig, "展开未变更行")
	})
}

func (c *controller) renderBanners() {
	ui.Show(func() bool { return c.errorBannerSig.Get() != "" }, func() {
		ui.Row().Style(
			s.Padding(8, 12),
			s.Gap(10),
			s.Radius(8),
			s.Align(s.Center),
			s.Background(s.LightDark(s.RGB(0xFE, 0xF2, 0xF2), s.RGB(0x2E, 0x16, 0x16))),
			s.BorderWidth(1),
			s.BorderColor(s.LightDark(s.RGB(0xFE, 0xCA, 0xCA), s.RGB(0x99, 0x1B, 0x1B))),
			s.AlignSelf(s.Stretch),
			s.NoShrink(true),
		).Children(func() {
			ui.Icon(lucide.AlertCircle()).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Danger), s.NoShrink(true))
			ui.Text(c.errorBannerSig).Style(
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.TextColor(s.Palette.Danger),
				s.Grow(1),
				s.MinWidth(0),
			)
			mygoui.Button("定位错误", mygoui.ButtonProps{
				Variant: mygoui.BtnText,
				Size:    mygoui.SizeSmall,
				OnClick: c.jumpToFirstError,
			})
		})
	})

	ui.Show(func() bool { return c.warningBannerSig.Get() != "" }, func() {
		ui.Row().Style(
			s.Padding(7, 12),
			s.Gap(8),
			s.Radius(8),
			s.Align(s.Center),
			s.Background(s.LightDark(s.RGB(0xFF, 0xFB, 0xEB), s.RGB(0x2D, 0x23, 0x0E))),
			s.BorderWidth(1),
			s.BorderColor(s.LightDark(s.RGB(0xFD, 0xE6, 0x8A), s.RGB(0x85, 0x4D, 0x0E))),
			s.AlignSelf(s.Stretch),
			s.NoShrink(true),
		).Children(func() {
			ui.Icon(lucide.AlertTriangle()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.Warning), s.NoShrink(true))
			ui.Text(c.warningBannerSig).Style(
				s.FontSize(11.5),
				s.TextColor(s.Palette.Warning),
				s.Grow(1),
				s.MinWidth(0),
			)
		})
	})
}

func (c *controller) renderDiffPane() {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Radius(10),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Overflow(s.Clip),
	).Children(func() {
		// Side action bar above DiffView
		ui.Row().Style(
			s.Padding(5, 10),
			s.Gap(8),
			s.Align(s.Center),
			s.Background(s.LightDark(s.RGB(0xF8, 0xF9, 0xFA), s.RGB(0x19, 0x1B, 0x20))),
			s.AlignSelf(s.Stretch),
			s.NoShrink(true),
		).Children(func() {
			// Left JSON controls
			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Icon(lucide.Braces()).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.Accent), s.NoShrink(true))
				ui.Text("左侧 JSON").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
				ui.Box().Style(s.Grow(1))
				mygoui.ActionIcon(lucide.FolderOpen(), mygoui.ActionIconProps{
					Size:    mygoui.SizeSmall,
					Title:   "打开左侧 JSON 文件",
					OnClick: func() { c.openFile(true) },
				})
				mygoui.Button("格式化", mygoui.ButtonProps{
					Variant: mygoui.BtnText,
					Size:    mygoui.SizeSmall,
					OnClick: func() { c.formatSide(true) },
				}).Label("格式化左侧")
				mygoui.Button("压缩", mygoui.ButtonProps{
					Variant: mygoui.BtnText,
					Size:    mygoui.SizeSmall,
					OnClick: func() { c.minifySide(true) },
				}).Label("压缩左侧")
				mygoui.ActionIcon(lucide.Copy(), mygoui.ActionIconProps{
					Size:    mygoui.SizeSmall,
					Title:   "复制左侧 JSON",
					OnClick: func() { c.copySide(true) },
				})
			})

			// Center hunk navigator
			ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Box().Style(s.Width(1), s.Height(16), s.Background(s.Palette.Border))
				mygoui.ActionIcon(lucide.ChevronUp(), mygoui.ActionIconProps{
					Size:    mygoui.SizeSmall,
					Title:   "上一处差异块",
					OnClick: func() { c.diffState.Run(editor.PreviousHunk) },
				})
				ui.Text(func() string {
					hunks := c.diffState.Hunks()
					added, deleted := c.diffState.Stats()
					if len(hunks) == 0 {
						return "无变更块"
					}
					return fmt.Sprintf("%d 块 (+%d/-%d)", len(hunks), added, deleted)
				}).Style(
					s.Font(mygoui.MonoFont),
					s.FontSize(11),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
					s.Padding(0, 4),
				)
				mygoui.ActionIcon(lucide.ChevronDown(), mygoui.ActionIconProps{
					Size:    mygoui.SizeSmall,
					Title:   "下一处差异块",
					OnClick: func() { c.diffState.Run(editor.NextHunk) },
				})
				ui.Box().Style(s.Width(1), s.Height(16), s.Background(s.Palette.Border))
			})

			// Right JSON controls
			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Icon(lucide.Braces()).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.Success), s.NoShrink(true))
				ui.Text("右侧 JSON").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
				ui.Box().Style(s.Grow(1))
				mygoui.ActionIcon(lucide.FolderOpen(), mygoui.ActionIconProps{
					Size:    mygoui.SizeSmall,
					Title:   "打开右侧 JSON 文件",
					OnClick: func() { c.openFile(false) },
				})
				mygoui.Button("格式化", mygoui.ButtonProps{
					Variant: mygoui.BtnText,
					Size:    mygoui.SizeSmall,
					OnClick: func() { c.formatSide(false) },
				}).Label("格式化右侧")
				mygoui.Button("压缩", mygoui.ButtonProps{
					Variant: mygoui.BtnText,
					Size:    mygoui.SizeSmall,
					OnClick: func() { c.minifySide(false) },
				}).Label("压缩右侧")
				mygoui.ActionIcon(lucide.Copy(), mygoui.ActionIconProps{
					Size:    mygoui.SizeSmall,
					Title:   "复制右侧 JSON",
					OnClick: func() { c.copySide(false) },
				})
			})
		})
		mygoui.DividerH()

		editor.DiffView(c.diffState).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
	})
}

func (c *controller) renderSemanticDrawer(filteredRows *ui.Memo[[]diffRow]) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Radius(10),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Overflow(s.Clip),
	).Children(func() {
		// Drawer header with count, kind filter, and path query
		ui.Row().Style(
			s.Padding(6, 12),
			s.Gap(8),
			s.Align(s.Center),
			s.Background(s.LightDark(s.RGB(0xF8, 0xF9, 0xFA), s.RGB(0x19, 0x1B, 0x20))),
			s.AlignSelf(s.Stretch),
			s.NoShrink(true),
		).Children(func() {
			ui.Text(func() string {
				res := c.lastResultSig.Get()
				shown := len(filteredRows.Get())
				total := res.Added + res.Removed + res.Changed
				if total == 0 {
					return "语义差异 (0)"
				}
				if shown != total {
					return fmt.Sprintf("语义差异 (%d / %d)", shown, total)
				}
				return fmt.Sprintf("语义差异 (%d)", total)
			}).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))

			ui.SelectNamed(
				c.kindFilterSig,
				[]string{"all", "added", "removed", "changed", "type"},
				func(v string) string {
					switch v {
					case "added":
						return "仅新增"
					case "removed":
						return "仅删除"
					case "changed":
						return "仅变更"
					case "type":
						return "仅类型变更"
					default:
						return "全部类型"
					}
				},
			).Label("按类型筛选").Style(s.Width(112))

			ui.SearchField(c.pathQuerySig).
				Placeholder("按路径或值筛选 (如 $.window.width)...").
				Label("筛选差异路径").
				Style(s.Grow(1), s.MinWidth(140), s.MaxWidth(340))

			ui.Box().Style(s.Grow(1))

			ui.Text("点击定位 Diff · 双击复制").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
		})
		mygoui.DividerH()

		cols := []ui.TableColumn{
			{ID: "kind", Title: "类型", Width: 76, MinWidth: 64, Sortable: true},
			{ID: "path", Title: "JSON 路径", Width: 240, MinWidth: 120, Sortable: true},
			{ID: "left", Title: "左侧值", MinWidth: 140, Sortable: true},
			{ID: "right", Title: "右侧值", MinWidth: 140, Sortable: true},
		}

		ui.Show(
			func() bool { return len(filteredRows.Get()) > 0 },
			func() {
				ui.Table(
					filteredRows,
					func(r diffRow) string { return r.Key },
					cols,
					func(r diffRow, col int) {
						switch col {
						case 0:
							mygoui.Tag(kindLabel(r.Kind), kindTagColor(r.Kind))
						case 1:
							ui.Text(mygoui.SingleLineText(r.Path)).Style(
								s.Font(mygoui.MonoFont),
								s.FontSize(12),
								s.FontWeight(s.Semibold),
								s.TextColor(s.Palette.Text),
								s.NoWrap(true),
								s.Ellipsis("…"),
							)
						case 2:
							ui.Text(mygoui.SingleLineText(r.LeftValue)).Style(
								s.Font(mygoui.MonoFont),
								s.FontSize(12),
								s.TextColor(s.Palette.TextMuted),
								s.NoWrap(true),
								s.Ellipsis("…"),
							)
						case 3:
							ui.Text(mygoui.SingleLineText(r.RightValue)).Style(
								s.Font(mygoui.MonoFont),
								s.FontSize(12),
								s.TextColor(s.Palette.Text),
								s.NoWrap(true),
								s.Ellipsis("…"),
							)
						}
					},
				).
					Sort(c.sortOrderSig).
					Select(c.selectedRowSig).
					RowHeight(30).
					OnActivate(c.copyRow).
					CellMenu(func(m *ui.Menu, item diffRow, _ int) {
						m.Item("定位到 Diff 行").OnClick(func() { c.jumpToDiffRow(item) })
						m.Item("复制 JSON 路径").OnClick(func() { c.copyToClipboard(item.Path, "路径 "+item.Path) })
						m.Item("复制差异记录").OnClick(func() { c.copyRow(item) })
					}).
					Label("语义差异列表").
					Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
			},
			func() {
				ui.Dynamic(func() {
					msg := c.emptyMsgSig.Get()
					if msg == "" && len(c.diffRowsSig.Get()) > 0 {
						msg = "当前筛选条件下无匹配差异"
					}
					mygoui.EmptyState(lucide.Check(), msg, "", nil)
				})
			},
		)
	})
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
			Index:      i,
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

func kindTagColor(kind string) mygoui.TagColor {
	switch kind {
	case "added":
		return mygoui.TagSuccess
	case "removed":
		return mygoui.TagError
	case "type":
		return mygoui.TagWarning
	default:
		return mygoui.TagInfo
	}
}

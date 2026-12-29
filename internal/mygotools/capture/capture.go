package captureui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fancun/internal/capturehistory"
	"fancun/internal/clipboardhistory"
	"fancun/internal/imageindex"
	"fancun/internal/mygoui"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"
	"fancun/internal/qrscan"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

const (
	filterAll    = "all"
	filterPinned = "pinned"

	confirmWindow    = 3500 * time.Millisecond
	bitmapCacheLimit = 6
	previewMaxSide   = 1280
)

// Deps holds backend services and callbacks for the Capture History Center window.
// Kept identical to internal/fluidtools/capture.Deps for drop-in wiring compatibility.
type Deps struct {
	Capture            *capturehistory.Service
	Pinned             *pinnedimage.Service
	OCR                *ocr.Service
	QRScan             *qrscan.Service
	ImageIndex         *imageindex.Service
	OpenCaptureOverlay func() bool
	CopyText           func(string) bool
	OpenPath           func(string)
}

// NewView constructs the MyGo + Lobe MyGo content for the Capture History Center.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	c := newController(deps)
	c.Refresh()

	if deps.Capture != nil {
		capturehistory.RegisterEntryObserver(deps.Capture, func(_ capturehistory.Entry) {
			if !c.closed.Load() {
				c.Refresh()
			}
		})
	}

	return ui.View(c.render), c.bindWindow, c.Refresh, c.cleanup
}

type viewSnapshot struct {
	query         string
	filterMode    string
	tagSourceKey  string
	tagSourceOpts []field.SelectOption
	status        capturehistory.Status
	totalBytes    int64
	entries       []capturehistory.Entry
	selected      capturehistory.Entry
	previewBmp    *ui.Bitmap
	previewHint   string
	batchRunning  bool
	clearArmed    bool
	deleteArmedID string
	ocrRunning    bool
	showOCRPanel  bool
	ocrMeta       string
	ocrText       string
	hasOCRText    bool
	qrRunning     bool
	showQRPanel   bool
	qrMeta        string
	qrText        string
	hasQRText     bool
}

type controller struct {
	deps    Deps
	closed  atomic.Bool
	bitmaps *mygoui.BitmapCache
	toasts  mygoui.ToastQueue

	mu            sync.Mutex
	win           *mygo.Window
	query         string
	filterMode    string
	tagSourceKey  string // "" | "source:<v>" | "tag:<v>"
	tagSourceOpts []field.SelectOption
	status        capturehistory.Status
	totalBytes    int64
	entries       []capturehistory.Entry
	selectedID    string
	previewBmp    *ui.Bitmap
	previewHint   string
	previewSeq    uint64
	ocrSeq        uint64
	qrSeq         uint64
	batchRunning  bool
	clearArmed    bool
	clearTimer    *time.Timer
	deleteArmedID string
	deleteTimer   *time.Timer

	ocrRunning   bool
	showOCRPanel bool
	ocrMeta      string
	ocrText      string
	hasOCRText   bool

	qrRunning   bool
	showQRPanel bool
	qrMeta      string
	qrText      string
	hasQRText   bool
}

func newController(deps Deps) *controller {
	return &controller{
		deps:       deps,
		bitmaps:    mygoui.NewBitmapCache(bitmapCacheLimit),
		filterMode: filterAll,
	}
}

func (c *controller) bindWindow(win *mygo.Window) {
	c.mu.Lock()
	c.win = win
	c.mu.Unlock()
	mygoui.Invalidate(win)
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

func (c *controller) cleanup() {
	if !c.closed.CompareAndSwap(false, true) {
		return
	}
	c.mu.Lock()
	if c.clearTimer != nil {
		c.clearTimer.Stop()
		c.clearTimer = nil
	}
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
		c.deleteTimer = nil
	}
	c.win = nil
	c.entries = nil
	c.previewBmp = nil
	c.clearArmed = false
	c.deleteArmedID = ""
	c.mu.Unlock()

	c.bitmaps.Clear()
}

func (c *controller) snapshot() viewSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	entriesCopy := make([]capturehistory.Entry, len(c.entries))
	copy(entriesCopy, c.entries)

	optsCopy := make([]field.SelectOption, len(c.tagSourceOpts))
	copy(optsCopy, c.tagSourceOpts)

	var sel capturehistory.Entry
	for _, e := range entriesCopy {
		if e.ID == c.selectedID {
			sel = e
			break
		}
	}

	return viewSnapshot{
		query:         c.query,
		filterMode:    c.filterMode,
		tagSourceKey:  c.tagSourceKey,
		tagSourceOpts: optsCopy,
		status:        c.status,
		totalBytes:    c.totalBytes,
		entries:       entriesCopy,
		selected:      sel,
		previewBmp:    c.previewBmp,
		previewHint:   c.previewHint,
		batchRunning:  c.batchRunning,
		clearArmed:    c.clearArmed,
		deleteArmedID: c.deleteArmedID,
		ocrRunning:    c.ocrRunning,
		showOCRPanel:  c.showOCRPanel,
		ocrMeta:       c.ocrMeta,
		ocrText:       c.ocrText,
		hasOCRText:    c.hasOCRText,
		qrRunning:     c.qrRunning,
		showQRPanel:   c.showQRPanel,
		qrMeta:        c.qrMeta,
		qrText:        c.qrText,
		hasQRText:     c.hasQRText,
	}
}

func (c *controller) render(ctx *ui.Context) {
	mygoui.Apply(ctx)
	tk := mygoui.Tokens(ctx)
	snap := c.snapshot()

	ui.Column(ctx).Fill().Background(tk.BgLayout).Children(func() {
		// Header bar
		mygoui.PageHeader(ctx, "截图历史", "本地截图归档 · 视觉回看与文字提取", func() {
			if iconButton(ctx, lucide.Camera(), "新建截图", action.Primary, theme.Small, false, false).Clicked() {
				c.triggerNewCapture()
			}
			batchLabel := "批量OCR索引"
			if snap.batchRunning {
				batchLabel = "索引中..."
			}
			batchDisabled := c.deps.ImageIndex == nil || snap.batchRunning
			if iconButton(ctx, lucide.ScanText(), batchLabel, action.Filled, theme.Small, batchDisabled, false).Clicked() {
				c.triggerBatchOCRIndex()
			}
			if iconButton(ctx, lucide.RefreshCw(), "刷新", action.Default, theme.Small, false, false).Clicked() {
				c.Refresh()
				c.toasts.Info(c.window(), "已刷新截图历史")
			}
			clearLabel := "清理未置顶"
			if snap.clearArmed {
				clearLabel = "确认清理"
			}
			if iconButton(ctx, lucide.Trash2(), clearLabel, action.Default, theme.Small, false, snap.clearArmed).Clicked() {
				c.handleClearUnpinnedClick()
			}
		})
		mygoui.ShimmerBar(ctx, "capture-busy", snap.batchRunning || snap.ocrRunning || snap.qrRunning, tk.Primary)

		// Stats row
		ui.Row(ctx).Padding(10, 18).Gap(10).AlignItems(ui.Stretch).Background(tk.BgLayout).Shrink(0).Children(func() {
			mygoui.StatCard(ctx, "截图总数", fmt.Sprintf("%d 张", snap.status.Count))
			mygoui.StatCard(ctx, "已置顶", fmt.Sprintf("%d 张", snap.status.PinnedCount))
			mygoui.StatCard(ctx, "当前匹配", fmt.Sprintf("%d 项", len(snap.entries)))
			mygoui.StatCard(ctx, "存储占用", mygoui.FormatBytes(snap.totalBytes))
		})
		mygoui.DividerH(ctx)

		// Filter toolbar
		ui.Row(ctx).Padding(10, 18).Gap(10).AlignItems(ui.Center).Background(tk.BgContainer).Shrink(0).Children(func() {
			q := snap.query
			ui.Column(ctx).Grow(1).Basis(0).MinWidth(180).Children(func() {
				field.SearchBar(ctx, &q, field.SearchBarProps{
					Placeholder: "搜索文件名、尺寸、来源、路径或标签...",
					Size:        theme.Small,
					OnSearch: func(s string) {
						c.setQuery(s)
					},
				}).Label("capture-search")
			})
			if q != snap.query {
				c.setQuery(q)
			}

			segIdx := 0
			if snap.filterMode == filterPinned {
				segIdx = 1
			}
			action.Segmented(ctx, &segIdx, []string{"全部", "已置顶"}, action.SegmentedProps{
				Size: theme.Small,
			}).Shrink(0)
			nextMode := filterAll
			if segIdx == 1 {
				nextMode = filterPinned
			}
			if nextMode != snap.filterMode {
				c.setFilter(nextMode)
			}

			if len(snap.tagSourceOpts) > 1 {
				tagKey := snap.tagSourceKey
				ui.Column(ctx).Width(164).Shrink(0).Children(func() {
					field.Select(ctx, &tagKey, field.SelectProps{
						Options:     snap.tagSourceOpts,
						Placeholder: "全部来源/标签",
						Size:        theme.Small,
					})
				})
				if tagKey != snap.tagSourceKey {
					c.setTagSourceFilter(tagKey)
				}
			}
		})
		mygoui.DividerH(ctx)

		// Split workspace
		ui.Row(ctx).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Clip().Children(func() {
			c.renderLeftPane(ctx, tk, snap)
			mygoui.DividerV(ctx)
			c.renderRightPane(ctx, tk, snap)
		})

		c.toasts.FlushAndRender(ctx)
	})
}

func (c *controller) renderLeftPane(ctx *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	ui.Column(ctx).
		Width(320).
		Shrink(0).
		AlignSelf(ui.Stretch).
		MinHeight(0).
		Background(tk.BgLayout).
		Padding(12, 10, 12, 14).
		Gap(8).
		Clip().
		Children(func() {
			ui.Row(ctx).AlignItems(ui.Center).Gap(8).Padding(0, 4).Shrink(0).Children(func() {
				ui.Text(ctx, "截图列表").FontSize(12.5).FontWeight(600).TextColor(tk.Text).Grow(1).SingleLine()
				display.Tag(ctx, fmt.Sprintf("%d", len(snap.entries)), display.TagProps{
					Size: theme.Small,
				}).Shrink(0)
			})

			if len(snap.entries) == 0 {
				ui.Column(ctx).Grow(1).Center().Children(func() {
					display.Empty(ctx, display.EmptyProps{
						Icon:        lucide.Camera(),
						Title:       "没有匹配的截图记录",
						Description: "调整搜索关键词或点击上方“新建截图”",
					})
				})
				return
			}

			layout.ScrollArea(ctx, layout.ScrollAreaProps{Direction: layout.Vertical}, func() {
				ui.Column(ctx).Gap(4).Padding(0, 4, 8, 0).FillWidth().Children(func() {
					for _, e := range snap.entries {
						entry := e
						selected := entry.ID == snap.selected.ID
						c.renderListRow(ctx, tk, entry, selected)
					}
				})
			}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)
		})
}

func (c *controller) renderListRow(ctx *ui.Context, tk *theme.Tokens, e capturehistory.Entry, selected bool) {
	row := ui.ButtonBase(ctx.Key(e.ID)).
		Row().
		Padding(8, 10, 8, 8).
		Gap(9).
		AlignItems(ui.Center).
		AlignSelf(ui.Stretch).
		Radius(8).
		Cursor(ui.CursorPointer)

	switch {
	case selected:
		row.Background(tk.PrimaryBg).Border(1, tk.PrimaryBorder)
	case row.Hovered():
		row.Background(tk.BgContainer).Border(1, tk.Border)
	default:
		row.Background(tk.BgContainer).Border(1, tk.BorderSecondary)
	}

	if row.Clicked() {
		c.selectEntry(e)
	}

	row.Children(func() {
		if selected {
			mygoui.AccentPill(ctx, tk.Primary, 22)
		} else {
			ui.Box(ctx).Width(3).Height(22).Shrink(0)
		}
		// Thumbnail if cached, otherwise crisp icon badge.
		if bmp, ok := c.bitmaps.Get(e.ID); ok && bmp != nil {
			ui.Image(ctx, bmp).Size(34, 34).Fit(ui.Cover).Radius(6).Clip().Shrink(0)
		} else {
			ic := lucide.Image()
			icColor := tk.TextSecondary
			if e.Pinned {
				ic = lucide.Pin()
				icColor = tk.Primary
			}
			ui.Row(ctx).
				Size(34, 34).
				Center().
				Radius(tk.BorderRadiusSM).
				Background(tk.BgLayout).
				Border(1, tk.BorderSecondary).
				Shrink(0).
				Children(func() {
					ui.Icon(ctx, ic).FontSize(16).TextColor(icColor)
				})
		}

		ui.Column(ctx).Gap(3).Grow(1).MinWidth(0).Children(func() {
			ui.Row(ctx).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(ctx, mygoui.SingleLineText(captureFilename(e))).
					FontSize(12.5).
					FontWeight(600).
					TextColor(tk.Text).
					Grow(1).
					MinWidth(0).
					SingleLine()
				if e.Pinned {
					display.Tag(ctx, "置顶", display.TagProps{
						Color: display.TagProcessing,
						Size:  theme.Small,
					}).Shrink(0)
				}
			})
			meta := fmt.Sprintf("%s · %s · %s",
				formatDimensions(e.Width, e.Height),
				mygoui.FormatBytes(e.Bytes),
				mygoui.FormatTimestamp(e.CreatedAt),
			)
			ui.Text(ctx, mygoui.SingleLineText(meta)).
				FontSize(11).
				TextColor(tk.TextSecondary).
				SingleLine()
		})
	})
}

func (c *controller) renderRightPane(ctx *ui.Context, tk *theme.Tokens, snap viewSnapshot) {
	ui.Column(ctx).
		Grow(1).
		Basis(0).
		MinWidth(0).
		AlignSelf(ui.Stretch).
		MinHeight(0).
		Background(tk.BgContainer).
		Padding(14, 18).
		Clip().
		Children(func() {
			sel := snap.selected
			if sel.ID == "" {
				ui.Column(ctx).Grow(1).Center().Children(func() {
					display.Empty(ctx, display.EmptyProps{
						Icon:        lucide.Image(),
						Title:       "选择一张截图查看详情",
						Description: "支持贴图、复制图片/路径、OCR 文字识别与二维码识别",
					})
				})
				return
			}

			layout.ScrollArea(ctx, layout.ScrollAreaProps{Direction: layout.Vertical}, func() {
				ui.Column(ctx).Gap(12).Padding(0, 6, 12, 0).FillWidth().Children(func() {
					// Detail header
					ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
						ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
							ui.Text(ctx, mygoui.SingleLineText(captureFilename(sel))).
								FontSize(15).
								FontWeight(700).
								TextColor(tk.Text).
								SingleLine()
							sub := fmt.Sprintf("%s · %s · %s · %s",
								formatDimensions(sel.Width, sel.Height),
								mygoui.FormatBytes(sel.Bytes),
								nonEmpty(sel.Source, "capture"),
								mygoui.FormatTimestamp(sel.CreatedAt),
							)
							ui.Text(ctx, mygoui.SingleLineText(sub)).
								FontSize(12).
								TextColor(tk.TextSecondary).
								SingleLine()
						})
						if sel.Pinned {
							display.Tag(ctx, "已置顶", display.TagProps{
								Color: display.TagProcessing,
								Size:  theme.Small,
							}).Shrink(0)
						} else {
							display.Tag(ctx, "未置顶", display.TagProps{
								Variant: display.TagOutlined,
								Size:    theme.Small,
							}).Shrink(0)
						}
					})

					// Scaled image preview card
					ui.Column(ctx).
						Padding(10).
						Radius(tk.BorderRadiusLG).
						Background(tk.BgLayout).
						Border(1, tk.BorderSecondary).
						AlignSelf(ui.Stretch).
						Shrink(0).
						Children(func() {
							if snap.previewBmp != nil {
								ui.Image(ctx, snap.previewBmp).
									Fit(ui.Contain).
									FillWidth().
									Height(260).
									Radius(tk.BorderRadius)
							} else {
								hint := nonEmpty(snap.previewHint, "正在加载预览图...")
								ui.Row(ctx).Height(150).Center().Gap(8).FillWidth().Children(func() {
									ui.Icon(ctx, lucide.Image()).FontSize(18).TextColor(tk.TextTertiary)
									ui.Text(ctx, hint).FontSize(12.5).TextColor(tk.TextSecondary).SingleLine()
								})
							}
						})

					// Action toolbar
					ui.Row(ctx).Gap(8).Wrap().AlignSelf(ui.Stretch).Shrink(0).Children(func() {
						if iconButton(ctx, lucide.Pin(), "贴图", action.Primary, theme.Small, false, false).Clicked() {
							c.pinSelectedToScreen()
						}
						if iconButton(ctx, lucide.Copy(), "复制图片", action.Default, theme.Small, false, false).Clicked() {
							c.copySelectedImage()
						}
						if iconButton(ctx, lucide.Copy(), "复制路径", action.Default, theme.Small, false, false).Clicked() {
							c.copySelectedPath()
						}
						if c.deps.OpenPath != nil {
							if iconButton(ctx, lucide.FolderOpen(), "打开文件", action.Default, theme.Small, false, false).Clicked() {
								c.openSelectedPath()
							}
							if iconButton(ctx, lucide.FolderOpen(), "所在目录", action.Default, theme.Small, false, false).Clicked() {
								c.openSelectedDir()
							}
						}
						pinLabel := "置顶"
						if sel.Pinned {
							pinLabel = "取消置顶"
						}
						if iconButton(ctx, lucide.Pin(), pinLabel, action.Default, theme.Small, false, false).Clicked() {
							c.toggleSelectedPin()
						}
						ocrLabel := "OCR 识别"
						if snap.ocrRunning {
							ocrLabel = "OCR 中..."
						}
						if iconButton(ctx, lucide.FileText(), ocrLabel, action.Filled, theme.Small, snap.ocrRunning, false).Clicked() {
							c.runOCRForSelected()
						}
						qrLabel := "二维码识别"
						if snap.qrRunning {
							qrLabel = "识别中..."
						}
						if iconButton(ctx, lucide.QrCode(), qrLabel, action.Filled, theme.Small, snap.qrRunning, false).Clicked() {
							c.runQRForSelected()
						}
						deleteArmed := snap.deleteArmedID == sel.ID
						deleteLabel := "删除"
						if deleteArmed {
							deleteLabel = "确认删除"
						}
						if iconButton(ctx, lucide.Trash2(), deleteLabel, action.Default, theme.Small, false, deleteArmed).Clicked() {
							c.handleDeleteSelectedClick()
						}
					})

					// OCR result card
					if snap.showOCRPanel {
						c.renderResultCard(
							ctx,
							tk,
							lucide.FileText(),
							tk.Primary,
							"OCR 识别结果",
							snap.ocrMeta,
							"复制 OCR 文本",
							snap.hasOCRText,
							c.copyOCRText,
							snap.ocrText,
							"OCR 识别文本将显示在此处",
							4,
							8,
						)
					}

					// QR result card
					if snap.showQRPanel {
						c.renderResultCard(
							ctx,
							tk,
							lucide.QrCode(),
							tk.Info,
							"二维码识别",
							snap.qrMeta,
							"复制二维码",
							snap.hasQRText,
							c.copyQRText,
							snap.qrText,
							"二维码内容将显示在此处",
							2,
							5,
						)
					}

					// Metadata card
					mygoui.SectionCard(ctx, "截图信息", "", func() {
						ui.Column(ctx).Gap(6).FillWidth().Children(func() {
							mygoui.MetaRow(ctx, "文件名", captureFilename(sel))
							mygoui.MetaRow(ctx, "尺寸与大小", fmt.Sprintf("%s · %s", formatDimensions(sel.Width, sel.Height), mygoui.FormatBytes(sel.Bytes)))
							mygoui.MetaRow(ctx, "来源", nonEmpty(sel.Source, "-"))
							if len(sel.Tags) > 0 {
								mygoui.MetaRow(ctx, "标签", strings.Join(sel.Tags, ", "))
							}
							mygoui.MetaRow(ctx, "创建时间", mygoui.FormatTimestamp(sel.CreatedAt))
							mygoui.MetaRow(ctx, "文件路径", nonEmpty(sel.ImagePath, "-"))
							mygoui.MetaRow(ctx, "内容签名", nonEmpty(sel.Signature, "-"))
						})
					})
				})
			}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)
		})
}

func (c *controller) renderResultCard(
	ctx *ui.Context,
	tk *theme.Tokens,
	ic *ui.SVG,
	icColor ui.Color,
	title string,
	meta string,
	copyLabel string,
	canCopy bool,
	onCopy func(),
	text string,
	placeholder string,
	minRows int,
	maxRows int,
) {
	ui.Column(ctx).
		Padding(12).
		Gap(8).
		Radius(tk.BorderRadiusLG).
		Background(tk.BgLayout).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Shrink(0).
		Children(func() {
			ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				ui.Icon(ctx, ic).FontSize(15).TextColor(icColor).Shrink(0)
				ui.Text(ctx, title).FontSize(12.5).FontWeight(600).TextColor(tk.Text).Shrink(0).SingleLine()
				ui.Text(ctx, mygoui.SingleLineText(meta)).FontSize(11.5).TextColor(tk.TextSecondary).Grow(1).MinWidth(0).SingleLine()
				if iconButton(ctx, lucide.Copy(), copyLabel, action.Default, theme.Small, !canCopy, false).Clicked() && canCopy {
					onCopy()
				}
			})
			val := text
			field.TextArea(ctx, &val, field.TextAreaProps{
				Placeholder: placeholder,
				MinRows:     minRows,
				MaxRows:     maxRows,
			}).ReadOnly(true)
		})
}

// Refresh reloads capture entries and status from the backend service.
func (c *controller) Refresh() {
	if c.closed.Load() {
		return
	}
	c.mu.Lock()
	mode := c.filterMode
	tagSourceKey := c.tagSourceKey
	query := strings.TrimSpace(c.query)
	prevSelectedID := c.selectedID
	svc := c.deps.Capture
	c.mu.Unlock()

	var (
		all    []capturehistory.Entry
		status capturehistory.Status
	)
	if svc != nil {
		status = svc.Status()
		all = svc.List(query, 500)
	}

	var totalBytes int64
	for _, e := range all {
		totalBytes += e.Bytes
	}

	opts := buildTagSourceOptions(all)
	if tagSourceKey != "" && !hasOptionValue(opts, tagSourceKey) {
		tagSourceKey = ""
	}
	filtered := filterEntries(all, mode, tagSourceKey)

	var nextSel capturehistory.Entry
	if len(filtered) > 0 {
		found := false
		if prevSelectedID != "" {
			for _, item := range filtered {
				if item.ID == prevSelectedID {
					nextSel = item
					found = true
					break
				}
			}
		}
		if !found {
			nextSel = filtered[0]
		}
	}

	selectionChanged := prevSelectedID != nextSel.ID
	var needPreview bool

	c.mu.Lock()
	c.status = status
	c.totalBytes = totalBytes
	c.tagSourceOpts = opts
	c.tagSourceKey = tagSourceKey
	c.entries = filtered
	c.selectedID = nextSel.ID
	if nextSel.ID == "" {
		c.previewBmp = nil
		c.previewHint = ""
		c.showOCRPanel = false
		c.showQRPanel = false
	} else {
		if selectionChanged {
			c.resetResultPanelsLocked()
		}
		if selectionChanged || c.previewBmp == nil {
			needPreview = true
		}
	}
	c.mu.Unlock()

	if selectionChanged {
		c.disarmDelete()
	}
	if needPreview && nextSel.ID != "" {
		c.loadPreviewAsync(nextSel.ID)
	}
	c.invalidate()
}

func (c *controller) resetResultPanelsLocked() {
	c.showOCRPanel = false
	c.ocrMeta = ""
	c.ocrText = ""
	c.hasOCRText = false
	c.showQRPanel = false
	c.qrMeta = ""
	c.qrText = ""
	c.hasQRText = false
}

func (c *controller) setQuery(q string) {
	c.mu.Lock()
	if c.query == q {
		c.mu.Unlock()
		return
	}
	c.query = q
	c.mu.Unlock()
	c.Refresh()
}

func (c *controller) setFilter(mode string) {
	c.mu.Lock()
	if c.filterMode == mode {
		c.mu.Unlock()
		return
	}
	c.filterMode = mode
	c.mu.Unlock()
	c.Refresh()
}

func (c *controller) setTagSourceFilter(key string) {
	c.mu.Lock()
	if c.tagSourceKey == key {
		c.mu.Unlock()
		return
	}
	c.tagSourceKey = key
	c.mu.Unlock()
	c.Refresh()
}

func (c *controller) selectEntry(sel capturehistory.Entry) {
	c.mu.Lock()
	changed := c.selectedID != sel.ID
	c.selectedID = sel.ID
	if changed {
		c.resetResultPanelsLocked()
	}
	needPreview := sel.ID != "" && (changed || c.previewBmp == nil)
	c.mu.Unlock()

	if changed {
		c.disarmDelete()
	}
	if needPreview {
		c.loadPreviewAsync(sel.ID)
	}
	c.invalidate()
}

func (c *controller) loadPreviewAsync(id string) {
	if id == "" || c.deps.Capture == nil {
		c.mu.Lock()
		c.previewBmp = nil
		c.previewHint = "截图预览不可用"
		c.mu.Unlock()
		c.invalidate()
		return
	}

	if bmp, ok := c.bitmaps.Get(id); ok && bmp != nil {
		c.mu.Lock()
		c.previewBmp = bmp
		c.previewHint = ""
		c.mu.Unlock()
		c.invalidate()
		return
	}

	c.mu.Lock()
	c.previewSeq++
	seq := c.previewSeq
	svc := c.deps.Capture
	c.previewBmp = nil
	c.previewHint = "正在加载预览图..."
	c.mu.Unlock()
	c.invalidate()

	go func() {
		if c.closed.Load() {
			return
		}
		var shownThumb bool
		var thumbBmp *ui.Bitmap
		thumbURL := svc.ThumbnailDataURL(id)
		if thumbURL != "" {
			if bmp := mygoui.DecodeDataURLScaled(thumbURL, previewMaxSide); bmp != nil {
				thumbBmp = bmp
				if c.applyPreviewIfCurrent(seq, id, bmp, "") {
					shownThumb = true
				}
			}
		}

		fullURL := svc.ImageDataURL(id)
		if fullURL != "" && fullURL != thumbURL {
			if bmp := mygoui.DecodeDataURLScaled(fullURL, previewMaxSide); bmp != nil {
				c.bitmaps.Set(id, bmp)
				c.applyPreviewIfCurrent(seq, id, bmp, "")
				return
			}
		} else if shownThumb && thumbBmp != nil {
			c.bitmaps.Set(id, thumbBmp)
			return
		}

		if !shownThumb {
			c.applyPreviewIfCurrent(seq, id, nil, "无法读取截图预览")
		}
	}()
}

func (c *controller) applyPreviewIfCurrent(seq uint64, id string, bmp *ui.Bitmap, hint string) bool {
	if c.closed.Load() {
		return false
	}
	c.mu.Lock()
	if c.previewSeq != seq || c.selectedID != id {
		c.mu.Unlock()
		return false
	}
	c.previewBmp = bmp
	c.previewHint = hint
	c.mu.Unlock()
	c.invalidate()
	return true
}

func (c *controller) currentSelected() capturehistory.Entry {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		if e.ID == c.selectedID {
			return e
		}
	}
	return capturehistory.Entry{}
}

func (c *controller) triggerNewCapture() {
	if c.deps.OpenCaptureOverlay != nil {
		if c.deps.OpenCaptureOverlay() {
			c.toasts.Info(c.window(), "已启动区域截图")
			return
		}
	}
	if c.deps.Capture == nil {
		c.toasts.Error(c.window(), "截图服务不可用")
		return
	}
	c.toasts.Info(c.window(), "正在捕获屏幕...")
	go func() {
		status := c.deps.Capture.CaptureScreen("capture_center")
		if c.closed.Load() {
			return
		}
		if status.LastCaptureError != "" {
			c.toasts.Error(c.window(), "截图失败："+status.LastCaptureError)
		} else {
			c.toasts.Success(c.window(), "已保存新截图")
		}
		c.Refresh()
	}()
}

func (c *controller) triggerBatchOCRIndex() {
	if c.deps.ImageIndex == nil {
		c.toasts.Warning(c.window(), "图片 OCR 索引服务不可用")
		return
	}
	c.mu.Lock()
	if c.batchRunning {
		c.mu.Unlock()
		return
	}
	c.batchRunning = true
	c.mu.Unlock()
	c.toasts.Info(c.window(), "正在批量执行本地 OCR 索引...")

	go func() {
		res := c.deps.ImageIndex.IndexRecent(imageindex.IndexRequest{
			Sources: []string{imageindex.SourceCaptureHistory},
			Limit:   30,
		})
		c.mu.Lock()
		c.batchRunning = false
		c.mu.Unlock()
		if c.closed.Load() {
			return
		}
		msg := fmt.Sprintf("批量 OCR 索引完成：新增 %d，跳过 %d，失败 %d", res.Indexed, res.Skipped, res.Failed)
		if res.Failed > 0 && res.LastError != "" {
			msg += "（" + res.LastError + "）"
			c.toasts.Warning(c.window(), msg)
		} else {
			c.toasts.Success(c.window(), msg)
		}
		c.invalidate()
	}()
}

func (c *controller) handleClearUnpinnedClick() {
	if c.deps.Capture == nil {
		c.toasts.Error(c.window(), "截图历史服务不可用")
		return
	}
	c.mu.Lock()
	armed := c.clearArmed
	if !armed {
		c.clearArmed = true
		if c.clearTimer != nil {
			c.clearTimer.Stop()
		}
		c.clearTimer = time.AfterFunc(confirmWindow, func() {
			c.disarmClear()
		})
		c.mu.Unlock()
		c.toasts.Warning(c.window(), "再次点击“确认清理”将删除所有未置顶截图")
		c.invalidate()
		return
	}
	c.mu.Unlock()

	c.disarmClear()
	c.deps.Capture.ClearUnpinned()
	c.bitmaps.Clear()
	c.toasts.Success(c.window(), "已清理所有未置顶截图")
	c.Refresh()
}

func (c *controller) disarmClear() {
	c.mu.Lock()
	c.clearArmed = false
	if c.clearTimer != nil {
		c.clearTimer.Stop()
		c.clearTimer = nil
	}
	c.mu.Unlock()
	if !c.closed.Load() {
		c.invalidate()
	}
}

func (c *controller) handleDeleteSelectedClick() {
	sel := c.currentSelected()
	if sel.ID == "" || c.deps.Capture == nil {
		return
	}
	c.mu.Lock()
	armed := c.deleteArmedID == sel.ID
	if !armed {
		c.deleteArmedID = sel.ID
		if c.deleteTimer != nil {
			c.deleteTimer.Stop()
		}
		c.deleteTimer = time.AfterFunc(confirmWindow, func() {
			c.disarmDelete()
		})
		c.mu.Unlock()
		c.toasts.Warning(c.window(), "再次点击“确认删除”以移除该截图")
		c.invalidate()
		return
	}
	c.mu.Unlock()

	c.disarmDelete()
	c.deps.Capture.Delete(sel.ID)
	c.toasts.Success(c.window(), "已删除截图")
	c.Refresh()
}

func (c *controller) disarmDelete() {
	c.mu.Lock()
	c.deleteArmedID = ""
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
		c.deleteTimer = nil
	}
	c.mu.Unlock()
	if !c.closed.Load() {
		c.invalidate()
	}
}

func (c *controller) pinSelectedToScreen() {
	sel := c.currentSelected()
	if sel.ID == "" {
		return
	}
	if c.deps.Pinned == nil {
		c.toasts.Warning(c.window(), "贴图服务不可用")
		return
	}
	go func() {
		res := c.deps.Pinned.OpenCapture(sel.ID)
		if c.closed.Load() {
			return
		}
		if res.OK {
			c.toasts.Success(c.window(), "已创建桌面贴图")
		} else {
			c.toasts.Error(c.window(), nonEmpty(res.Message, "创建贴图失败"))
		}
	}()
}

func (c *controller) copySelectedImage() {
	sel := c.currentSelected()
	if sel.ID == "" || strings.TrimSpace(sel.ImagePath) == "" {
		c.toasts.Warning(c.window(), "截图文件不存在")
		return
	}
	go func() {
		if err := clipboardhistory.WriteImageToSystemClipboard(sel.ImagePath); err != nil {
			if !c.closed.Load() {
				c.toasts.Error(c.window(), "复制图片失败："+err.Error())
			}
			return
		}
		if !c.closed.Load() {
			c.toasts.Success(c.window(), "截图图片已复制到剪贴板")
		}
	}()
}

func (c *controller) copySelectedPath() {
	sel := c.currentSelected()
	if sel.ID == "" || strings.TrimSpace(sel.ImagePath) == "" {
		return
	}
	if c.copyText(sel.ImagePath) {
		c.toasts.Success(c.window(), "已复制文件路径")
	} else {
		c.toasts.Error(c.window(), "复制路径失败")
	}
}

func (c *controller) openSelectedPath() {
	sel := c.currentSelected()
	if sel.ID == "" || strings.TrimSpace(sel.ImagePath) == "" || c.deps.OpenPath == nil {
		return
	}
	c.deps.OpenPath(sel.ImagePath)
}

func (c *controller) openSelectedDir() {
	sel := c.currentSelected()
	if sel.ID == "" || strings.TrimSpace(sel.ImagePath) == "" || c.deps.OpenPath == nil {
		return
	}
	dir := filepath.Dir(sel.ImagePath)
	if dir != "" && dir != "." {
		c.deps.OpenPath(dir)
	}
}

func (c *controller) toggleSelectedPin() {
	sel := c.currentSelected()
	if sel.ID == "" || c.deps.Capture == nil {
		return
	}
	nextPinned := !sel.Pinned
	c.deps.Capture.TogglePin(sel.ID)
	if nextPinned {
		c.toasts.Success(c.window(), "已置顶截图")
	} else {
		c.toasts.Info(c.window(), "已取消置顶")
	}
	c.Refresh()
}

func (c *controller) runOCRForSelected() {
	sel := c.currentSelected()
	if sel.ID == "" {
		return
	}
	if c.deps.OCR == nil {
		c.toasts.Warning(c.window(), "OCR 服务不可用")
		return
	}

	c.mu.Lock()
	c.ocrSeq++
	seq := c.ocrSeq
	c.ocrRunning = true
	c.showOCRPanel = true
	c.ocrMeta = "正在识别文字..."
	c.ocrText = ""
	c.hasOCRText = false
	c.mu.Unlock()
	c.invalidate()

	go func() {
		res := c.deps.OCR.RecognizeCapture(sel.ID)
		if c.closed.Load() {
			return
		}
		c.mu.Lock()
		c.ocrRunning = false
		current := c.ocrSeq == seq && c.selectedID == sel.ID
		if !current {
			c.mu.Unlock()
			c.invalidate()
			return
		}
		c.showOCRPanel = true
		if res.OK {
			meta := fmt.Sprintf("%s · %dms", nonEmpty(res.Provider, "OCR"), res.ElapsedMs)
			if len(res.Lines) > 0 {
				meta += fmt.Sprintf(" · %d 行", len(res.Lines))
			}
			c.ocrMeta = meta
			text := strings.TrimSpace(res.Text)
			if text == "" {
				c.ocrText = "未识别到文字"
				c.hasOCRText = false
				c.mu.Unlock()
				c.toasts.Info(c.window(), "OCR 完成：未识别到文字")
			} else {
				c.ocrText = text
				c.hasOCRText = true
				c.mu.Unlock()
				c.toasts.Success(c.window(), "OCR 识别完成")
			}
		} else {
			errMsg := nonEmpty(res.Error, "OCR 识别失败")
			c.ocrMeta = "识别失败"
			c.ocrText = errMsg
			c.hasOCRText = false
			c.mu.Unlock()
			c.toasts.Error(c.window(), "OCR 失败："+errMsg)
		}
		c.invalidate()
	}()
}

func (c *controller) copyOCRText() {
	c.mu.Lock()
	text := strings.TrimSpace(c.ocrText)
	ok := c.hasOCRText
	c.mu.Unlock()
	if text == "" || !ok {
		return
	}
	if c.copyText(text) {
		c.toasts.Success(c.window(), "已复制 OCR 文本")
	} else {
		c.toasts.Error(c.window(), "复制 OCR 文本失败")
	}
}

func (c *controller) runQRForSelected() {
	sel := c.currentSelected()
	if sel.ID == "" {
		return
	}

	c.mu.Lock()
	c.qrSeq++
	seq := c.qrSeq
	c.qrRunning = true
	c.showQRPanel = true
	c.qrMeta = "正在解析二维码..."
	c.qrText = ""
	c.hasQRText = false
	c.mu.Unlock()
	c.invalidate()

	go func() {
		var res qrscan.Result
		if c.deps.QRScan != nil {
			res = c.deps.QRScan.DecodeCapture(sel.ID)
		} else {
			res = qrscan.DecodeImagePath(sel.ImagePath)
		}
		if c.closed.Load() {
			return
		}
		c.mu.Lock()
		c.qrRunning = false
		current := c.qrSeq == seq && c.selectedID == sel.ID
		if !current {
			c.mu.Unlock()
			c.invalidate()
			return
		}
		c.showQRPanel = true
		if res.OK {
			c.qrMeta = nonEmpty(res.Format, "QR_CODE")
			c.qrText = res.Text
			c.hasQRText = strings.TrimSpace(res.Text) != ""
			c.mu.Unlock()
			c.toasts.Success(c.window(), "已识别二维码内容")
		} else {
			errMsg := nonEmpty(res.Error, "未识别到二维码")
			c.qrMeta = "未识别"
			c.qrText = errMsg
			c.hasQRText = false
			c.mu.Unlock()
			c.toasts.Warning(c.window(), errMsg)
		}
		c.invalidate()
	}()
}

func (c *controller) copyQRText() {
	c.mu.Lock()
	text := strings.TrimSpace(c.qrText)
	ok := c.hasQRText
	c.mu.Unlock()
	if text == "" || !ok {
		return
	}
	if c.copyText(text) {
		c.toasts.Success(c.window(), "已复制二维码内容")
	} else {
		c.toasts.Error(c.window(), "复制二维码内容失败")
	}
}

func (c *controller) copyText(text string) bool {
	if c.deps.CopyText != nil {
		return c.deps.CopyText(text)
	}
	return clipboardhistory.WriteTextToSystemClipboard(text) == nil
}

func iconButton(ctx *ui.Context, ic *ui.SVG, label string, variant action.ButtonVariant, size theme.Size, disabled bool, danger bool) ui.Element {
	tk := mygoui.Tokens(ctx)
	b := action.Button(ctx, "", action.ButtonProps{
		Variant: variant,
		Size:    size,
	}).Shrink(0)
	if danger {
		bg := tk.Error
		if b.Pressed() {
			bg = tk.ErrorActive
		} else if b.Hovered() {
			bg = tk.ErrorHover
		}
		b.Background(bg).Border(1, bg).TextColor(tk.White)
	}
	if disabled {
		b.Disabled(true).Cursor(ui.CursorNotAllowed).Opacity(0.55)
	}
	b.Children(func() {
		if ic != nil {
			ui.Icon(ctx, ic).FontSize(13.5).Shrink(0)
		}
		ui.Text(ctx, label).SingleLine()
	})
	return b
}

func buildTagSourceOptions(entries []capturehistory.Entry) []field.SelectOption {
	sources := make(map[string]struct{})
	tags := make(map[string]struct{})
	for _, e := range entries {
		if s := strings.TrimSpace(e.Source); s != "" {
			sources[s] = struct{}{}
		}
		for _, t := range e.Tags {
			if ts := strings.TrimSpace(t); ts != "" {
				tags[ts] = struct{}{}
			}
		}
	}

	opts := []field.SelectOption{
		{Value: "", Label: "全部来源/标签"},
	}

	srcList := make([]string, 0, len(sources))
	for s := range sources {
		srcList = append(srcList, s)
	}
	sort.Strings(srcList)
	for _, s := range srcList {
		opts = append(opts, field.SelectOption{
			Value: "source:" + s,
			Label: "来源: " + s,
		})
	}

	tagList := make([]string, 0, len(tags))
	for t := range tags {
		tagList = append(tagList, t)
	}
	sort.Strings(tagList)
	for _, t := range tagList {
		opts = append(opts, field.SelectOption{
			Value: "tag:" + t,
			Label: "标签: " + t,
		})
	}
	return opts
}

func hasOptionValue(opts []field.SelectOption, val string) bool {
	for _, o := range opts {
		if o.Value == val {
			return true
		}
	}
	return false
}

func filterEntries(entries []capturehistory.Entry, mode string, tagSourceKey string) []capturehistory.Entry {
	if mode != filterPinned && tagSourceKey == "" {
		return entries
	}
	out := make([]capturehistory.Entry, 0, len(entries))
	for _, e := range entries {
		if mode == filterPinned && !e.Pinned {
			continue
		}
		if strings.HasPrefix(tagSourceKey, "source:") {
			want := strings.TrimPrefix(tagSourceKey, "source:")
			if strings.TrimSpace(e.Source) != want {
				continue
			}
		} else if strings.HasPrefix(tagSourceKey, "tag:") {
			want := strings.TrimPrefix(tagSourceKey, "tag:")
			matched := false
			for _, t := range e.Tags {
				if strings.TrimSpace(t) == want {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

func captureFilename(e capturehistory.Entry) string {
	if p := strings.TrimSpace(e.ImagePath); p != "" {
		if base := filepath.Base(p); base != "" && base != "." {
			return base
		}
	}
	if e.Width > 0 && e.Height > 0 {
		return fmt.Sprintf("capture_%dx%d.png", e.Width, e.Height)
	}
	return nonEmpty(e.ID, "未命名截图")
}

func formatDimensions(w, h int) string {
	if w > 0 && h > 0 {
		return fmt.Sprintf("%d × %d", w, h)
	}
	return "未知尺寸"
}

func nonEmpty(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}

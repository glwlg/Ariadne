package clipboardui

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"fancun/internal/clipboardhistory"
	"fancun/internal/mygoui"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"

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
	kindAll    = "all"
	kindText   = "text"
	kindImage  = "image"
	kindPinned = "pinned"

	confirmWindow    = 3500 * time.Millisecond
	bitmapCacheLimit = 6
	previewMaxSide   = 1280
)

var kindFilterOrder = []string{kindAll, kindText, kindImage, kindPinned}
var kindFilterLabels = []string{"全部", "文本", "图片", "置顶"}

// Deps holds backend services and callbacks for the Clipboard History Center window.
// Kept identical to internal/fluidtools/clipboard.Deps for drop-in wiring compatibility.
type Deps struct {
	Clipboard *clipboardhistory.Service
	Pinned    *pinnedimage.Service
	OCR       *ocr.Service
	CopyText  func(string) bool
}

// NewView constructs the MyGo + Lobe MyGo content for the Clipboard History Center.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	c := newController(deps)
	c.Refresh()

	if deps.Clipboard != nil {
		clipboardhistory.RegisterChangeHandler(deps.Clipboard, func() {
			if !c.closed.Load() {
				c.Refresh()
			}
		})
	}

	return ui.View(c.render), c.bindWindow, c.Refresh, c.cleanup
}

type viewSnapshot struct {
	query         string
	kindFilter    string
	status        clipboardhistory.Status
	entries       []clipboardhistory.Entry
	selected      clipboardhistory.Entry
	previewBmp    *ui.Bitmap
	previewHint   string
	collectBusy   bool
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
	kindFilter    string
	status        clipboardhistory.Status
	entries       []clipboardhistory.Entry
	selectedID    string
	previewBmp    *ui.Bitmap
	previewHint   string
	previewSeq    uint64
	ocrSeq        uint64
	qrSeq         uint64
	collectBusy   bool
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
		kindFilter: kindAll,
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

	entriesCopy := make([]clipboardhistory.Entry, len(c.entries))
	copy(entriesCopy, c.entries)

	var sel clipboardhistory.Entry
	for _, e := range entriesCopy {
		if e.ID == c.selectedID {
			sel = e
			break
		}
	}

	return viewSnapshot{
		query:         c.query,
		kindFilter:    c.kindFilter,
		status:        c.status,
		entries:       entriesCopy,
		selected:      sel,
		previewBmp:    c.previewBmp,
		previewHint:   c.previewHint,
		collectBusy:   c.collectBusy,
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
	mygoui.ApplyPreset(ctx, mygoui.PresetClipboard)
	tk := mygoui.Tokens(ctx)
	snap := c.snapshot()

	ui.Column(ctx).Fill().Background(tk.BgLayout).Children(func() {
		// Header bar
		mygoui.PageHeader(ctx, "剪贴板历史", "本地文本与图片时间线 · 置顶复用", func() {
			if snap.status.WatcherRunning {
				ui.Row(ctx).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					mygoui.PulseDot(ctx, "clip-watch", tk.Success, true)
					ui.Text(ctx, "实时监听").FontSize(11.5).FontWeight(500).TextColor(tk.TextSecondary).SingleLine()
				})
			}
			collectLabel := "采集当前剪贴板"
			if snap.collectBusy {
				collectLabel = "采集中..."
			}
			if iconButton(ctx, lucide.ClipboardCopy(), collectLabel, action.Primary, theme.Small, snap.collectBusy || c.deps.Clipboard == nil, false).Clicked() {
				c.collectCurrentClipboard()
			}
			if iconButton(ctx, lucide.RefreshCw(), "刷新", action.Default, theme.Small, false, false).Clicked() {
				c.Refresh()
				c.toasts.Info(c.window(), "已刷新剪贴板历史")
			}
			clearLabel := "清空历史"
			if snap.clearArmed {
				clearLabel = "确认清空"
			}
			if iconButton(ctx, lucide.Trash2(), clearLabel, action.Default, theme.Small, false, snap.clearArmed).Clicked() {
				c.handleClearUnpinnedClick()
			}
		})
		mygoui.ShimmerBar(ctx, "clip-busy", snap.collectBusy || snap.ocrRunning || snap.qrRunning, tk.Primary)

		// Stats row
		watcherText := "监听暂停"
		if snap.status.WatcherRunning {
			watcherText = "监听中"
		}
		ui.Row(ctx).Padding(10, 18).Gap(10).AlignItems(ui.Stretch).Background(tk.BgLayout).Shrink(0).Children(func() {
			mygoui.StatCard(ctx, "记录总数", fmt.Sprintf("%d 条", snap.status.Count))
			mygoui.StatCard(ctx, "已置顶", fmt.Sprintf("%d 条", snap.status.PinnedCount))
			mygoui.StatCard(ctx, "图片记录", fmt.Sprintf("%d 张", snap.status.ImageCount))
			mygoui.StatCard(ctx, "监听状态", watcherText)
		})
		mygoui.DividerH(ctx)

		// Filter toolbar
		ui.Row(ctx).Padding(10, 18).Gap(10).AlignItems(ui.Center).Background(tk.BgContainer).Shrink(0).Children(func() {
			q := snap.query
			ui.Column(ctx).Grow(1).Basis(0).MinWidth(180).Children(func() {
				field.SearchBar(ctx, &q, field.SearchBarProps{
					Placeholder: "搜索剪贴板文本、JSON、URL、命令或路径...",
					Size:        theme.Small,
					OnSearch: func(s string) {
						c.setQuery(s)
					},
				}).Label("clipboard-search")
			})
			if q != snap.query {
				c.setQuery(q)
			}

			segIdx := kindFilterIndex(snap.kindFilter)
			action.Segmented(ctx, &segIdx, kindFilterLabels, action.SegmentedProps{
				Size: theme.Small,
			}).Shrink(0)
			if segIdx >= 0 && segIdx < len(kindFilterOrder) && kindFilterOrder[segIdx] != snap.kindFilter {
				c.setKindFilter(kindFilterOrder[segIdx])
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
				ui.Text(ctx, "历史记录").FontSize(12.5).FontWeight(600).TextColor(tk.Text).Grow(1).SingleLine()
				display.Tag(ctx, fmt.Sprintf("%d", len(snap.entries)), display.TagProps{
					Size: theme.Small,
				}).Shrink(0)
			})

			if len(snap.entries) == 0 {
				ui.Column(ctx).Grow(1).Center().Children(func() {
					display.Empty(ctx, display.EmptyProps{
						Icon:        lucide.Clipboard(),
						Title:       "没有匹配的剪贴板记录",
						Description: "切换筛选条件或复制新的文本与图片",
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

func (c *controller) renderListRow(ctx *ui.Context, tk *theme.Tokens, e clipboardhistory.Entry, selected bool) {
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

	if row.DoubleClicked() {
		c.selectEntry(e)
		c.copyEntry(e)
	} else if row.Clicked() {
		c.selectEntry(e)
	}

	row.Children(func() {
		if selected {
			mygoui.AccentPill(ctx, tk.Primary, 22)
		} else {
			ui.Box(ctx).Width(3).Height(22).Shrink(0)
		}
		if e.Type == clipboardhistory.EntryImage {
			if bmp, ok := c.bitmaps.Get(e.ID); ok && bmp != nil {
				ui.Image(ctx, bmp).Size(34, 34).Fit(ui.Cover).Radius(6).Clip().Shrink(0)
			} else {
				ic := lucide.Image()
				icColor := tk.Info
				if e.Pinned {
					ic = lucide.Pin()
					icColor = tk.Primary
				}
				renderRowIconBox(ctx, tk, ic, icColor)
			}
		} else {
			ic := lucide.Clipboard()
			icColor := tk.TextSecondary
			if e.Pinned {
				ic = lucide.Pin()
				icColor = tk.Primary
			}
			renderRowIconBox(ctx, tk, ic, icColor)
		}

		ui.Column(ctx).Gap(3).Grow(1).MinWidth(0).Children(func() {
			ui.Row(ctx).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(ctx, mygoui.SingleLineText(entryTitle(e))).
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

			metaParts := []string{contentTypeLabel(e)}
			if e.Type == clipboardhistory.EntryImage && e.Width > 0 && e.Height > 0 {
				metaParts = append(metaParts, fmt.Sprintf("%dx%d", e.Width, e.Height))
			}
			metaParts = append(metaParts, mygoui.FormatTimestamp(e.CreatedAt))
			if src := strings.TrimSpace(e.Source); src != "" {
				metaParts = append(metaParts, src)
			}
			ui.Text(ctx, mygoui.SingleLineText(strings.Join(metaParts, " · "))).
				FontSize(11).
				TextColor(tk.TextSecondary).
				SingleLine()
		})
	})
}

func renderRowIconBox(ctx *ui.Context, tk *theme.Tokens, ic *ui.SVG, icColor ui.Color) {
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
						Icon:        lucide.Clipboard(),
						Title:       "选择一条剪贴板记录查看详情",
						Description: "双击左侧条目可快速复制内容，支持图片贴图与 OCR 识别",
					})
				})
				return
			}

			isImg := sel.Type == clipboardhistory.EntryImage

			layout.ScrollArea(ctx, layout.ScrollAreaProps{Direction: layout.Vertical}, func() {
				ui.Column(ctx).Gap(12).Padding(0, 6, 12, 0).FillWidth().Children(func() {
					// Detail header
					ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
						ui.Column(ctx).Gap(3).Grow(1).MinWidth(0).Children(func() {
							ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
								tagColor := display.TagBlue
								if isImg {
									tagColor = display.TagCyan
								}
								display.Tag(ctx, contentTypeLabel(sel), display.TagProps{
									Color: tagColor,
									Size:  theme.Small,
								}).Shrink(0)
								ui.Text(ctx, mygoui.SingleLineText(entryTitle(sel))).
									FontSize(15).
									FontWeight(700).
									TextColor(tk.Text).
									Grow(1).
									MinWidth(0).
									SingleLine()
							})
							sub := fmt.Sprintf("%s · %s", mygoui.FormatTimestamp(sel.CreatedAt), nonEmpty(sel.Source, "clipboard"))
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

					// Action bar
					ui.Row(ctx).Gap(8).Wrap().AlignSelf(ui.Stretch).Shrink(0).Children(func() {
						copyLabel := "复制文本"
						if isImg {
							copyLabel = "复制图片"
						}
						if iconButton(ctx, lucide.Copy(), copyLabel, action.Primary, theme.Small, false, false).Clicked() {
							c.copySelected()
						}
						pinLabel := "置顶"
						if sel.Pinned {
							pinLabel = "取消置顶"
						}
						if iconButton(ctx, lucide.Pin(), pinLabel, action.Default, theme.Small, false, false).Clicked() {
							c.toggleSelectedPin()
						}
						if isImg {
							if iconButton(ctx, lucide.Pin(), "贴图", action.Default, theme.Small, false, false).Clicked() {
								c.pinSelectedImage()
							}
							if iconButton(ctx, lucide.Image(), "加入截图历史", action.Default, theme.Small, false, false).Clicked() {
								c.addSelectedImageToCapture()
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

					// Text or Image preview
					if isImg {
						ui.Column(ctx).
							Padding(12).
							Gap(8).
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
										Height(250).
										Radius(tk.BorderRadius)
								} else {
									hint := nonEmpty(snap.previewHint, "正在加载图片预览...")
									ui.Row(ctx).Height(140).Center().Gap(8).FillWidth().Children(func() {
										ui.Icon(ctx, lucide.Image()).FontSize(18).TextColor(tk.TextTertiary)
										ui.Text(ctx, hint).FontSize(12.5).TextColor(tk.TextSecondary).SingleLine()
									})
								}
								caption := fmt.Sprintf("%d × %d · %s", sel.Width, sel.Height, mygoui.FormatBytes(sel.Bytes))
								ui.Text(ctx, caption).FontSize(11.5).TextColor(tk.TextSecondary).SingleLine()
							})
					} else {
						mygoui.SectionCard(ctx, "完整文本内容", "", func() {
							txt := sel.Text
							field.TextArea(ctx, &txt, field.TextAreaProps{
								Placeholder: "剪贴板文本内容",
								MinRows:     8,
								MaxRows:     14,
							}).ReadOnly(true)
						})
					}

					// OCR result panel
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
							"OCR 文本输出",
							4,
							8,
						)
					}

					// QR result panel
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
							"二维码内容输出",
							2,
							5,
						)
					}

					// Metadata card
					sizeStr := fmt.Sprintf("%d 字符 · %s", utf8.RuneCountInString(sel.Text), mygoui.FormatBytes(int64(len(sel.Text))))
					pathStr := nonEmpty(snap.status.Path, "-")
					if isImg {
						sizeStr = fmt.Sprintf("%d × %d · %s", sel.Width, sel.Height, mygoui.FormatBytes(sel.Bytes))
						pathStr = nonEmpty(sel.ImagePath, "-")
					}
					mygoui.SectionCard(ctx, "记录信息", "", func() {
						ui.Column(ctx).Gap(6).FillWidth().Children(func() {
							mygoui.MetaRow(ctx, "内容类型", contentTypeLabel(sel))
							mygoui.MetaRow(ctx, "来源", nonEmpty(sel.Source, "-"))
							mygoui.MetaRow(ctx, "尺寸/长度", sizeStr)
							mygoui.MetaRow(ctx, "创建时间", mygoui.FormatTimestamp(sel.CreatedAt))
							mygoui.MetaRow(ctx, "存储位置", pathStr)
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

// Refresh reloads clipboard entries and status from the backend service.
func (c *controller) Refresh() {
	if c.closed.Load() {
		return
	}
	c.mu.Lock()
	kind := c.kindFilter
	query := strings.TrimSpace(c.query)
	prevSelectedID := c.selectedID
	svc := c.deps.Clipboard
	c.mu.Unlock()

	var (
		all    []clipboardhistory.Entry
		status clipboardhistory.Status
	)
	if svc != nil {
		status = svc.Status()
		all = svc.List(query, 500)
	}

	filtered := filterEntries(all, kind)

	var nextSel clipboardhistory.Entry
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
	isImg := nextSel.ID != "" && nextSel.Type == clipboardhistory.EntryImage
	var needPreview bool

	c.mu.Lock()
	c.status = status
	c.entries = filtered
	c.selectedID = nextSel.ID
	if nextSel.ID == "" {
		c.previewBmp = nil
		c.previewHint = ""
		c.resetResultPanelsLocked()
	} else {
		if selectionChanged {
			c.resetResultPanelsLocked()
		}
		if !isImg {
			c.previewBmp = nil
			c.previewHint = ""
		} else if selectionChanged || c.previewBmp == nil {
			needPreview = true
		}
	}
	c.mu.Unlock()

	if selectionChanged {
		c.disarmDelete()
	}
	if needPreview {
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

func (c *controller) setKindFilter(kind string) {
	c.mu.Lock()
	if c.kindFilter == kind {
		c.mu.Unlock()
		return
	}
	c.kindFilter = kind
	c.mu.Unlock()
	c.Refresh()
}

func (c *controller) selectEntry(sel clipboardhistory.Entry) {
	c.mu.Lock()
	changed := c.selectedID != sel.ID
	c.selectedID = sel.ID
	if changed {
		c.resetResultPanelsLocked()
	}
	isImg := sel.ID != "" && sel.Type == clipboardhistory.EntryImage
	if !isImg {
		c.previewBmp = nil
		c.previewHint = ""
	}
	needPreview := isImg && (changed || c.previewBmp == nil)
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
	if id == "" || c.deps.Clipboard == nil {
		c.mu.Lock()
		c.previewBmp = nil
		c.previewHint = "图片预览不可用"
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
	svc := c.deps.Clipboard
	c.previewBmp = nil
	c.previewHint = "正在加载图片预览..."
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
			c.applyPreviewIfCurrent(seq, id, nil, "无法读取图片预览")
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

func (c *controller) currentSelected() clipboardhistory.Entry {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		if e.ID == c.selectedID {
			return e
		}
	}
	return clipboardhistory.Entry{}
}

func (c *controller) collectCurrentClipboard() {
	if c.deps.Clipboard == nil {
		c.toasts.Warning(c.window(), "剪贴板服务不可用")
		return
	}
	c.mu.Lock()
	if c.collectBusy {
		c.mu.Unlock()
		return
	}
	c.collectBusy = true
	c.mu.Unlock()
	c.invalidate()

	go func() {
		res := c.deps.Clipboard.CollectCurrentEntry("clipboard_center")
		c.mu.Lock()
		c.collectBusy = false
		c.mu.Unlock()
		if c.closed.Load() {
			return
		}
		if res.OK {
			c.toasts.Success(c.window(), nonEmpty(res.Message, "已采集当前剪贴板内容"))
		} else {
			c.toasts.Warning(c.window(), nonEmpty(res.Message, "当前剪贴板无新内容"))
		}
		c.Refresh()
	}()
}

func (c *controller) copySelected() {
	c.copyEntry(c.currentSelected())
}

func (c *controller) copyEntry(entry clipboardhistory.Entry) {
	if entry.ID == "" {
		return
	}
	if entry.Type == clipboardhistory.EntryImage {
		if c.deps.Clipboard == nil {
			c.toasts.Warning(c.window(), "剪贴板服务不可用")
			return
		}
		go func() {
			res := c.deps.Clipboard.CopyImage(entry.ID)
			if c.closed.Load() {
				return
			}
			if res.OK {
				c.toasts.Success(c.window(), "图片已复制到剪贴板")
			} else {
				c.toasts.Error(c.window(), nonEmpty(res.Message, "复制图片失败"))
			}
		}()
		return
	}
	if c.copyText(entry.Text) {
		c.toasts.Success(c.window(), "文本已复制到剪贴板")
	} else {
		c.toasts.Error(c.window(), "复制文本失败")
	}
}

func (c *controller) toggleSelectedPin() {
	sel := c.currentSelected()
	if sel.ID == "" || c.deps.Clipboard == nil {
		return
	}
	nextPinned := !sel.Pinned
	c.deps.Clipboard.TogglePin(sel.ID)
	if nextPinned {
		c.toasts.Success(c.window(), "已置顶记录")
	} else {
		c.toasts.Info(c.window(), "已取消置顶")
	}
	c.Refresh()
}

func (c *controller) pinSelectedImage() {
	sel := c.currentSelected()
	if sel.ID == "" || sel.Type != clipboardhistory.EntryImage {
		return
	}
	if c.deps.Pinned == nil {
		c.toasts.Warning(c.window(), "贴图服务不可用")
		return
	}
	go func() {
		res := c.deps.Pinned.OpenClipboardImage(sel.ID)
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

func (c *controller) addSelectedImageToCapture() {
	sel := c.currentSelected()
	if sel.ID == "" || sel.Type != clipboardhistory.EntryImage || c.deps.Clipboard == nil {
		return
	}
	go func() {
		status := c.deps.Clipboard.AddImageToCapture(sel.ID)
		if c.closed.Load() {
			return
		}
		if status.LastCaptureError != "" {
			c.toasts.Error(c.window(), "加入截图历史失败："+status.LastCaptureError)
		} else {
			c.toasts.Success(c.window(), "已加入截图历史")
		}
	}()
}

func (c *controller) runOCRForSelected() {
	sel := c.currentSelected()
	if sel.ID == "" || sel.Type != clipboardhistory.EntryImage {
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
		res := c.deps.OCR.RecognizeClipboardImage(sel.ID)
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
	if sel.ID == "" || sel.Type != clipboardhistory.EntryImage || c.deps.Clipboard == nil {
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
		res := c.deps.Clipboard.DecodeImageQRCode(sel.ID)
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

func (c *controller) handleClearUnpinnedClick() {
	if c.deps.Clipboard == nil {
		c.toasts.Error(c.window(), "剪贴板历史服务不可用")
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
		c.toasts.Warning(c.window(), "再次点击“确认清空”将删除所有未置顶记录")
		c.invalidate()
		return
	}
	c.mu.Unlock()

	c.disarmClear()
	c.deps.Clipboard.ClearUnpinned()
	c.bitmaps.Clear()
	c.toasts.Success(c.window(), "已清空所有未置顶剪贴板记录")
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
	if sel.ID == "" || c.deps.Clipboard == nil {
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
		c.toasts.Warning(c.window(), "再次点击“确认删除”以移除该记录")
		c.invalidate()
		return
	}
	c.mu.Unlock()

	c.disarmDelete()
	c.deps.Clipboard.Delete(sel.ID)
	c.toasts.Success(c.window(), "已删除记录")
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

func kindFilterIndex(kind string) int {
	for i, k := range kindFilterOrder {
		if k == kind {
			return i
		}
	}
	return 0
}

func filterEntries(entries []clipboardhistory.Entry, kind string) []clipboardhistory.Entry {
	switch kind {
	case kindText:
		out := make([]clipboardhistory.Entry, 0, len(entries))
		for _, e := range entries {
			if e.Type != clipboardhistory.EntryImage {
				out = append(out, e)
			}
		}
		return out
	case kindImage:
		out := make([]clipboardhistory.Entry, 0, len(entries))
		for _, e := range entries {
			if e.Type == clipboardhistory.EntryImage {
				out = append(out, e)
			}
		}
		return out
	case kindPinned:
		out := make([]clipboardhistory.Entry, 0, len(entries))
		for _, e := range entries {
			if e.Pinned {
				out = append(out, e)
			}
		}
		return out
	default:
		return entries
	}
}

func contentTypeLabel(e clipboardhistory.Entry) string {
	if e.Type == clipboardhistory.EntryImage {
		return "图片"
	}
	switch strings.ToLower(strings.TrimSpace(e.ContentType)) {
	case "command":
		return "命令"
	case "code":
		return "代码"
	case "json":
		return "JSON"
	case "path":
		return "路径"
	case "sql":
		return "SQL"
	case "url":
		return "URL"
	case "image":
		return "图片"
	default:
		return "文本"
	}
}

func entryTitle(e clipboardhistory.Entry) string {
	if s := strings.TrimSpace(e.Summary); s != "" {
		return mygoui.SingleLineText(s)
	}
	if e.Type == clipboardhistory.EntryImage {
		if e.Width > 0 && e.Height > 0 {
			return fmt.Sprintf("剪贴板图片 %dx%d", e.Width, e.Height)
		}
		return "剪贴板图片"
	}
	if s := mygoui.SingleLineText(e.Text); s != "" {
		return s
	}
	return "剪贴板记录"
}

func nonEmpty(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}

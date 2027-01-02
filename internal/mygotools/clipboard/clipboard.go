package clipboardui

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"fancun/internal/clipboardhistory"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/syntax"
)

const (
	kindAll    = "all"
	kindText   = "text"
	kindImage  = "image"
	kindPinned = "pinned"

	previewModeSource   = 0
	previewModeMarkdown = 1

	confirmWindow    = 3500 * time.Millisecond
	bitmapCacheLimit = 12
	thumbCacheLimit  = 64
	previewMaxSide   = 1280
	thumbMaxSide     = 96
)

var kindFilterOrder = []string{kindAll, kindText, kindImage, kindPinned}
var kindFilterLabels = []string{"全部", "文本", "图片", "置顶"}

// Deps holds backend services and callbacks for the Clipboard History Center window.
type Deps struct {
	Clipboard *clipboardhistory.Service
	Pinned    *pinnedimage.Service
	OCR       *ocr.Service
	CopyText  func(string) bool
}

// NewView constructs the retained mygo 1.0 view for the Clipboard History Center.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	c := newController(deps)
	c.Refresh()

	if deps.Clipboard != nil {
		unsub := clipboardhistory.RegisterChangeHandlerWithCleanup(deps.Clipboard, func() {
			if !c.closed.Load() {
				c.Refresh()
			}
		})
		c.mu.Lock()
		c.unsubChange = unsub
		c.mu.Unlock()
	}

	return ui.View(c.buildView), c.bindWindow, c.Refresh, c.cleanup
}

type viewSnapshot struct {
	query         string
	kindFilter    string
	status        clipboardhistory.Status
	entries       []clipboardhistory.Entry
	selected      clipboardhistory.Entry
	previewBmp    *ui.Bitmap
	previewHint   string
	previewMode   int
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
	deps       Deps
	closed     atomic.Bool
	bitmaps    *mygoui.BitmapCache
	thumbCache *mygoui.BitmapCache
	toasts     mygoui.ToastQueue

	mu            sync.Mutex
	win           *mygo.Window
	uiCtx         *ui.Context
	unsubChange   func()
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

	// Retained mygo 1.0 signals (mutated only on UI thread or while unmounted).
	querySig          *ui.Signal[string]
	kindIdxSig        *ui.Signal[int]
	splitWidthSig     *ui.Signal[float32]
	statusSig         *ui.Signal[clipboardhistory.Status]
	watcherRunningSig *ui.Signal[bool]
	entriesSig        *ui.Signal[[]clipboardhistory.Entry]
	selectedIDSig     *ui.Signal[string]
	selectedEntrySig  *ui.Signal[clipboardhistory.Entry]
	previewBmpSig     *ui.Signal[ui.ImageSource]
	previewHintSig    *ui.Signal[string]
	previewModeSig    *ui.Signal[int]
	previewTextSig    *ui.Signal[string]
	jsonFormattedSig  *ui.Signal[bool]
	collectBusySig    *ui.Signal[bool]
	clearArmedSig     *ui.Signal[bool]
	deleteArmedIDSig  *ui.Signal[string]
	ocrRunningSig     *ui.Signal[bool]
	showOCRPanelSig   *ui.Signal[bool]
	ocrMetaSig        *ui.Signal[string]
	ocrTextSig        *ui.Signal[string]
	hasOCRTextSig     *ui.Signal[bool]
	qrRunningSig      *ui.Signal[bool]
	showQRPanelSig    *ui.Signal[bool]
	qrMetaSig         *ui.Signal[string]
	qrTextSig         *ui.Signal[string]
	hasQRTextSig      *ui.Signal[bool]

	// Retained read-only code/text preview editor and markdown options.
	previewBuf    *editor.Buffer
	previewEditor *editor.State
	mdOpts        *markdown.Options

	lastSyncedEditorID   string
	lastSyncedEditorText string
	lastSyncedFormatted  bool
}

func newController(deps Deps) *controller {
	buf := editor.NewBuffer("")
	ed := &editor.State{
		Buffer:          buf,
		ReadOnly:        true,
		SoftWrap:        true,
		LineNumbers:     editor.LineNumbersOn,
		GutterDigits:    2,
		NoStickyScroll:  true,
		NoActiveLine:    true,
		NoScrollPastEnd: true,
		Font: editor.Font{
			Family: mygoui.MonoFont,
			Size:   12.5,
		},
	}
	return &controller{
		deps:              deps,
		bitmaps:           mygoui.NewBitmapCache(bitmapCacheLimit),
		thumbCache:        mygoui.NewBitmapCache(thumbCacheLimit),
		kindFilter:        kindAll,
		querySig:          ui.NewSignal(""),
		kindIdxSig:        ui.NewSignal(0),
		splitWidthSig:     ui.NewSignal[float32](330),
		statusSig:         ui.NewSignalFunc(clipboardhistory.Status{}, nil),
		watcherRunningSig: ui.NewSignal(false),
		entriesSig:        ui.NewSignalFunc([]clipboardhistory.Entry(nil), nil),
		selectedIDSig:     ui.NewSignal(""),
		selectedEntrySig:  ui.NewSignalFunc(clipboardhistory.Entry{}, nil),
		previewBmpSig:     ui.NewSignalFunc[ui.ImageSource](nil, nil),
		previewHintSig:    ui.NewSignal(""),
		previewModeSig:    ui.NewSignal(previewModeSource),
		previewTextSig:    ui.NewSignal(""),
		jsonFormattedSig:  ui.NewSignal(false),
		collectBusySig:    ui.NewSignal(false),
		clearArmedSig:     ui.NewSignal(false),
		deleteArmedIDSig:  ui.NewSignal(""),
		ocrRunningSig:     ui.NewSignal(false),
		showOCRPanelSig:   ui.NewSignal(false),
		ocrMetaSig:        ui.NewSignal(""),
		ocrTextSig:        ui.NewSignal(""),
		hasOCRTextSig:     ui.NewSignal(false),
		qrRunningSig:      ui.NewSignal(false),
		showQRPanelSig:    ui.NewSignal(false),
		qrMetaSig:         ui.NewSignal(""),
		qrTextSig:         ui.NewSignal(""),
		hasQRTextSig:      ui.NewSignal(false),
		previewBuf:        buf,
		previewEditor:     ed,
		mdOpts: &markdown.Options{
			PreserveLineBreaks: true,
		},
	}
}

func (c *controller) bindWindow(win *mygo.Window) {
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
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

func (c *controller) attachUI(ctx *ui.Context) {
	c.mu.Lock()
	c.uiCtx = ctx
	c.mu.Unlock()
}

func (c *controller) detachUI(ctx *ui.Context) {
	c.mu.Lock()
	if c.uiCtx == ctx {
		c.uiCtx = nil
	}
	c.mu.Unlock()
}

// runOnUI marshals signal updates onto the mounted ui.Context via c.Post,
// or executes inline when unmounted (e.g., deterministic non-UI controller tests).
func (c *controller) runOnUI(fn func()) {
	if c.closed.Load() {
		return
	}
	c.mu.Lock()
	ctx := c.uiCtx
	c.mu.Unlock()
	if ctx != nil {
		ctx.Post(func() {
			if !c.closed.Load() {
				fn()
			}
		})
		return
	}
	fn()
}

func (c *controller) cleanup() {
	if !c.closed.CompareAndSwap(false, true) {
		return
	}
	c.mu.Lock()
	unsub := c.unsubChange
	c.unsubChange = nil
	if c.clearTimer != nil {
		c.clearTimer.Stop()
		c.clearTimer = nil
	}
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
		c.deleteTimer = nil
	}
	c.win = nil
	c.uiCtx = nil
	c.entries = nil
	c.previewBmp = nil
	c.clearArmed = false
	c.deleteArmedID = ""
	c.mu.Unlock()

	if unsub != nil {
		unsub()
	}
	c.bitmaps.Clear()
	c.thumbCache.Clear()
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
		previewMode:   c.previewModeSig.Peek(),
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

func (c *controller) buildView() {
	ctx := ui.Current()
	c.attachUI(ctx)
	ui.OnCleanup(func() {
		c.detachUI(ctx)
	})

	mygoui.ApplyPreset(mygoui.PresetClipboard)
	c.toasts.Bind()
	ui.ToastViewport(func(v ui.Element) {
		v.Style(s.AlignSelf(s.End), s.Margin(s.AutoMargin, 16, 16, 0))
	})

	// Follow ui.List clicks, keyboard navigation, and programmatic selection updates.
	ui.Watch(c.selectedIDSig.Get, func(id, prev string) {
		c.onSelectedIDChanged(id, prev)
	})

	busyMemo := ui.NewMemo(func() bool {
		return c.collectBusySig.Get() || c.ocrRunningSig.Get() || c.qrRunningSig.Get()
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
	).Children(func() {
		// Page Header
		mygoui.PageHeader("剪贴板历史", "本地文本与图片时间线 · 置顶复用", func() {
			ui.Show(c.watcherRunningSig, func() {
				ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					mygoui.PulseDot(s.Palette.Success, c.watcherRunningSig)
					ui.Text("实时监听").Style(
						s.FontSize(11.5),
						s.FontWeight(s.Medium),
						s.TextColor(s.Palette.TextMuted),
						s.NoWrap(true),
					)
				})
			})

			ui.Show(c.collectBusySig, func() {
				mygoui.Button("采集中...", mygoui.ButtonProps{
					Variant:  mygoui.BtnPrimary,
					Size:     mygoui.SizeSmall,
					Icon:     lucide.ClipboardCopy(),
					Disabled: true,
				})
			}, func() {
				mygoui.Button("采集当前剪贴板", mygoui.ButtonProps{
					Variant:  mygoui.BtnPrimary,
					Size:     mygoui.SizeSmall,
					Icon:     lucide.ClipboardCopy(),
					Disabled: c.deps.Clipboard == nil,
					OnClick:  c.collectCurrentClipboard,
				})
			})

			mygoui.Button("刷新", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeSmall,
				Icon:    lucide.RefreshCw(),
				OnClick: func() {
					c.Refresh()
					c.toasts.Info(c.window(), "已刷新剪贴板历史")
				},
			})

			ui.Show(c.clearArmedSig, func() {
				mygoui.Button("确认清空", mygoui.ButtonProps{
					Variant: mygoui.BtnDanger,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Trash2(),
					OnClick: c.handleClearUnpinnedClick,
				})
			}, func() {
				mygoui.Button("清空历史", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Trash2(),
					OnClick: c.handleClearUnpinnedClick,
				})
			})
		})

		mygoui.ShimmerBar(busyMemo, s.Palette.Accent)

		// Stats Row
		ui.Row().Style(
			s.Padding(10, 18),
			s.Gap(10),
			s.Align(s.Stretch),
			s.Background(s.Palette.Background),
			s.NoShrink(true),
		).Children(func() {
			mygoui.StatCard("记录总数", func() string {
				return fmt.Sprintf("%d 条", c.statusSig.Get().Count)
			})
			mygoui.StatCard("已置顶", func() string {
				return fmt.Sprintf("%d 条", c.statusSig.Get().PinnedCount)
			})
			mygoui.StatCard("图片记录", func() string {
				return fmt.Sprintf("%d 张", c.statusSig.Get().ImageCount)
			})
			mygoui.StatCard("监听状态", func() string {
				if c.watcherRunningSig.Get() {
					return "监听中"
				}
				return "监听暂停"
			})
		})
		mygoui.DividerH()

		// Search & Filter Toolbar
		ui.Row().Style(
			s.Padding(10, 18),
			s.Gap(10),
			s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.NoShrink(true),
		).Children(func() {
			ui.SearchField(c.querySig).
				Placeholder("搜索剪贴板文本、JSON、URL、命令或路径...").
				OnChange(func() {
					c.setQuery(c.querySig.Peek())
				}).
				OnSubmit(func() {
					c.setQuery(c.querySig.Peek())
				}).
				Label("clipboard-search").
				Style(s.Grow(1), s.Basis(0), s.MinWidth(180))

			ui.Segmented(c.kindIdxSig, kindFilterLabels...).
				Label("类型筛选").
				OnChange(func() {
					idx := c.kindIdxSig.Peek()
					if idx >= 0 && idx < len(kindFilterOrder) {
						c.setKindFilter(kindFilterOrder[idx])
					}
				}).
				Style(s.NoShrink(true))
		})
		mygoui.DividerH()

		// Resizable Split Workspace
		ui.Split(c.splitWidthSig, c.buildLeftPane, c.buildRightPane).
			Limits(ui.SplitLimits{FirstMin: 240, FirstMax: 520, SecondMin: 360}).
			Reset(330).
			Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	})
}

func (c *controller) buildLeftPane() {
	hasEntries := ui.NewMemo(func() bool {
		return len(c.entriesSig.Get()) > 0
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.MinHeight(0),
		s.Background(s.Palette.Background),
		s.Padding(10, 10, 10, 12),
		s.Gap(8),
		s.Overflow(s.Clip),
	).Children(func() {
		// Pane Header
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Padding(0, 4), s.NoShrink(true)).Children(func() {
			ui.Text("历史记录").Style(
				s.FontSize(12.5),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.Grow(1),
				s.NoWrap(true),
			)
			ui.Row().Style(
				s.Padding(2, 7),
				s.Radius(5),
				s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(255, 255, 255, 0.08))),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.NoShrink(true),
			).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("%d", len(c.entriesSig.Get()))
				}).Style(
					s.Font(mygoui.MonoFont),
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
				)
			})
		})

		ui.Show(hasEntries, func() {
			ui.List(c.entriesSig, func(e clipboardhistory.Entry) string { return e.ID }, func(e clipboardhistory.Entry, r ui.ListRow) {
				c.buildListRow(e, r)
			}).
				RowHeight(58).
				Select(c.selectedIDSig).
				OnActivate(func(e clipboardhistory.Entry) {
					c.copyEntry(e)
				}).
				RowLabel(func(e clipboardhistory.Entry) string { return entryTitle(e) }).
				SelectionColor(s.Palette.Accent.Alpha(0.12)).
				SelectionTextColor(s.Palette.Text).
				Label("剪贴板历史列表").
				Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		}, func() {
			mygoui.EmptyState(
				lucide.Clipboard(),
				"没有匹配的剪贴板记录",
				"切换筛选条件或复制新的文本与图片",
				nil,
			)
		})
	})
}

func (c *controller) buildListRow(e clipboardhistory.Entry, r ui.ListRow) {
	var thumbSig *ui.Signal[ui.ImageSource]
	if e.Type == clipboardhistory.EntryImage {
		if cached, ok := c.thumbCache.Get(e.ID); ok && cached != nil {
			thumbSig = ui.NewSignalFunc[ui.ImageSource](cached, nil)
		} else {
			thumbSig = ui.NewSignalFunc[ui.ImageSource](nil, nil)
			var cancelled atomic.Bool
			ui.OnCleanup(func() {
				cancelled.Store(true)
			})
			c.loadThumbnailAsync(e, thumbSig, &cancelled)
		}
	}

	metaParts := []string{contentTypeLabel(e)}
	if e.Type == clipboardhistory.EntryImage && e.Width > 0 && e.Height > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%dx%d", e.Width, e.Height))
	}
	metaParts = append(metaParts, mygoui.FormatTimestamp(e.CreatedAt))
	if src := strings.TrimSpace(e.Source); src != "" {
		metaParts = append(metaParts, src)
	}
	metaLine := mygoui.SingleLineText(strings.Join(metaParts, " · "))

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(54),
		s.Padding(6, 10, 6, 8),
		s.Gap(9),
		s.Align(s.Center),
		s.Radius(8),
		s.Cursor(s.CursorPointer),
		s.Dynamic(func() s.Attr {
			if r.Selected() {
				return s.Of(
					s.Background(s.Palette.Accent.Alpha(0.10)),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Accent.Alpha(0.38)),
				)
			}
			return s.Of(
				s.Background(s.Palette.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			)
		}),
	).Children(func() {
		ui.Show(r.Selected, func() {
			mygoui.AccentPill(s.Palette.Accent, 22)
		}, func() {
			ui.Box().Style(s.Width(3), s.Height(22), s.NoShrink(true))
		})

		if e.Type == clipboardhistory.EntryImage {
			ic := lucide.Image()
			icColor := s.Palette.Accent
			if e.Pinned {
				ic = lucide.Pin()
			}
			hasThumb := ui.NewMemo(func() bool {
				return thumbSig.Get() != nil
			})
			ui.Show(hasThumb, func() {
				ui.Image(thumbSig).Fit(ui.Cover).Style(
					s.Width(36),
					s.Height(36),
					s.Radius(6),
					s.Overflow(s.Clip),
					s.NoShrink(true),
				)
			}, func() {
				renderRowIconBox(ic, icColor)
			})
		} else {
			ic, icColor := entryRowIcon(e)
			renderRowIconBox(ic, icColor)
		}

		ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
				ui.Text(mygoui.SingleLineText(entryTitle(e))).Style(
					s.FontSize(12.5),
					s.FontWeight(s.Semibold),
					s.TextColor(s.Palette.Text),
					s.Grow(1),
					s.MinWidth(0),
					s.NoWrap(true),
					s.Ellipsis("…"),
				)
				if e.Pinned {
					mygoui.Tag("置顶", mygoui.TagPrimary)
				}
			})
			ui.Text(metaLine).Style(
				s.FontSize(11),
				s.TextColor(s.Palette.TextMuted),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
		})
	})
}

func entryRowIcon(e clipboardhistory.Entry) (*ui.SVG, s.Color) {
	if e.Pinned {
		return lucide.Pin(), s.Palette.Accent
	}
	switch strings.ToLower(strings.TrimSpace(e.ContentType)) {
	case "json":
		return lucide.Braces(), s.Palette.Accent
	case "sql":
		return lucide.Database(), s.Palette.Accent
	case "code":
		return lucide.Code2(), s.Palette.Accent
	case "url":
		return lucide.Link2(), s.Palette.Accent
	case "command":
		return lucide.Terminal(), s.Palette.TextMuted
	case "path":
		return lucide.Folder(), s.Palette.TextMuted
	default:
		return lucide.Clipboard(), s.Palette.TextMuted
	}
}

func renderRowIconBox(ic *ui.SVG, icColor s.Color) {
	ui.Row().Style(
		s.Width(36),
		s.Height(36),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Radius(6),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.NoShrink(true),
	).Children(func() {
		ui.Icon(ic).Style(s.Width(16), s.Height(16), s.TextColor(icColor))
	})
}

func (c *controller) buildRightPane() {
	hasSelection := ui.NewMemo(func() bool {
		return c.selectedEntrySig.Get().ID != ""
	})
	isImgMemo := ui.NewMemo(func() bool {
		return c.selectedEntrySig.Get().Type == clipboardhistory.EntryImage
	})
	isPinnedMemo := ui.NewMemo(func() bool {
		return c.selectedEntrySig.Get().Pinned
	})
	deleteArmedMemo := ui.NewMemo(func() bool {
		sel := c.selectedEntrySig.Get()
		return sel.ID != "" && c.deleteArmedIDSig.Get() == sel.ID
	})
	hasPreviewBmp := ui.NewMemo(func() bool {
		return c.previewBmpSig.Get() != nil
	})
	isMarkdownMode := ui.NewMemo(func() bool {
		return c.previewModeSig.Get() == previewModeMarkdown
	})
	looksMarkdownMemo := ui.NewMemo(func() bool {
		sel := c.selectedEntrySig.Get()
		return sel.Type != clipboardhistory.EntryImage && looksLikeMarkdown(sel.Text)
	})
	looksJSONMemo := ui.NewMemo(func() bool {
		sel := c.selectedEntrySig.Get()
		return sel.Type != clipboardhistory.EntryImage && (sel.ContentType == "json" || mygoui.LooksLikeJSON(sel.Text))
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.MinWidth(0),
		s.MinHeight(0),
		s.Background(s.Palette.Surface),
		s.Padding(14, 18),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.Show(hasSelection, func() {
			ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Gap(12), s.Padding(0, 6, 12, 0), s.Width(s.Fill)).Children(func() {
					// Detail Header
					ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
						ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
								ui.Dynamic(func() {
									sel := c.selectedEntrySig.Get()
									col := mygoui.TagBlue
									if sel.Type == clipboardhistory.EntryImage {
										col = mygoui.TagCyan
									} else if sel.ContentType == "json" || sel.ContentType == "sql" || sel.ContentType == "code" {
										col = mygoui.TagPurple
									}
									mygoui.Tag(contentTypeLabel(sel), col)
								})
								ui.Text(func() string {
									return mygoui.SingleLineText(entryTitle(c.selectedEntrySig.Get()))
								}).Style(
									s.FontSize(15),
									s.FontWeight(s.Bold),
									s.TextColor(s.Palette.Text),
									s.Grow(1),
									s.MinWidth(0),
									s.NoWrap(true),
									s.Ellipsis("…"),
								)
							})
							ui.Text(func() string {
								sel := c.selectedEntrySig.Get()
								return mygoui.SingleLineText(fmt.Sprintf("%s · %s", mygoui.FormatTimestamp(sel.CreatedAt), nonEmpty(sel.Source, "clipboard")))
							}).Style(
								s.FontSize(12),
								s.TextColor(s.Palette.TextMuted),
								s.NoWrap(true),
								s.Ellipsis("…"),
							)
						})

						ui.Show(isPinnedMemo, func() {
							mygoui.Tag("已置顶", mygoui.TagPrimary, lucide.Pin())
						}, func() {
							mygoui.Tag("未置顶", mygoui.TagDefault)
						})
					})

					// Action Bar
					ui.Row().Style(s.Gap(8), s.Wrap(true), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
						ui.Show(isImgMemo, func() {
							mygoui.Button("复制图片", mygoui.ButtonProps{
								Variant: mygoui.BtnPrimary,
								Size:    mygoui.SizeSmall,
								Icon:    lucide.Copy(),
								OnClick: c.copySelected,
							})
						}, func() {
							mygoui.Button("复制文本", mygoui.ButtonProps{
								Variant: mygoui.BtnPrimary,
								Size:    mygoui.SizeSmall,
								Icon:    lucide.Copy(),
								OnClick: c.copySelected,
							})
						})

						ui.Show(isPinnedMemo, func() {
							mygoui.Button("取消置顶", mygoui.ButtonProps{
								Variant: mygoui.BtnDefault,
								Size:    mygoui.SizeSmall,
								Icon:    lucide.Pin(),
								OnClick: c.toggleSelectedPin,
							})
						}, func() {
							mygoui.Button("置顶", mygoui.ButtonProps{
								Variant: mygoui.BtnDefault,
								Size:    mygoui.SizeSmall,
								Icon:    lucide.Pin(),
								OnClick: c.toggleSelectedPin,
							})
						})

						ui.Show(isImgMemo, func() {
							mygoui.Button("贴图", mygoui.ButtonProps{
								Variant: mygoui.BtnDefault,
								Size:    mygoui.SizeSmall,
								Icon:    lucide.Pin(),
								OnClick: c.pinSelectedImage,
							})
							mygoui.Button("加入截图历史", mygoui.ButtonProps{
								Variant: mygoui.BtnDefault,
								Size:    mygoui.SizeSmall,
								Icon:    lucide.Image(),
								OnClick: c.addSelectedImageToCapture,
							})
							ui.Show(c.ocrRunningSig, func() {
								mygoui.Button("OCR 中...", mygoui.ButtonProps{
									Variant:  mygoui.BtnFilled,
									Size:     mygoui.SizeSmall,
									Icon:     lucide.ScanText(),
									Disabled: true,
								})
							}, func() {
								mygoui.Button("OCR 识别", mygoui.ButtonProps{
									Variant: mygoui.BtnFilled,
									Size:    mygoui.SizeSmall,
									Icon:    lucide.ScanText(),
									OnClick: c.runOCRForSelected,
								})
							})
							ui.Show(c.qrRunningSig, func() {
								mygoui.Button("识别中...", mygoui.ButtonProps{
									Variant:  mygoui.BtnFilled,
									Size:     mygoui.SizeSmall,
									Icon:     lucide.QrCode(),
									Disabled: true,
								})
							}, func() {
								mygoui.Button("二维码识别", mygoui.ButtonProps{
									Variant: mygoui.BtnFilled,
									Size:    mygoui.SizeSmall,
									Icon:    lucide.QrCode(),
									OnClick: c.runQRForSelected,
								})
							})
						})

						ui.Show(deleteArmedMemo, func() {
							mygoui.Button("确认删除", mygoui.ButtonProps{
								Variant: mygoui.BtnDanger,
								Size:    mygoui.SizeSmall,
								Icon:    lucide.Trash2(),
								OnClick: c.handleDeleteSelectedClick,
							})
						}, func() {
							mygoui.Button("删除", mygoui.ButtonProps{
								Variant: mygoui.BtnDefault,
								Size:    mygoui.SizeSmall,
								Icon:    lucide.Trash2(),
								OnClick: c.handleDeleteSelectedClick,
							})
						})
					})

					// Image or Text Preview
					ui.Show(isImgMemo, func() {
						ui.Column().Style(
							s.Padding(12),
							s.Gap(8),
							s.Radius(10),
							s.Background(s.Palette.Background),
							s.BorderWidth(1),
							s.BorderColor(s.Palette.Border),
							s.AlignSelf(s.Stretch),
							s.NoShrink(true),
						).Children(func() {
							ui.Show(hasPreviewBmp, func() {
								ui.Image(c.previewBmpSig).Fit(ui.Contain).Style(
									s.Width(s.Fill),
									s.Height(260),
									s.Radius(6),
								)
							}, func() {
								ui.Row().Style(
									s.Height(150),
									s.Width(s.Fill),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.Gap(8),
								).Children(func() {
									mygoui.Spinner(16, s.Palette.Accent)
									ui.Text(func() string {
										return nonEmpty(c.previewHintSig.Get(), "正在加载图片预览...")
									}).Style(s.FontSize(12.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
								})
							})
							ui.Text(func() string {
								sel := c.selectedEntrySig.Get()
								return fmt.Sprintf("%d × %d · %s", sel.Width, sel.Height, mygoui.FormatBytes(sel.Bytes))
							}).Style(s.Font(mygoui.MonoFont), s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
						})
					}, func() {
						// Text preview card with ui/editor.View (syntax highlighted) + ui/markdown.View toggle
						ui.Column().Style(
							s.Padding(14),
							s.Gap(10),
							s.Radius(10),
							s.Background(s.Palette.Surface),
							s.BorderWidth(1),
							s.BorderColor(s.Palette.Border),
							s.AlignSelf(s.Stretch),
							s.NoShrink(true),
						).Children(func() {
							ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
								ui.Text("完整文本内容").Style(
									s.FontSize(13.5),
									s.FontWeight(s.Semibold),
									s.TextColor(s.Palette.Text),
									s.NoWrap(true),
								)
								ui.Show(looksMarkdownMemo, func() {
									mygoui.Tag("Markdown", mygoui.TagInfo)
								})
								ui.Spacer()
								ui.Show(looksJSONMemo, func() {
									ui.Show(c.jsonFormattedSig, func() {
										mygoui.Button("原始文本", mygoui.ButtonProps{
											Variant: mygoui.BtnDefault,
											Size:    mygoui.SizeSmall,
											Icon:    lucide.Braces(),
											OnClick: c.toggleJSONFormat,
										})
									}, func() {
										mygoui.Button("格式化 JSON", mygoui.ButtonProps{
											Variant: mygoui.BtnDefault,
											Size:    mygoui.SizeSmall,
											Icon:    lucide.Braces(),
											OnClick: c.toggleJSONFormat,
										})
									})
								})
								ui.Segmented(c.previewModeSig, "源码", "Markdown").
									Label("预览模式").
									Style(s.NoShrink(true))
							})

							ui.Show(isMarkdownMode, func() {
								ui.ScrollView().Style(
									s.Width(s.Fill),
									s.Height(280),
									s.Padding(12, 14),
									s.Radius(6),
									s.Background(s.Palette.Background),
									s.BorderWidth(1),
									s.BorderColor(s.Palette.Border),
								).Children(func() {
									markdown.View(c.previewTextSig, c.mdOpts).Style(s.Width(s.Fill))
								})
							}, func() {
								editor.View(c.previewEditor).Style(
									s.Width(s.Fill),
									s.Height(280),
									s.Radius(6),
									s.BorderWidth(1),
									s.BorderColor(s.Palette.Border),
								)
							})
						})
					})

					// OCR Result Panel
					ui.Show(c.showOCRPanelSig, func() {
						c.buildResultCard(
							lucide.ScanText(),
							"OCR 识别结果",
							c.ocrRunningSig,
							c.ocrMetaSig,
							"复制 OCR 文本",
							c.hasOCRTextSig,
							c.copyOCRText,
							c.ocrTextSig,
							"OCR 文本输出",
						)
					})

					// QR Result Panel
					ui.Show(c.showQRPanelSig, func() {
						c.buildResultCard(
							lucide.QrCode(),
							"二维码识别",
							c.qrRunningSig,
							c.qrMetaSig,
							"复制二维码",
							c.hasQRTextSig,
							c.copyQRText,
							c.qrTextSig,
							"二维码内容输出",
						)
					})

					// Metadata Card
					mygoui.SectionCard("记录信息", "", func() {
						ui.Column().Style(s.Gap(6), s.Width(s.Fill)).Children(func() {
							mygoui.MetaRow("内容类型", func() string {
								return contentTypeLabel(c.selectedEntrySig.Get())
							})
							mygoui.MetaRow("来源", func() string {
								return nonEmpty(c.selectedEntrySig.Get().Source, "-")
							})
							mygoui.MetaRow("尺寸/长度", func() string {
								sel := c.selectedEntrySig.Get()
								if sel.Type == clipboardhistory.EntryImage {
									return fmt.Sprintf("%d × %d · %s", sel.Width, sel.Height, mygoui.FormatBytes(sel.Bytes))
								}
								return fmt.Sprintf("%d 字符 · %s", utf8.RuneCountInString(sel.Text), mygoui.FormatBytes(int64(len(sel.Text))))
							})
							mygoui.MetaRow("创建时间", func() string {
								return mygoui.FormatTimestamp(c.selectedEntrySig.Get().CreatedAt)
							})
							mygoui.MetaRow("存储位置", func() string {
								sel := c.selectedEntrySig.Get()
								if sel.Type == clipboardhistory.EntryImage {
									return nonEmpty(sel.ImagePath, "-")
								}
								return nonEmpty(c.statusSig.Get().Path, "-")
							})
							mygoui.MetaRow("内容签名", func() string {
								return nonEmpty(c.selectedEntrySig.Get().Signature, "-")
							})
						})
					})
				})
			})
		}, func() {
			mygoui.EmptyState(
				lucide.Clipboard(),
				"选择一条剪贴板记录查看详情",
				"双击或按 Enter 可快速复制内容，支持图片贴图与 OCR 识别",
				nil,
			)
		})
	})
}

func (c *controller) buildResultCard(
	ic *ui.SVG,
	title string,
	runningSig *ui.Signal[bool],
	metaSig *ui.Signal[string],
	copyLabel string,
	canCopySig *ui.Signal[bool],
	onCopy func(),
	textSig *ui.Signal[string],
	placeholder string,
) {
	ui.Column().Style(
		s.Padding(12),
		s.Gap(8),
		s.Radius(10),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Show(runningSig, func() {
				mygoui.Spinner(14, s.Palette.Accent)
			}, func() {
				ui.Icon(ic).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Accent), s.NoShrink(true))
			})
			ui.Text(title).Style(
				s.FontSize(12.5),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.NoShrink(true),
				s.NoWrap(true),
			)
			ui.Text(func() string {
				return mygoui.SingleLineText(metaSig.Get())
			}).Style(
				s.FontSize(11.5),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			ui.Show(canCopySig, func() {
				mygoui.Button(copyLabel, mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Copy(),
					OnClick: onCopy,
				})
			}, func() {
				mygoui.Button(copyLabel, mygoui.ButtonProps{
					Variant:  mygoui.BtnDefault,
					Size:     mygoui.SizeSmall,
					Icon:     lucide.Copy(),
					Disabled: true,
				})
			})
		})
		ui.TextArea(textSig).
			Placeholder(placeholder).
			ReadOnly(true).
			Style(
				s.Width(s.Fill),
				s.MinHeight(72),
				s.MaxHeight(160),
				s.Font(mygoui.MonoFont),
				s.FontSize(12),
			)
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

	c.runOnUI(func() {
		c.applyRefreshOnUI(status, filtered)
	})
}

func (c *controller) refreshInline() {
	if c.closed.Load() {
		return
	}
	c.mu.Lock()
	kind := c.kindFilter
	query := strings.TrimSpace(c.query)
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
	c.applyRefreshOnUI(status, filtered)
}

func (c *controller) applyRefreshOnUI(status clipboardhistory.Status, filtered []clipboardhistory.Entry) {
	c.mu.Lock()
	prevSelectedID := c.selectedID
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

	c.statusSig.Set(status)
	c.watcherRunningSig.Set(status.WatcherRunning)
	c.entriesSig.Set(append([]clipboardhistory.Entry(nil), filtered...))
	c.selectedIDSig.Set(nextSel.ID)
	c.selectedEntrySig.Set(nextSel)

	if nextSel.ID == "" {
		c.previewBmpSig.Set(nil)
		c.previewHintSig.Set("")
		c.resetResultPanelSignals()
		c.syncTextPreviewOnUI(clipboardhistory.Entry{}, false)
	} else {
		if selectionChanged {
			c.resetResultPanelSignals()
			c.disarmDelete()
			c.jsonFormattedSig.Set(false)
			c.previewModeSig.Set(previewModeSource)
		}
		if isImg {
			c.syncTextPreviewOnUI(clipboardhistory.Entry{}, false)
			if needPreview {
				c.loadPreviewAsync(nextSel.ID)
			}
		} else {
			c.previewBmpSig.Set(nil)
			c.previewHintSig.Set("")
			c.syncTextPreviewOnUI(nextSel, c.jsonFormattedSig.Peek())
		}
	}
}

func (c *controller) onSelectedIDChanged(id, prev string) {
	c.mu.Lock()
	var sel clipboardhistory.Entry
	for _, e := range c.entries {
		if e.ID == id {
			sel = e
			break
		}
	}
	changed := c.selectedID != sel.ID
	c.selectedID = sel.ID
	isImg := sel.ID != "" && sel.Type == clipboardhistory.EntryImage
	if changed {
		c.resetResultPanelsLocked()
	}
	if !isImg {
		c.previewBmp = nil
		c.previewHint = ""
	}
	needPreview := isImg && (changed || c.previewBmp == nil)
	c.mu.Unlock()

	c.selectedEntrySig.Set(sel)
	if changed {
		c.resetResultPanelSignals()
		c.disarmDelete()
		c.jsonFormattedSig.Set(false)
		c.previewModeSig.Set(previewModeSource)
	}
	if isImg {
		c.syncTextPreviewOnUI(clipboardhistory.Entry{}, false)
		if needPreview {
			c.loadPreviewAsync(sel.ID)
		}
	} else {
		c.previewBmpSig.Set(nil)
		c.previewHintSig.Set("")
		c.syncTextPreviewOnUI(sel, c.jsonFormattedSig.Peek())
	}
}

func (c *controller) syncTextPreviewOnUI(sel clipboardhistory.Entry, formatJSON bool) {
	if sel.ID == "" || sel.Type == clipboardhistory.EntryImage {
		if c.lastSyncedEditorID != "" || c.lastSyncedEditorText != "" {
			c.lastSyncedEditorID = ""
			c.lastSyncedEditorText = ""
			c.lastSyncedFormatted = false
			c.previewBuf.Reset("")
			c.previewBuf.SetLanguage(nil)
			c.previewEditor.Refresh()
			c.previewTextSig.Set("")
		}
		return
	}
	displayText := sel.Text
	if formatJSON {
		if pretty, ok := mygoui.FormatJSONLossless(sel.Text); ok {
			displayText = pretty
		}
	}
	if c.lastSyncedEditorID == sel.ID && c.lastSyncedEditorText == displayText && c.lastSyncedFormatted == formatJSON {
		return
	}
	c.lastSyncedEditorID = sel.ID
	c.lastSyncedEditorText = displayText
	c.lastSyncedFormatted = formatJSON
	c.previewBuf.Reset(displayText)
	c.previewBuf.SetLanguage(syntaxLangForEntry(sel))
	c.previewEditor.Refresh()
	c.previewTextSig.Set(sel.Text)
}

func (c *controller) toggleJSONFormat() {
	sel := c.currentSelected()
	if sel.ID == "" || sel.Type == clipboardhistory.EntryImage {
		return
	}
	next := !c.jsonFormattedSig.Peek()
	if next {
		if _, ok := mygoui.FormatJSONLossless(sel.Text); !ok {
			c.toasts.Warning(c.window(), "当前文本不是合法 JSON")
			return
		}
	}
	c.jsonFormattedSig.Set(next)
	c.previewModeSig.Set(previewModeSource)
	c.syncTextPreviewOnUI(sel, next)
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

func (c *controller) resetResultPanelSignals() {
	c.showOCRPanelSig.Set(false)
	c.ocrMetaSig.Set("")
	c.ocrTextSig.Set("")
	c.hasOCRTextSig.Set(false)
	c.showQRPanelSig.Set(false)
	c.qrMetaSig.Set("")
	c.qrTextSig.Set("")
	c.hasQRTextSig.Set(false)
}

func (c *controller) setQuery(q string) {
	c.mu.Lock()
	if c.query == q {
		c.mu.Unlock()
		return
	}
	c.query = q
	c.mu.Unlock()
	c.querySig.Set(q)
	c.refreshInline()
}

func (c *controller) setKindFilter(kind string) {
	c.mu.Lock()
	if c.kindFilter == kind {
		c.mu.Unlock()
		return
	}
	c.kindFilter = kind
	c.mu.Unlock()
	c.kindIdxSig.Set(kindFilterIndex(kind))
	c.refreshInline()
}

func (c *controller) selectEntry(sel clipboardhistory.Entry) {
	c.selectedIDSig.Set(sel.ID)
	c.onSelectedIDChanged(sel.ID, "")
}

func (c *controller) loadThumbnailAsync(e clipboardhistory.Entry, target *ui.Signal[ui.ImageSource], cancelled *atomic.Bool) {
	if e.ID == "" || e.Type != clipboardhistory.EntryImage {
		return
	}
	go func() {
		if c.closed.Load() || cancelled.Load() {
			return
		}
		var raw []byte
		if e.ThumbnailPath != "" {
			raw, _ = os.ReadFile(e.ThumbnailPath)
		}
		if len(raw) == 0 && e.ImagePath != "" {
			raw, _ = os.ReadFile(e.ImagePath)
		}
		if len(raw) == 0 && c.deps.Clipboard != nil {
			raw = c.deps.Clipboard.ReadImageBytes(e.ID, true)
		}
		if len(raw) == 0 || c.closed.Load() || cancelled.Load() {
			return
		}
		bmp := mygoui.DecodeImageScaled(raw, thumbMaxSide)
		if bmp == nil || c.closed.Load() || cancelled.Load() {
			return
		}
		c.thumbCache.Set(e.ID, bmp)
		c.runOnUI(func() {
			if !cancelled.Load() {
				target.Set(bmp)
			}
		})
	}()
}

func (c *controller) loadPreviewAsync(id string) {
	if id == "" || c.deps.Clipboard == nil {
		c.mu.Lock()
		c.previewBmp = nil
		c.previewHint = "图片预览不可用"
		c.mu.Unlock()
		c.previewBmpSig.Set(nil)
		c.previewHintSig.Set("图片预览不可用")
		return
	}

	if bmp, ok := c.bitmaps.Get(id); ok && bmp != nil {
		c.mu.Lock()
		c.previewBmp = bmp
		c.previewHint = ""
		c.mu.Unlock()
		c.previewBmpSig.Set(bmp)
		c.previewHintSig.Set("")
		return
	}

	c.mu.Lock()
	c.previewSeq++
	seq := c.previewSeq
	svc := c.deps.Clipboard
	c.previewBmp = nil
	c.previewHint = "正在加载图片预览..."
	c.mu.Unlock()
	c.previewBmpSig.Set(nil)
	c.previewHintSig.Set("正在加载图片预览...")

	go func() {
		if c.closed.Load() {
			return
		}
		var shownThumb bool
		var thumbBmp *ui.Bitmap
		entry := svc.Entry(id)
		thumbBytes := svc.ReadImageBytes(id, true)
		if len(thumbBytes) > 0 {
			if bmp := mygoui.DecodeImageScaled(thumbBytes, previewMaxSide); bmp != nil {
				thumbBmp = bmp
				if c.applyPreviewIfCurrent(seq, id, bmp, "") {
					shownThumb = true
				}
			}
		}

		// Only decode full image separately when a smaller thumbnail file was read first.
		hasDistinctFull := entry.ThumbnailPath != "" && entry.ImagePath != "" && entry.ThumbnailPath != entry.ImagePath
		if hasDistinctFull || !shownThumb {
			fullBytes := svc.ReadImageBytes(id, false)
			if len(fullBytes) > 0 {
				if bmp := mygoui.DecodeImageScaled(fullBytes, previewMaxSide); bmp != nil {
					c.bitmaps.Set(id, bmp)
					c.applyPreviewIfCurrent(seq, id, bmp, "")
					return
				}
			}
		}
		if shownThumb && thumbBmp != nil {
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
	c.runOnUI(func() {
		c.mu.Lock()
		stillCurrent := c.previewSeq == seq && c.selectedID == id
		c.mu.Unlock()
		if !stillCurrent {
			return
		}
		if bmp != nil {
			c.previewBmpSig.Set(bmp)
		} else {
			c.previewBmpSig.Set(nil)
		}
		c.previewHintSig.Set(hint)
	})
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
	c.collectBusySig.Set(true)

	go func() {
		res := c.deps.Clipboard.CollectCurrentEntry("clipboard_center")
		c.mu.Lock()
		c.collectBusy = false
		c.mu.Unlock()
		if c.closed.Load() {
			return
		}
		c.runOnUI(func() {
			c.collectBusySig.Set(false)
		})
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

	// Suppress watcher self-echo when copying history text back to the system clipboard.
	if c.deps.CopyText != nil {
		if c.deps.Clipboard != nil {
			c.deps.Clipboard.SuppressWatcherText(entry.Text)
		}
		if c.deps.CopyText(entry.Text) {
			c.toasts.Success(c.window(), "文本已复制到剪贴板")
		} else {
			c.toasts.Error(c.window(), "复制文本失败")
		}
		return
	}
	if c.deps.Clipboard != nil {
		res := c.deps.Clipboard.CopyText(entry.ID)
		if res.OK {
			c.toasts.Success(c.window(), "文本已复制到剪贴板")
		} else {
			c.toasts.Error(c.window(), nonEmpty(res.Message, "复制文本失败"))
		}
		return
	}
	if clipboardhistory.WriteTextToSystemClipboard(entry.Text) == nil {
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
	c.refreshInline()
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

	c.ocrRunningSig.Set(true)
	c.showOCRPanelSig.Set(true)
	c.ocrMetaSig.Set("正在识别文字...")
	c.ocrTextSig.Set("")
	c.hasOCRTextSig.Set(false)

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
			c.runOnUI(func() { c.ocrRunningSig.Set(false) })
			return
		}
		c.showOCRPanel = true
		var toastKind string
		var toastMsg string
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
				toastKind = "info"
				toastMsg = "OCR 完成：未识别到文字"
			} else {
				c.ocrText = text
				c.hasOCRText = true
				toastKind = "success"
				toastMsg = "OCR 识别完成"
			}
		} else {
			errMsg := nonEmpty(res.Error, "OCR 识别失败")
			c.ocrMeta = "识别失败"
			c.ocrText = errMsg
			c.hasOCRText = false
			toastKind = "error"
			toastMsg = "OCR 失败：" + errMsg
		}
		ocrMeta, ocrText, hasText := c.ocrMeta, c.ocrText, c.hasOCRText
		c.mu.Unlock()

		c.runOnUI(func() {
			c.ocrRunningSig.Set(false)
			c.showOCRPanelSig.Set(true)
			c.ocrMetaSig.Set(ocrMeta)
			c.ocrTextSig.Set(ocrText)
			c.hasOCRTextSig.Set(hasText)
		})
		switch toastKind {
		case "success":
			c.toasts.Success(c.window(), toastMsg)
		case "info":
			c.toasts.Info(c.window(), toastMsg)
		case "error":
			c.toasts.Error(c.window(), toastMsg)
		}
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

	c.qrRunningSig.Set(true)
	c.showQRPanelSig.Set(true)
	c.qrMetaSig.Set("正在解析二维码...")
	c.qrTextSig.Set("")
	c.hasQRTextSig.Set(false)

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
			c.runOnUI(func() { c.qrRunningSig.Set(false) })
			return
		}
		c.showQRPanel = true
		var toastKind string
		var toastMsg string
		if res.OK {
			c.qrMeta = nonEmpty(res.Format, "QR_CODE")
			c.qrText = res.Text
			c.hasQRText = strings.TrimSpace(res.Text) != ""
			toastKind = "success"
			toastMsg = "已识别二维码内容"
		} else {
			errMsg := nonEmpty(res.Error, "未识别到二维码")
			c.qrMeta = "未识别"
			c.qrText = errMsg
			c.hasQRText = false
			toastKind = "warning"
			toastMsg = errMsg
		}
		qrMeta, qrText, hasText := c.qrMeta, c.qrText, c.hasQRText
		c.mu.Unlock()

		c.runOnUI(func() {
			c.qrRunningSig.Set(false)
			c.showQRPanelSig.Set(true)
			c.qrMetaSig.Set(qrMeta)
			c.qrTextSig.Set(qrText)
			c.hasQRTextSig.Set(hasText)
		})
		switch toastKind {
		case "success":
			c.toasts.Success(c.window(), toastMsg)
		case "warning":
			c.toasts.Warning(c.window(), toastMsg)
		}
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
			c.disarmClearAsync()
		})
		c.mu.Unlock()
		c.clearArmedSig.Set(true)
		c.toasts.Warning(c.window(), "再次点击“确认清空”将删除所有未置顶记录")
		return
	}
	c.mu.Unlock()

	c.disarmClear()
	c.deps.Clipboard.ClearUnpinned()
	c.bitmaps.Clear()
	c.thumbCache.Clear()
	c.toasts.Success(c.window(), "已清空所有未置顶剪贴板记录")
	c.refreshInline()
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
		c.clearArmedSig.Set(false)
	}
}

func (c *controller) disarmClearAsync() {
	c.mu.Lock()
	c.clearArmed = false
	if c.clearTimer != nil {
		c.clearTimer.Stop()
		c.clearTimer = nil
	}
	c.mu.Unlock()
	c.runOnUI(func() {
		c.clearArmedSig.Set(false)
	})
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
			c.disarmDeleteAsync()
		})
		c.mu.Unlock()
		c.deleteArmedIDSig.Set(sel.ID)
		c.toasts.Warning(c.window(), "再次点击“确认删除”以移除该记录")
		return
	}
	c.mu.Unlock()

	c.disarmDelete()
	c.deps.Clipboard.Delete(sel.ID)
	c.bitmaps.Delete(sel.ID)
	c.thumbCache.Delete(sel.ID)
	c.toasts.Success(c.window(), "已删除记录")
	c.refreshInline()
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
		c.deleteArmedIDSig.Set("")
	}
}

func (c *controller) disarmDeleteAsync() {
	c.mu.Lock()
	c.deleteArmedID = ""
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
		c.deleteTimer = nil
	}
	c.mu.Unlock()
	c.runOnUI(func() {
		c.deleteArmedIDSig.Set("")
	})
}

func (c *controller) copyText(text string) bool {
	if c.deps.CopyText != nil {
		return c.deps.CopyText(text)
	}
	return clipboardhistory.WriteTextToSystemClipboard(text) == nil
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
	if str := strings.TrimSpace(e.Summary); str != "" {
		return mygoui.SingleLineText(str)
	}
	if e.Type == clipboardhistory.EntryImage {
		if e.Width > 0 && e.Height > 0 {
			return fmt.Sprintf("剪贴板图片 %dx%d", e.Width, e.Height)
		}
		return "剪贴板图片"
	}
	if str := mygoui.SingleLineText(e.Text); str != "" {
		return str
	}
	return "剪贴板记录"
}

func nonEmpty(v, fallback string) string {
	if str := strings.TrimSpace(v); str != "" {
		return str
	}
	return fallback
}

func looksLikeMarkdown(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	signals := 0
	for _, line := range strings.Split(trimmed, "\n") {
		l := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(l, "# ") || strings.HasPrefix(l, "## ") || strings.HasPrefix(l, "### "):
			signals += 2
		case strings.HasPrefix(l, "```"):
			signals += 2
		case strings.HasPrefix(l, "> "):
			signals++
		case strings.HasPrefix(l, "- [ ] ") || strings.HasPrefix(l, "- [x] "):
			signals += 2
		case strings.HasPrefix(l, "- ") || strings.HasPrefix(l, "* "):
			signals++
		}
	}
	if strings.Contains(trimmed, "**") || (strings.Contains(trimmed, "](") && strings.Contains(trimmed, "[")) {
		signals++
	}
	return signals >= 2
}

var urlSyntaxLanguage = &syntax.Language{
	Name: "URL",
	Tokenizer: syntax.TokenizerFunc(func(line string, state uint64, tokens []syntax.Token) ([]syntax.Token, uint64) {
		n := len(line)
		if n == 0 {
			return tokens, state
		}
		pos := 0
		if schemeEnd := strings.Index(line, "://"); schemeEnd > 0 {
			tokens = append(tokens, syntax.Token{End: schemeEnd, Kind: syntax.TokenKeyword})
			tokens = append(tokens, syntax.Token{End: schemeEnd + 3, Kind: syntax.TokenOperator})
			pos = schemeEnd + 3
			hostEnd := pos
			for hostEnd < n && line[hostEnd] != '/' && line[hostEnd] != '?' && line[hostEnd] != '#' && line[hostEnd] != ' ' {
				hostEnd++
			}
			if hostEnd > pos {
				tokens = append(tokens, syntax.Token{End: hostEnd, Kind: syntax.TokenFunction})
				pos = hostEnd
			}
		}
		for pos < n {
			ch := line[pos]
			switch ch {
			case '#':
				tokens = append(tokens, syntax.Token{End: n, Kind: syntax.TokenComment})
				return tokens, state
			case '?', '&':
				tokens = append(tokens, syntax.Token{End: pos + 1, Kind: syntax.TokenOperator})
				pos++
				eqIdx := pos
				for eqIdx < n && line[eqIdx] != '=' && line[eqIdx] != '&' && line[eqIdx] != '#' {
					eqIdx++
				}
				if eqIdx > pos {
					tokens = append(tokens, syntax.Token{End: eqIdx, Kind: syntax.TokenProperty})
					pos = eqIdx
				}
				if pos < n && line[pos] == '=' {
					tokens = append(tokens, syntax.Token{End: pos + 1, Kind: syntax.TokenOperator})
					pos++
					valEnd := pos
					for valEnd < n && line[valEnd] != '&' && line[valEnd] != '#' {
						valEnd++
					}
					if valEnd > pos {
						tokens = append(tokens, syntax.Token{End: valEnd, Kind: syntax.TokenString})
						pos = valEnd
					}
				}
			default:
				end := pos + 1
				for end < n && line[end] != '?' && line[end] != '&' && line[end] != '#' {
					end++
				}
				tokens = append(tokens, syntax.Token{End: end, Kind: syntax.TokenString})
				pos = end
			}
		}
		return tokens, state
	}),
}

func syntaxLangForEntry(e clipboardhistory.Entry) *syntax.Language {
	ct := strings.ToLower(strings.TrimSpace(e.ContentType))
	switch ct {
	case "json":
		return syntax.LanguageNamed("json")
	case "sql":
		return syntax.LanguageNamed("sql")
	case "command":
		return syntax.LanguageNamed("bash")
	case "url":
		return urlSyntaxLanguage
	case "code":
		if lang := syntax.LanguageForText("", e.Text); lang != nil {
			return lang
		}
		lower := strings.ToLower(e.Text)
		switch {
		case strings.Contains(lower, "func ") || strings.Contains(lower, "package "):
			return syntax.LanguageNamed("go")
		case strings.Contains(lower, "def ") || strings.Contains(lower, "elif "):
			return syntax.LanguageNamed("python")
		case strings.Contains(lower, "interface ") || strings.Contains(lower, ": string") || strings.Contains(lower, ": number"):
			return syntax.LanguageNamed("ts")
		case strings.Contains(lower, "fn ") && strings.Contains(lower, "let "):
			return syntax.LanguageNamed("rust")
		case strings.Contains(lower, "<html") || strings.Contains(lower, "<div"):
			return syntax.LanguageNamed("html")
		default:
			return syntax.LanguageNamed("js")
		}
	default:
		if mygoui.LooksLikeJSON(e.Text) {
			return syntax.LanguageNamed("json")
		}
		if looksLikeMarkdown(e.Text) {
			return syntax.LanguageNamed("markdown")
		}
		return nil
	}
}

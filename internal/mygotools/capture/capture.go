package captureui

import (
	"fmt"
	"io"
	"os"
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
	"fancun/internal/mygoui/lucide"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"
	"fancun/internal/qrscan"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

const (
	filterAll    = "all"
	filterPinned = "pinned"

	viewModeGrid = 0
	viewModeList = 1

	confirmWindow      = 3500 * time.Millisecond
	bitmapCacheLimit   = 8
	thumbCacheLimit    = 72
	previewMaxSide     = 1280
	thumbDecodeMaxSide = 260
)

// Deps holds backend services and callbacks for the Capture History Center window.
// Kept compatible with callers in main.go and toolwindows.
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

// NewView constructs the retained mygo 1.0 content for the Capture History Center.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	c := newController(deps)
	c.Refresh()

	if deps.Capture != nil {
		unreg := capturehistory.RegisterEntryObserverWithCleanup(deps.Capture, func(_ capturehistory.Entry) {
			if !c.closed.Load() {
				c.Refresh()
			}
		})
		c.mu.Lock()
		c.unregObserver = unreg
		c.mu.Unlock()
	}

	return ui.View(c.buildView), c.bindWindow, c.Refresh, c.cleanup
}

type viewSnapshot struct {
	query            string
	filterMode       string
	tagSourceKey     string
	viewMode         int
	multiSelect      bool
	checkedCount     int
	status           capturehistory.Status
	totalBytes       int64
	entries          []capturehistory.Entry
	selected         capturehistory.Entry
	previewBmp       *ui.Bitmap
	previewHint      string
	batchRunning     bool
	clearArmed       bool
	deleteArmedID    string
	batchDeleteArmed bool
	ocrRunning       bool
	showOCRPanel     bool
	ocrMeta          string
	ocrText          string
	hasOCRText       bool
	qrRunning        bool
	showQRPanel      bool
	qrMeta           string
	qrText           string
	hasQRText        bool
}

type tagSourceOption struct {
	Value string
	Label string
}

type controller struct {
	deps       Deps
	closed     atomic.Bool
	bitmaps    *mygoui.BitmapCache
	thumbs     *mygoui.BitmapCache
	thumbSem   chan struct{}
	toasts     mygoui.ToastQueue
	chooseDir  func(parent *mygo.Window) (string, error)
	openVideoF func(path string) (*ui.VideoPlayer, error)

	mu              sync.Mutex
	sigMu           sync.Mutex
	win             *mygo.Window
	uiCtx           *ui.Context
	unregObserver   func()
	query           string
	filterMode      string
	tagSourceKey    string // "" | "source:<v>" | "tag:<v>"
	tagSourceOpts   []tagSourceOption
	labelToTagKey   map[string]string
	status          capturehistory.Status
	totalBytes      int64
	entries         []capturehistory.Entry
	ocrSnippets     map[string]string
	selectedID      string
	previewBmp      *ui.Bitmap
	previewHint     string
	previewSeq      uint64
	ocrSeq          uint64
	qrSeq           uint64
	batchRunning    bool
	clearArmed      bool
	clearTimer      *time.Timer
	deleteArmedID   string
	deleteTimer     *time.Timer
	batchDelArmed   bool
	batchDelTimer   *time.Timer
	thumbInFlight   map[string]bool
	thumbSignals    map[string]*ui.Signal[*ui.Bitmap]
	activeVideoPath string
	activeVideo     *ui.VideoPlayer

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

	// Retained reactive signals (read inside view, written on UI thread via runOnUI).
	querySig            *ui.Signal[string]
	filterIdxSig        *ui.Signal[int]
	viewModeIdxSig      *ui.Signal[int]
	multiSelectSig      *ui.Signal[bool]
	checkedIDs          *ui.Set[string]
	tagSourceLabelSig   *ui.Signal[string]
	tagSourceLabelsSig  *ui.Signal[[]string]
	statusSig           *ui.Signal[capturehistory.Status]
	totalBytesSig       *ui.Signal[int64]
	entriesSig          *ui.Signal[[]capturehistory.Entry]
	ocrSnippetsSig      *ui.Signal[map[string]string]
	selectedIDSig       *ui.Signal[string]
	selectedEntrySig    *ui.Signal[capturehistory.Entry]
	previewBmpSig       *ui.Signal[*ui.Bitmap]
	previewHintSig      *ui.Signal[string]
	videoPlayerSig      *ui.Signal[*ui.VideoPlayer]
	videoErrSig         *ui.Signal[string]
	videoSeekPosSig     *ui.Signal[float64]
	batchRunningSig     *ui.Signal[bool]
	clearArmedSig       *ui.Signal[bool]
	deleteArmedIDSig    *ui.Signal[string]
	batchDeleteArmedSig *ui.Signal[bool]
	ocrRunningSig       *ui.Signal[bool]
	showOCRPanelSig     *ui.Signal[bool]
	ocrMetaSig          *ui.Signal[string]
	ocrTextSig          *ui.Signal[string]
	hasOCRTextSig       *ui.Signal[bool]
	qrRunningSig        *ui.Signal[bool]
	showQRPanelSig      *ui.Signal[bool]
	qrMetaSig           *ui.Signal[string]
	qrTextSig           *ui.Signal[string]
	hasQRTextSig        *ui.Signal[bool]
}

func newController(deps Deps) *controller {
	return &controller{
		deps:          deps,
		bitmaps:       mygoui.NewBitmapCache(bitmapCacheLimit),
		thumbs:        mygoui.NewBitmapCache(thumbCacheLimit),
		thumbSem:      make(chan struct{}, 3),
		filterMode:    filterAll,
		labelToTagKey: map[string]string{"全部来源/标签": ""},
		thumbInFlight: make(map[string]bool),
		thumbSignals:  make(map[string]*ui.Signal[*ui.Bitmap]),
		chooseDir: func(parent *mygo.Window) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:            parent,
				Title:             "选择批量导出目录",
				Directory:         true,
				CreateDirectories: true,
			})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		},
		openVideoF: video.Open,

		querySig:            ui.NewSignal(""),
		filterIdxSig:        ui.NewSignal(0),
		viewModeIdxSig:      ui.NewSignal(viewModeGrid),
		multiSelectSig:      ui.NewSignal(false),
		checkedIDs:          ui.NewSet[string](),
		tagSourceLabelSig:   ui.NewSignal("全部来源/标签"),
		tagSourceLabelsSig:  ui.NewSignalFunc([]string{"全部来源/标签"}, nil),
		statusSig:           ui.NewSignalFunc(capturehistory.Status{}, nil),
		totalBytesSig:       ui.NewSignal(int64(0)),
		entriesSig:          ui.NewSignalFunc([]capturehistory.Entry(nil), nil),
		ocrSnippetsSig:      ui.NewSignalFunc(map[string]string(nil), nil),
		selectedIDSig:       ui.NewSignal(""),
		selectedEntrySig:    ui.NewSignalFunc(capturehistory.Entry{}, nil),
		previewBmpSig:       ui.NewSignal[*ui.Bitmap](nil),
		previewHintSig:      ui.NewSignal(""),
		videoPlayerSig:      ui.NewSignal[*ui.VideoPlayer](nil),
		videoErrSig:         ui.NewSignal(""),
		videoSeekPosSig:     ui.NewSignal(0.0),
		batchRunningSig:     ui.NewSignal(false),
		clearArmedSig:       ui.NewSignal(false),
		deleteArmedIDSig:    ui.NewSignal(""),
		batchDeleteArmedSig: ui.NewSignal(false),
		ocrRunningSig:       ui.NewSignal(false),
		showOCRPanelSig:     ui.NewSignal(false),
		ocrMetaSig:          ui.NewSignal(""),
		ocrTextSig:          ui.NewSignal(""),
		hasOCRTextSig:       ui.NewSignal(false),
		qrRunningSig:        ui.NewSignal(false),
		showQRPanelSig:      ui.NewSignal(false),
		qrMetaSig:           ui.NewSignal(""),
		qrTextSig:           ui.NewSignal(""),
		hasQRTextSig:        ui.NewSignal(false),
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

func (c *controller) runOnUI(fn func()) {
	c.sigMu.Lock()
	ctx := c.uiCtx
	if ctx == nil {
		if !c.closed.Load() {
			fn()
		}
		c.sigMu.Unlock()
		return
	}
	c.sigMu.Unlock()
	ctx.Post(func() {
		if c.closed.Load() {
			return
		}
		fn()
	})
}

func (c *controller) closeActiveVideoLocked() {
	if c.activeVideo != nil {
		p := c.activeVideo
		c.activeVideo = nil
		c.activeVideoPath = ""
		p.Close()
	}
}

func (c *controller) closeActiveVideoOnUI() {
	c.runOnUI(func() {
		c.mu.Lock()
		c.closeActiveVideoLocked()
		c.mu.Unlock()
		c.videoPlayerSig.Set(nil)
		c.videoErrSig.Set("")
	})
}

func (c *controller) cleanup() {
	if !c.closed.CompareAndSwap(false, true) {
		return
	}
	c.mu.Lock()
	unreg := c.unregObserver
	c.unregObserver = nil
	if c.clearTimer != nil {
		c.clearTimer.Stop()
		c.clearTimer = nil
	}
	if c.deleteTimer != nil {
		c.deleteTimer.Stop()
		c.deleteTimer = nil
	}
	if c.batchDelTimer != nil {
		c.batchDelTimer.Stop()
		c.batchDelTimer = nil
	}
	vp := c.activeVideo
	c.activeVideo = nil
	c.activeVideoPath = ""
	c.win = nil
	c.entries = nil
	c.previewBmp = nil
	c.clearArmed = false
	c.deleteArmedID = ""
	c.batchDelArmed = false
	c.thumbInFlight = make(map[string]bool)
	c.thumbSignals = make(map[string]*ui.Signal[*ui.Bitmap])
	c.mu.Unlock()

	if unreg != nil {
		unreg()
	}
	if vp != nil {
		vp.Close()
	}
	c.bitmaps.Clear()
	c.thumbs.Clear()
}

func (c *controller) snapshot() viewSnapshot {
	c.sigMu.Lock()
	viewMode := c.viewModeIdxSig.Peek()
	multiSelect := c.multiSelectSig.Peek()
	checkedCount := c.checkedIDs.PeekLen()
	c.sigMu.Unlock()

	c.mu.Lock()
	defer c.mu.Unlock()

	entriesCopy := make([]capturehistory.Entry, len(c.entries))
	copy(entriesCopy, c.entries)

	var sel capturehistory.Entry
	for _, e := range entriesCopy {
		if e.ID == c.selectedID {
			sel = e
			break
		}
	}

	return viewSnapshot{
		query:            c.query,
		filterMode:       c.filterMode,
		tagSourceKey:     c.tagSourceKey,
		viewMode:         viewMode,
		multiSelect:      multiSelect,
		checkedCount:     checkedCount,
		status:           c.status,
		totalBytes:       c.totalBytes,
		entries:          entriesCopy,
		selected:         sel,
		previewBmp:       c.previewBmp,
		previewHint:      c.previewHint,
		batchRunning:     c.batchRunning,
		clearArmed:       c.clearArmed,
		deleteArmedID:    c.deleteArmedID,
		batchDeleteArmed: c.batchDelArmed,
		ocrRunning:       c.ocrRunning,
		showOCRPanel:     c.showOCRPanel,
		ocrMeta:          c.ocrMeta,
		ocrText:          c.ocrText,
		hasOCRText:       c.hasOCRText,
		qrRunning:        c.qrRunning,
		showQRPanel:      c.showQRPanel,
		qrMeta:           c.qrMeta,
		qrText:           c.qrText,
		hasQRText:        c.hasQRText,
	}
}

func (c *controller) thumbSignalFor(id string) *ui.Signal[*ui.Bitmap] {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sig, ok := c.thumbSignals[id]; ok {
		return sig
	}
	var initial *ui.Bitmap
	if bmp, ok := c.thumbs.Get(id); ok && bmp != nil {
		initial = bmp
	} else if bmp, ok := c.bitmaps.Get(id); ok && bmp != nil {
		initial = bmp
	}
	sig := ui.NewSignal(initial)
	if len(c.thumbSignals) >= thumbCacheLimit*2 {
		// Prune stale signals not in current entries to keep map bounded.
		keep := make(map[string]struct{}, len(c.entries))
		for _, e := range c.entries {
			keep[e.ID] = struct{}{}
		}
		for k := range c.thumbSignals {
			if _, ok := keep[k]; !ok {
				delete(c.thumbSignals, k)
			}
		}
	}
	c.thumbSignals[id] = sig
	return sig
}

func (c *controller) requestThumbAsync(e capturehistory.Entry) {
	if e.ID == "" || e.IsVideo() || c.closed.Load() {
		return
	}
	if bmp, ok := c.thumbs.Get(e.ID); ok && bmp != nil {
		return
	}
	c.mu.Lock()
	if c.thumbInFlight[e.ID] {
		c.mu.Unlock()
		return
	}
	c.thumbInFlight[e.ID] = true
	svc := c.deps.Capture
	c.mu.Unlock()

	go func() {
		defer func() {
			c.mu.Lock()
			delete(c.thumbInFlight, e.ID)
			c.mu.Unlock()
		}()
		select {
		case c.thumbSem <- struct{}{}:
			defer func() { <-c.thumbSem }()
		default:
			// Wait if workers are saturated unless already closed.
			c.thumbSem <- struct{}{}
			defer func() { <-c.thumbSem }()
		}
		if c.closed.Load() {
			return
		}
		bmp := decodeEntryBitmapFromDisk(e, svc, thumbDecodeMaxSide, true)
		if bmp == nil || c.closed.Load() {
			return
		}
		c.thumbs.Set(e.ID, bmp)
		c.runOnUI(func() {
			c.mu.Lock()
			sig := c.thumbSignals[e.ID]
			c.mu.Unlock()
			if sig != nil {
				sig.Set(bmp)
			}
		})
	}()
}

// buildView mounts the retained mygo 1.0 view hierarchy (runs once per mount).
func (c *controller) buildView() {
	mygoui.ApplyPreset(mygoui.PresetDefault)
	ctx := ui.Current()

	c.sigMu.Lock()
	c.uiCtx = ctx
	c.sigMu.Unlock()
	ui.OnCleanup(func() {
		c.sigMu.Lock()
		if c.uiCtx == ctx {
			c.uiCtx = nil
		}
		c.sigMu.Unlock()
		c.mu.Lock()
		c.closeActiveVideoLocked()
		c.mu.Unlock()
	})

	// React to filter, tag/source, and selection signal changes outside render tracking.
	ui.Watch(func() int { return c.filterIdxSig.Get() }, func(idx, prev int) {
		nextMode := filterAll
		if idx == 1 {
			nextMode = filterPinned
		}
		c.setFilter(nextMode)
	})
	ui.Watch(func() string { return c.tagSourceLabelSig.Get() }, func(label, prev string) {
		c.mu.Lock()
		key := c.labelToTagKey[label]
		c.mu.Unlock()
		c.setTagSourceFilter(key)
	})
	ui.Watch(func() string { return c.selectedIDSig.Get() }, func(id, prev string) {
		if id == "" || id == prev {
			return
		}
		c.selectEntryByID(id)
	})

	busyMemo := ui.NewMemo(func() bool {
		return c.batchRunningSig.Get() || c.ocrRunningSig.Get() || c.qrRunningSig.Get()
	})
	countText := ui.NewMemo(func() string {
		return fmt.Sprintf("%d 张", c.statusSig.Get().Count)
	})
	pinnedText := ui.NewMemo(func() string {
		return fmt.Sprintf("%d 张", c.statusSig.Get().PinnedCount)
	})
	matchedText := ui.NewMemo(func() string {
		return fmt.Sprintf("%d 项", len(c.entriesSig.Get()))
	})
	bytesText := ui.NewMemo(func() string {
		return mygoui.FormatBytes(c.totalBytesSig.Get())
	})
	hasTagOpts := ui.NewMemo(func() bool {
		return len(c.tagSourceLabelsSig.Get()) > 1
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
	).Children(func() {
		// Header bar
		mygoui.PageHeader("截图历史", "本地截图归档 · 视觉回看与文字提取", func() {
			mygoui.Button("新建截图", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeSmall,
				Icon:    lucide.Camera(),
				OnClick: c.triggerNewCapture,
			})
			ui.Dynamic(func() {
				running := c.batchRunningSig.Get()
				label := "批量OCR索引"
				if running {
					label = "索引中..."
				}
				mygoui.Button(label, mygoui.ButtonProps{
					Variant:  mygoui.BtnFilled,
					Size:     mygoui.SizeSmall,
					Icon:     lucide.ScanText(),
					Disabled: c.deps.ImageIndex == nil || running,
					OnClick:  c.triggerBatchOCRIndex,
				})
			})
			mygoui.Button("刷新", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeSmall,
				Icon:    lucide.RefreshCw(),
				OnClick: func() {
					c.Refresh()
					c.toasts.Info(c.window(), "已刷新截图历史")
				},
			})
			ui.Dynamic(func() {
				armed := c.clearArmedSig.Get()
				label := "清理未置顶"
				variant := mygoui.BtnDefault
				if armed {
					label = "确认清理"
					variant = mygoui.BtnDanger
				}
				mygoui.Button(label, mygoui.ButtonProps{
					Variant: variant,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Trash2(),
					OnClick: c.handleClearUnpinnedClick,
				})
			})
		})
		mygoui.ShimmerBar(busyMemo, s.Palette.Accent)

		// Stats row
		ui.Row().Style(
			s.Padding(10, 18),
			s.Gap(10),
			s.Align(s.Stretch),
			s.Background(s.Palette.Background),
			s.NoShrink(true),
		).Children(func() {
			mygoui.StatCard("截图总数", countText)
			mygoui.StatCard("已置顶", pinnedText)
			mygoui.StatCard("当前匹配", matchedText)
			mygoui.StatCard("存储占用", bytesText)
		})
		mygoui.DividerH()

		// Filter toolbar
		ui.Row().Style(
			s.Padding(10, 18),
			s.Gap(10),
			s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.NoShrink(true),
		).Children(func() {
			ui.SearchField(c.querySig).
				Placeholder("搜索文件名、尺寸、来源、标签或 OCR 文本...").
				OnChange(func() {
					c.setQuery(c.querySig.Peek())
				}).
				OnSubmit(func() {
					c.setQuery(c.querySig.Peek())
				}).
				Label("capture-search").
				Style(s.Grow(1), s.Basis(0), s.MinWidth(180))

			ui.Segmented(c.filterIdxSig, "全部", "已置顶").
				Label("筛选模式").
				Style(s.NoShrink(true))

			ui.Show(hasTagOpts, func() {
				ui.Select(c.tagSourceLabelSig, c.tagSourceLabelsSig).
					Label("来源与标签筛选").
					Style(s.Width(164), s.NoShrink(true))
			})
		})
		mygoui.DividerH()

		// Split workspace
		ui.Row().Style(
			s.Grow(1),
			s.MinHeight(0),
			s.Align(s.Stretch),
			s.Overflow(s.Clip),
		).Children(func() {
			c.buildLeftPane()
			mygoui.DividerV()
			c.buildRightPane()
		})

		c.toasts.Bind()
	})
}

func (c *controller) buildLeftPane() {
	hasEntries := ui.NewMemo(func() bool {
		return len(c.entriesSig.Get()) > 0
	})
	listCountMemo := ui.NewMemo(func() string {
		return fmt.Sprintf("%d", len(c.entriesSig.Get()))
	})

	ui.Column().Style(
		s.Width(392),
		s.NoShrink(true),
		s.AlignSelf(s.Stretch),
		s.MinHeight(0),
		s.Background(s.Palette.Background),
		s.Padding(12, 10, 12, 14),
		s.Gap(8),
		s.Overflow(s.Clip),
	).Children(func() {
		// Left pane header: title, count, grid/list toggle, multi-select toggle
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Padding(0, 4), s.NoShrink(true)).Children(func() {
			ui.Text("截图列表").Style(
				s.FontSize(12.5),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.NoWrap(true),
			)
			ui.Row().Style(
				s.Padding(1, 6),
				s.Radius(5),
				s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.05), s.RGBA(255, 255, 255, 0.08))),
				s.NoShrink(true),
			).Children(func() {
				ui.Text(listCountMemo).Style(
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
				)
			})
			ui.Spacer()
			ui.Segmented(c.viewModeIdxSig, "网格", "列表").
				Label("视图模式").
				Style(s.NoShrink(true))
			ui.Dynamic(func() {
				multi := c.multiSelectSig.Get()
				variant := mygoui.BtnDefault
				label := "多选"
				if multi {
					variant = mygoui.BtnPrimary
					label = "完成"
				}
				mygoui.Button(label, mygoui.ButtonProps{
					Variant: variant,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.CheckCheck(),
					OnClick: c.toggleMultiSelect,
				})
			})
		})

		// Multi-select batch action bar
		ui.Show(c.multiSelectSig, func() {
			ui.Dynamic(func() {
				selectedCount := c.checkedIDs.Len()
				totalCount := len(c.entriesSig.Get())
				armed := c.batchDeleteArmedSig.Get()
				ui.Row().Style(
					s.Padding(6, 8),
					s.Gap(6),
					s.Radius(8),
					s.Align(s.Center),
					s.Background(s.Palette.Surface),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
					s.NoShrink(true),
				).Children(func() {
					ui.Text(fmt.Sprintf("已选 %d/%d", selectedCount, totalCount)).Style(
						s.FontSize(11.5),
						s.FontWeight(s.Semibold),
						s.TextColor(s.Palette.Accent),
						s.NoWrap(true),
					)
					ui.Spacer()
					selectAllLabel := "全选"
					if totalCount > 0 && selectedCount == totalCount {
						selectAllLabel = "取消全选"
					}
					mygoui.Button(selectAllLabel, mygoui.ButtonProps{
						Variant: mygoui.BtnText,
						Size:    mygoui.SizeSmall,
						OnClick: c.toggleSelectAll,
					})
					mygoui.Button("导出", mygoui.ButtonProps{
						Variant:  mygoui.BtnDefault,
						Size:     mygoui.SizeSmall,
						Icon:     lucide.Download(),
						Disabled: selectedCount == 0,
						OnClick:  c.handleBatchExport,
					})
					delLabel := "批量删除"
					delVariant := mygoui.BtnDefault
					if armed {
						delLabel = "确认删除"
						delVariant = mygoui.BtnDanger
					}
					mygoui.Button(delLabel, mygoui.ButtonProps{
						Variant:  delVariant,
						Size:     mygoui.SizeSmall,
						Icon:     lucide.Trash2(),
						Disabled: selectedCount == 0,
						OnClick:  c.handleBatchDeleteClick,
					})
				})
			})
		})

		// Virtualized Grid / List view or Empty State
		ui.Show(hasEntries, func() {
			ui.Dynamic(func() {
				mode := c.viewModeIdxSig.Get()
				multi := c.multiSelectSig.Get()
				keyFn := func(e capturehistory.Entry) string { return e.ID }

				if mode == viewModeGrid {
					grid := ui.GridView(c.entriesSig, keyFn, func(e capturehistory.Entry, r ui.ListRow) {
						c.buildGridCell(e, r, multi)
					}).
						CellSize(166, 152).
						ItemLabel(captureFilename).
						OnActivate(func(e capturehistory.Entry) {
							c.selectEntry(e)
						})
					if multi {
						grid.SelectMany(c.checkedIDs)
					} else {
						grid.Select(c.selectedIDSig)
					}
					grid.Style(
						s.Grow(1),
						s.MinHeight(0),
						s.AlignSelf(s.Stretch),
						s.Gap(8),
					)
					return
				}

				list := ui.List(c.entriesSig, keyFn, func(e capturehistory.Entry, r ui.ListRow) {
					c.buildListRow(e, r, multi)
				}).
					RowHeight(60).
					RowLabel(captureFilename).
					OnActivate(func(e capturehistory.Entry) {
						c.selectEntry(e)
					})
				if multi {
					list.SelectMany(c.checkedIDs)
				} else {
					list.Select(c.selectedIDSig)
				}
				list.Style(
					s.Grow(1),
					s.MinHeight(0),
					s.AlignSelf(s.Stretch),
					s.Gap(4),
				)
			})
		}, func() {
			mygoui.EmptyState(lucide.Camera(), "没有匹配的截图记录", "调整搜索关键词或点击上方“新建截图”", nil)
		})
	})
}

func (c *controller) buildGridCell(e capturehistory.Entry, r ui.ListRow, multi bool) {
	thumbSig := c.thumbSignalFor(e.ID)
	c.requestThumbAsync(e)
	ocrHit := c.isOCRMatched(e.ID)

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Padding(6),
		s.Gap(5),
		s.Radius(8),
		s.Overflow(s.Clip),
		s.Cursor(s.CursorPointer),
		s.Dynamic(func() s.Attr {
			if r.Selected() {
				return s.Of(
					s.Background(s.Palette.Accent.Alpha(0.12)),
					s.BorderWidth(1.5),
					s.BorderColor(s.Palette.Accent),
				)
			}
			return s.Of(
				s.Background(s.Palette.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.Hover(s.BorderColor(s.Palette.Accent.Alpha(0.65))),
			)
		}),
	).Children(func() {
		// Thumbnail preview surface
		ui.ZStack().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
			s.Radius(6),
			s.Background(s.Palette.Background),
			s.Overflow(s.Clip),
		).Children(func() {
			if e.IsVideo() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).Children(func() {
					ui.Icon(lucide.FileVideo()).Style(s.Width(24), s.Height(24), s.TextColor(s.Palette.Accent))
					ui.Text(formatDurationMS(e.DurationMS)).Style(
						s.Font(mygoui.MonoFont),
						s.FontSize(10.5),
						s.TextColor(s.Palette.TextMuted),
						s.NoWrap(true),
					)
				})
			} else {
				ui.Dynamic(func() {
					bmp := thumbSig.Get()
					if bmp != nil {
						ui.Image(bmp).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
					} else {
						ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Icon(lucide.Image()).Style(s.Width(20), s.Height(20), s.TextColor(s.Palette.TextMuted), s.Opacity(0.6))
						})
					}
				})
			}

			// Overlay badges (top-left multi-check, top-right pinned/video/OCR)
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(4),
				s.Gap(4),
				s.Align(s.Center),
			).Children(func() {
				if multi {
					ui.Box().Style(
						s.Width(16),
						s.Height(16),
						s.Radius(4),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Dynamic(func() s.Attr {
							if r.Selected() {
								return s.Of(s.Background(s.Palette.Accent), s.BorderWidth(1), s.BorderColor(s.Palette.Accent))
							}
							return s.Of(s.Background(s.RGBA(15, 23, 42, 0.45)), s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, 0.75)))
						}),
					).Children(func() {
						ui.Show(func() bool { return r.Selected() }, func() {
							ui.Icon(lucide.Check()).Style(s.Width(11), s.Height(11), s.TextColor(s.RGB(255, 255, 255)))
						})
					})
				}
				ui.Spacer()
				if e.IsVideo() {
					overlayChip("视频", s.RGB(0x0E, 0xA5, 0xE9))
				}
				if ocrHit {
					overlayChip("OCR", s.RGB(0x7C, 0x3A, 0xED))
				}
				if e.Pinned {
					overlayChip("置顶", s.Palette.Accent)
				}
			})
		})

		// Cell footer
		ui.Column().Style(s.Gap(1), s.NoShrink(true)).Children(func() {
			ui.Text(mygoui.SingleLineText(captureFilename(e))).Style(
				s.FontSize(11.5),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			meta := fmt.Sprintf("%s · %s", formatDimensions(e.Width, e.Height), mygoui.FormatBytes(e.Bytes))
			ui.Text(meta).Style(
				s.FontSize(10.5),
				s.TextColor(s.Palette.TextMuted),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
		})
	})
}

func (c *controller) buildListRow(e capturehistory.Entry, r ui.ListRow, multi bool) {
	thumbSig := c.thumbSignalFor(e.ID)
	c.requestThumbAsync(e)
	ocrHit := c.isOCRMatched(e.ID)

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(56),
		s.Padding(6, 10, 6, 8),
		s.Gap(9),
		s.Align(s.Center),
		s.Radius(8),
		s.Cursor(s.CursorPointer),
		s.Dynamic(func() s.Attr {
			if r.Selected() {
				return s.Of(
					s.Background(s.Palette.Accent.Alpha(0.12)),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Accent),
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
		if multi {
			ui.Box().Style(
				s.Width(16),
				s.Height(16),
				s.Radius(4),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					if r.Selected() {
						return s.Of(s.Background(s.Palette.Accent), s.BorderWidth(1), s.BorderColor(s.Palette.Accent))
					}
					return s.Of(s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
				}),
			).Children(func() {
				ui.Show(func() bool { return r.Selected() }, func() {
					ui.Icon(lucide.Check()).Style(s.Width(11), s.Height(11), s.TextColor(s.RGB(255, 255, 255)))
				})
			})
		} else {
			ui.Show(func() bool { return r.Selected() }, func() {
				mygoui.AccentPill(s.Palette.Accent, 22)
			}, func() {
				ui.Box().Style(s.Width(3), s.Height(22), s.NoShrink(true))
			})
		}

		// Thumbnail or media badge
		ui.Box().Style(
			s.Width(38),
			s.Height(38),
			s.Radius(6),
			s.Background(s.Palette.Background),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Overflow(s.Clip),
			s.NoShrink(true),
		).Children(func() {
			if e.IsVideo() {
				ui.Icon(lucide.FileVideo()).Style(s.Width(18), s.Height(18), s.TextColor(s.Palette.Accent))
			} else {
				ui.Dynamic(func() {
					bmp := thumbSig.Get()
					if bmp != nil {
						ui.Image(bmp).Fit(ui.Cover).Style(s.Width(38), s.Height(38))
					} else {
						ic := lucide.Image()
						col := s.Palette.TextMuted
						if e.Pinned {
							ic = lucide.Pin()
							col = s.Palette.Accent
						}
						ui.Icon(ic).Style(s.Width(16), s.Height(16), s.TextColor(col))
					}
				})
			}
		})

		ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(mygoui.SingleLineText(captureFilename(e))).Style(
					s.FontSize(12.5),
					s.FontWeight(s.Semibold),
					s.TextColor(s.Palette.Text),
					s.Grow(1),
					s.MinWidth(0),
					s.NoWrap(true),
					s.Ellipsis("…"),
				)
				if e.IsVideo() {
					mygoui.Tag("视频", mygoui.TagCyan)
				}
				if ocrHit {
					mygoui.Tag("OCR", mygoui.TagPurple)
				}
				if e.Pinned {
					mygoui.Tag("置顶", mygoui.TagPrimary)
				}
			})
			meta := fmt.Sprintf("%s · %s · %s",
				formatDimensions(e.Width, e.Height),
				mygoui.FormatBytes(e.Bytes),
				mygoui.FormatTimestamp(e.CreatedAt),
			)
			ui.Text(mygoui.SingleLineText(meta)).Style(
				s.FontSize(11),
				s.TextColor(s.Palette.TextMuted),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
		})
	})
}

func overlayChip(label string, bg s.Color) {
	ui.Row().Style(
		s.Padding(1, 5),
		s.Radius(4),
		s.Background(bg),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(label).Style(
			s.FontSize(9.5),
			s.FontWeight(s.Semibold),
			s.TextColor(s.RGB(255, 255, 255)),
			s.NoWrap(true),
		)
	})
}

func (c *controller) buildRightPane() {
	ui.Column().Style(
		s.Grow(1),
		s.Basis(0),
		s.MinWidth(0),
		s.AlignSelf(s.Stretch),
		s.MinHeight(0),
		s.Background(s.Palette.Surface),
		s.Padding(14, 18),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.Dynamic(func() {
			sel := c.selectedEntrySig.Get()
			if sel.ID == "" {
				mygoui.EmptyState(
					lucide.Image(),
					"选择一张截图查看详情",
					"支持贴图、复制图片/路径、OCR 文字识别、二维码识别与录屏回放",
					nil,
				)
				return
			}
			c.buildDetailScroll(sel)
		})
	})
}

func (c *controller) buildDetailScroll(sel capturehistory.Entry) {
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.AlignSelf(s.Stretch)).Children(func() {
		ui.Column().Style(
			s.Gap(12),
			s.Padding(0, 6, 12, 0),
			s.Width(s.Fill),
		).Children(func() {
			// Detail header
			ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
				ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Text(mygoui.SingleLineText(captureFilename(sel))).Style(
						s.FontSize(15),
						s.FontWeight(s.Bold),
						s.TextColor(s.Palette.Text),
						s.NoWrap(true),
						s.Ellipsis("…"),
					)
					sub := fmt.Sprintf("%s · %s · %s · %s",
						formatDimensions(sel.Width, sel.Height),
						mygoui.FormatBytes(sel.Bytes),
						nonEmpty(sel.Source, "capture"),
						mygoui.FormatTimestamp(sel.CreatedAt),
					)
					if sel.IsVideo() && sel.DurationMS > 0 {
						sub = formatDurationMS(sel.DurationMS) + " · " + sub
					}
					ui.Text(mygoui.SingleLineText(sub)).Style(
						s.FontSize(12),
						s.TextColor(s.Palette.TextMuted),
						s.NoWrap(true),
						s.Ellipsis("…"),
					)
				})
				if sel.IsVideo() {
					mygoui.Tag("录屏视频", mygoui.TagCyan, lucide.FileVideo())
				}
				if sel.Pinned {
					mygoui.Tag("已置顶", mygoui.TagPrimary)
				} else {
					mygoui.Tag("未置顶", mygoui.TagDefault)
				}
			})

			// Preview card: inline ui/video player for video entries, crisp GPU bitmap for images.
			ui.Column().Style(
				s.Padding(10),
				s.Gap(8),
				s.Radius(10),
				s.Background(s.Palette.Background),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.AlignSelf(s.Stretch),
				s.NoShrink(true),
			).Children(func() {
				if sel.IsVideo() {
					c.buildVideoPreview(sel)
				} else {
					ui.Dynamic(func() {
						bmp := c.previewBmpSig.Get()
						if bmp != nil {
							ui.Image(bmp).
								Fit(ui.Contain).
								Style(s.Width(s.Fill), s.Height(260), s.Radius(6))
						} else {
							hint := nonEmpty(c.previewHintSig.Get(), "正在加载预览图...")
							ui.Row().Style(
								s.Height(150),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Gap(8),
								s.Width(s.Fill),
							).Children(func() {
								ui.Icon(lucide.Image()).Style(s.Width(18), s.Height(18), s.TextColor(s.Palette.TextMuted))
								ui.Text(hint).Style(s.FontSize(12.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
							})
						}
					})
				}
			})

			// OCR index search match highlight banner if matched via ImageIndex
			ui.Dynamic(func() {
				snippets := c.ocrSnippetsSig.Get()
				if snippet := strings.TrimSpace(snippets[sel.ID]); snippet != "" {
					if len([]rune(snippet)) > 140 {
						snippet = string([]rune(snippet)[:140]) + "…"
					}
					mygoui.Alert(mygoui.AlertInfo, "OCR 索引命中正文", mygoui.SingleLineText(snippet))
				}
			})

			// Action toolbar
			ui.Row().Style(
				s.Gap(8),
				s.Wrap(true),
				s.AlignSelf(s.Stretch),
				s.NoShrink(true),
			).Children(func() {
				if !sel.IsVideo() {
					mygoui.Button("贴图", mygoui.ButtonProps{
						Variant: mygoui.BtnPrimary,
						Size:    mygoui.SizeSmall,
						Icon:    lucide.Pin(),
						OnClick: c.pinSelectedToScreen,
					})
					mygoui.Button("复制图片", mygoui.ButtonProps{
						Variant: mygoui.BtnDefault,
						Size:    mygoui.SizeSmall,
						Icon:    lucide.Copy(),
						OnClick: c.copySelectedImage,
					})
				}
				mygoui.Button("复制路径", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Copy(),
					OnClick: c.copySelectedPath,
				})
				if c.deps.OpenPath != nil {
					mygoui.Button("打开文件", mygoui.ButtonProps{
						Variant: mygoui.BtnDefault,
						Size:    mygoui.SizeSmall,
						Icon:    lucide.FolderOpen(),
						OnClick: c.openSelectedPath,
					})
					mygoui.Button("所在目录", mygoui.ButtonProps{
						Variant: mygoui.BtnDefault,
						Size:    mygoui.SizeSmall,
						Icon:    lucide.FolderOpen(),
						OnClick: c.openSelectedDir,
					})
				}
				pinLabel := "置顶"
				if sel.Pinned {
					pinLabel = "取消置顶"
				}
				mygoui.Button(pinLabel, mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Pin(),
					OnClick: c.toggleSelectedPin,
				})
				if !sel.IsVideo() {
					ui.Dynamic(func() {
						running := c.ocrRunningSig.Get()
						label := "OCR 识别"
						if running {
							label = "OCR 中..."
						}
						mygoui.Button(label, mygoui.ButtonProps{
							Variant:  mygoui.BtnFilled,
							Size:     mygoui.SizeSmall,
							Icon:     lucide.FileText(),
							Disabled: running,
							OnClick:  c.runOCRForSelected,
						})
					})
					ui.Dynamic(func() {
						running := c.qrRunningSig.Get()
						label := "二维码识别"
						if running {
							label = "识别中..."
						}
						mygoui.Button(label, mygoui.ButtonProps{
							Variant:  mygoui.BtnFilled,
							Size:     mygoui.SizeSmall,
							Icon:     lucide.QrCode(),
							Disabled: running,
							OnClick:  c.runQRForSelected,
						})
					})
				}
				ui.Dynamic(func() {
					armed := c.deleteArmedIDSig.Get() == sel.ID
					label := "删除"
					variant := mygoui.BtnDefault
					if armed {
						label = "确认删除"
						variant = mygoui.BtnDanger
					}
					mygoui.Button(label, mygoui.ButtonProps{
						Variant: variant,
						Size:    mygoui.SizeSmall,
						Icon:    lucide.Trash2(),
						OnClick: c.handleDeleteSelectedClick,
					})
				})
			})

			// OCR result card
			ui.Show(c.showOCRPanelSig, func() {
				c.buildResultCard(
					lucide.FileText(),
					s.Palette.Accent,
					"OCR 识别结果",
					c.ocrMetaSig,
					"复制 OCR 文本",
					c.hasOCRTextSig,
					c.copyOCRText,
					c.ocrTextSig,
					"OCR 识别文本将显示在此处",
					4,
					8,
				)
			})

			// QR result card
			ui.Show(c.showQRPanelSig, func() {
				c.buildResultCard(
					lucide.QrCode(),
					s.Palette.Accent,
					"二维码识别",
					c.qrMetaSig,
					"复制二维码",
					c.hasQRTextSig,
					c.copyQRText,
					c.qrTextSig,
					"二维码内容将显示在此处",
					2,
					5,
				)
			})

			// Metadata card
			mygoui.SectionCard("截图信息", "", func() {
				ui.Column().Style(s.Gap(6), s.Width(s.Fill)).Children(func() {
					mygoui.MetaRow("文件名", captureFilename(sel))
					mygoui.MetaRow("尺寸与大小", fmt.Sprintf("%s · %s", formatDimensions(sel.Width, sel.Height), mygoui.FormatBytes(sel.Bytes)))
					if sel.IsVideo() {
						mygoui.MetaRow("媒体类型", fmt.Sprintf("视频 · %s", formatDurationMS(sel.DurationMS)))
					}
					mygoui.MetaRow("来源", nonEmpty(sel.Source, "-"))
					if len(sel.Tags) > 0 {
						mygoui.MetaRow("标签", strings.Join(sel.Tags, ", "))
					}
					mygoui.MetaRow("创建时间", mygoui.FormatTimestamp(sel.CreatedAt))
					mygoui.MetaRow("文件路径", nonEmpty(sel.ImagePath, "-"))
					mygoui.MetaRow("内容签名", nonEmpty(sel.Signature, "-"))
				})
			})
		})
	})
}

func (c *controller) buildVideoPreview(sel capturehistory.Entry) {
	ui.Dynamic(func() {
		player := c.videoPlayerSig.Get()
		errMsg := c.videoErrSig.Get()
		if player == nil {
			hint := nonEmpty(errMsg, "正在打开视频...")
			ui.Row().Style(
				s.Height(180),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Gap(8),
				s.Width(s.Fill),
			).Children(func() {
				ui.Icon(lucide.FileVideo()).Style(s.Width(20), s.Height(20), s.TextColor(s.Palette.TextMuted))
				ui.Text(hint).Style(s.FontSize(12.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
			})
			return
		}

		ui.Video(player).
			Fit(ui.Contain).
			Style(s.Width(s.Fill), s.Height(260), s.Radius(6), s.Background(s.RGB(0x0B, 0x0D, 0x12)))

		// Inline video transport controls
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill), s.Padding(2, 4)).Children(func() {
			ui.Dynamic(func() {
				playing := player.Playing()
				icon := lucide.Play()
				title := "播放"
				if playing {
					icon = lucide.Pause()
					title = "暂停"
				}
				mygoui.Button(title, mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					Icon:    icon,
					OnClick: func() {
						if player.Playing() {
							player.Pause()
						} else {
							player.Play()
						}
					},
				})
			})
			ui.Dynamic(func() {
				muted := player.Muted()
				icon := lucide.Volume2()
				title := "静音"
				if muted {
					icon = lucide.VolumeX()
					title = "取消静音"
				}
				mygoui.ActionIcon(icon, mygoui.ActionIconProps{
					Size:  mygoui.SizeSmall,
					Title: title,
					OnClick: func() {
						player.SetMuted(!player.Muted())
					},
				})
			})
			ui.Dynamic(func() {
				pos := player.Position()
				dur := player.Duration()
				if dur <= 0 && sel.DurationMS > 0 {
					dur = time.Duration(sel.DurationMS) * time.Millisecond
				}
				timeLabel := fmt.Sprintf("%s / %s", formatDuration(pos), formatDuration(dur))
				ui.Text(timeLabel).Style(
					s.Font(mygoui.MonoFont),
					s.FontSize(11),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
					s.NoShrink(true),
				)
			})
			ui.Spacer()
			ui.Dynamic(func() {
				loop := player.Loop()
				variant := mygoui.BtnText
				if loop {
					variant = mygoui.BtnFilled
				}
				mygoui.Button("循环", mygoui.ButtonProps{
					Variant: variant,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.RefreshCw(),
					OnClick: func() {
						player.SetLoop(!player.Loop())
					},
				})
			})
		})
	})
}

func (c *controller) buildResultCard(
	ic *ui.SVG,
	icColor s.Color,
	title string,
	metaSig *ui.Signal[string],
	copyLabel string,
	canCopySig *ui.Signal[bool],
	onCopy func(),
	textSig *ui.Signal[string],
	placeholder string,
	minRows int,
	maxRows int,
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
			ui.Icon(ic).Style(s.Width(15), s.Height(15), s.TextColor(icColor), s.NoShrink(true))
			ui.Text(title).Style(
				s.FontSize(12.5),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.NoShrink(true),
				s.NoWrap(true),
			)
			ui.Text(metaSig).Style(
				s.FontSize(11.5),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			ui.Dynamic(func() {
				canCopy := canCopySig.Get()
				mygoui.Button(copyLabel, mygoui.ButtonProps{
					Variant:  mygoui.BtnDefault,
					Size:     mygoui.SizeSmall,
					Icon:     lucide.Copy(),
					Disabled: !canCopy,
					OnClick:  onCopy,
				})
			})
		})
		ui.TextArea(textSig).
			ReadOnly(true).
			Placeholder(placeholder).
			Lines(minRows, maxRows).
			Style(s.Width(s.Fill))
	})
}

func (c *controller) isOCRMatched(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.ocrSnippets) == 0 {
		return false
	}
	_, ok := c.ocrSnippets[id]
	return ok
}

// Refresh reloads capture entries and status from the backend service, merging
// OCR full-text hits from ImageIndex whenever a search query is active.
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
	imgIdx := c.deps.ImageIndex
	c.mu.Unlock()

	var (
		all        []capturehistory.Entry
		status     capturehistory.Status
		ocrMatches map[string]string
	)
	if svc != nil {
		status = svc.Status()
		all = svc.List(query, 500)

		// Merge OCR text matches from ImageIndex when searching.
		if query != "" && imgIdx != nil {
			idxHits := imgIdx.List(query, 500)
			ocrMatches = make(map[string]string)
			for _, hit := range idxHits {
				if hit.Source != imageindex.SourceCaptureHistory || hit.Sensitive || hit.Redacted {
					continue
				}
				if strings.TrimSpace(hit.SourceID) == "" || strings.TrimSpace(hit.Text) == "" {
					continue
				}
				ocrMatches[hit.SourceID] = hit.Text
			}
			if len(ocrMatches) > 0 {
				existing := make(map[string]struct{}, len(all))
				for _, e := range all {
					existing[e.ID] = struct{}{}
				}
				// Scan full capture list so OCR-matched entries retain canonical order.
				full := svc.List("", 500)
				for _, e := range full {
					if _, matched := ocrMatches[e.ID]; !matched {
						continue
					}
					if _, already := existing[e.ID]; already {
						continue
					}
					all = append(all, e)
					existing[e.ID] = struct{}{}
				}
			}
		}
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

	labels := make([]string, len(opts))
	labelMap := make(map[string]string, len(opts))
	selectedLabel := "全部来源/标签"
	for i, o := range opts {
		labels[i] = o.Label
		labelMap[o.Label] = o.Value
		if o.Value == tagSourceKey {
			selectedLabel = o.Label
		}
	}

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
	var needVideo bool

	c.mu.Lock()
	c.status = status
	c.totalBytes = totalBytes
	c.tagSourceOpts = opts
	c.tagSourceKey = tagSourceKey
	c.labelToTagKey = labelMap
	c.entries = filtered
	c.ocrSnippets = ocrMatches
	c.selectedID = nextSel.ID
	if nextSel.ID == "" {
		c.previewBmp = nil
		c.previewHint = ""
		c.resetResultPanelsLocked()
	} else {
		if selectionChanged {
			c.resetResultPanelsLocked()
		}
		if nextSel.IsVideo() {
			needVideo = selectionChanged || c.activeVideoPath != nextSel.ImagePath
			c.previewBmp = nil
			c.previewHint = ""
		} else if selectionChanged || c.previewBmp == nil {
			needPreview = true
		}
	}
	snapPreviewBmp := c.previewBmp
	snapPreviewHint := c.previewHint
	snapShowOCR := c.showOCRPanel
	snapOCRMeta := c.ocrMeta
	snapOCRText := c.ocrText
	snapHasOCR := c.hasOCRText
	snapShowQR := c.showQRPanel
	snapQRMeta := c.qrMeta
	snapQRText := c.qrText
	snapHasQR := c.hasQRText
	c.mu.Unlock()

	if selectionChanged {
		c.disarmDelete()
	}

	c.runOnUI(func() {
		c.statusSig.Set(status)
		c.totalBytesSig.Set(totalBytes)
		c.tagSourceLabelsSig.Set(labels)
		c.tagSourceLabelSig.Set(selectedLabel)
		c.ocrSnippetsSig.Set(ocrMatches)
		c.entriesSig.Set(filtered)
		c.selectedIDSig.Set(nextSel.ID)
		c.selectedEntrySig.Set(nextSel)
		c.previewBmpSig.Set(snapPreviewBmp)
		c.previewHintSig.Set(snapPreviewHint)
		c.showOCRPanelSig.Set(snapShowOCR)
		c.ocrMetaSig.Set(snapOCRMeta)
		c.ocrTextSig.Set(snapOCRText)
		c.hasOCRTextSig.Set(snapHasOCR)
		c.showQRPanelSig.Set(snapShowQR)
		c.qrMetaSig.Set(snapQRMeta)
		c.qrTextSig.Set(snapQRText)
		c.hasQRTextSig.Set(snapHasQR)

		// Prune checked IDs no longer present in filtered list.
		if c.checkedIDs.PeekLen() > 0 {
			present := make(map[string]struct{}, len(filtered))
			for _, e := range filtered {
				present[e.ID] = struct{}{}
			}
			for _, id := range c.checkedIDs.PeekKeys() {
				if _, ok := present[id]; !ok {
					c.checkedIDs.Delete(id)
				}
			}
		}

		if nextSel.ID == "" || !nextSel.IsVideo() {
			c.mu.Lock()
			c.closeActiveVideoLocked()
			c.mu.Unlock()
			c.videoPlayerSig.Set(nil)
			c.videoErrSig.Set("")
		} else if needVideo {
			c.openVideoForEntryOnUI(nextSel)
		}
	})

	if needPreview && nextSel.ID != "" {
		c.loadPreviewAsync(nextSel)
	}
}

func (c *controller) openVideoForEntryOnUI(entry capturehistory.Entry) {
	c.mu.Lock()
	c.closeActiveVideoLocked()
	openFn := c.openVideoF
	c.mu.Unlock()

	if strings.TrimSpace(entry.ImagePath) == "" {
		c.videoPlayerSig.Set(nil)
		c.videoErrSig.Set("视频文件路径不存在")
		return
	}
	if _, err := os.Stat(entry.ImagePath); err != nil {
		c.videoPlayerSig.Set(nil)
		c.videoErrSig.Set("视频文件不存在或已被移除")
		return
	}
	player, err := openFn(entry.ImagePath)
	if err != nil || player == nil {
		msg := "视频预览不可用"
		if err != nil {
			msg = "无法打开视频：" + err.Error()
		}
		c.videoPlayerSig.Set(nil)
		c.videoErrSig.Set(msg)
		return
	}
	player.SetLoop(true)
	c.mu.Lock()
	c.activeVideo = player
	c.activeVideoPath = entry.ImagePath
	c.mu.Unlock()
	c.videoErrSig.Set("")
	c.videoPlayerSig.Set(player)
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

func (c *controller) toggleMultiSelect() {
	next := !c.multiSelectSig.Peek()
	c.disarmBatchDelete()
	c.runOnUI(func() {
		c.multiSelectSig.Set(next)
		if !next {
			c.checkedIDs.Clear()
		}
	})
}

func (c *controller) toggleSelectAll() {
	entries := c.entriesSig.Peek()
	if len(entries) == 0 {
		return
	}
	c.runOnUI(func() {
		if c.checkedIDs.PeekLen() == len(entries) {
			c.checkedIDs.Clear()
			return
		}
		ids := make([]string, len(entries))
		for i, e := range entries {
			ids[i] = e.ID
		}
		c.checkedIDs.Replace(ids...)
	})
}

func (c *controller) handleBatchDeleteClick() {
	ids := c.checkedIDs.PeekKeys()
	if len(ids) == 0 || c.deps.Capture == nil {
		return
	}
	c.mu.Lock()
	armed := c.batchDelArmed
	if !armed {
		c.batchDelArmed = true
		if c.batchDelTimer != nil {
			c.batchDelTimer.Stop()
		}
		c.batchDelTimer = time.AfterFunc(confirmWindow, func() {
			c.disarmBatchDelete()
		})
		c.mu.Unlock()
		c.runOnUI(func() { c.batchDeleteArmedSig.Set(true) })
		c.toasts.Warning(c.window(), fmt.Sprintf("再次点击“确认删除”将移除选中的 %d 项", len(ids)))
		return
	}
	c.mu.Unlock()

	c.disarmBatchDelete()
	for _, id := range ids {
		c.deps.Capture.Delete(id)
		c.bitmaps.Delete(id)
		c.thumbs.Delete(id)
	}
	c.runOnUI(func() {
		c.checkedIDs.Clear()
	})
	c.toasts.Success(c.window(), fmt.Sprintf("已批量删除 %d 项记录", len(ids)))
	c.Refresh()
}

func (c *controller) disarmBatchDelete() {
	c.mu.Lock()
	c.batchDelArmed = false
	if c.batchDelTimer != nil {
		c.batchDelTimer.Stop()
		c.batchDelTimer = nil
	}
	c.mu.Unlock()
	if !c.closed.Load() {
		c.runOnUI(func() { c.batchDeleteArmedSig.Set(false) })
	}
}

func (c *controller) handleBatchExport() {
	ids := c.checkedIDs.PeekKeys()
	if len(ids) == 0 {
		return
	}
	win := c.window()
	choose := c.chooseDir
	go func() {
		dir, err := choose(win)
		if err != nil || strings.TrimSpace(dir) == "" || c.closed.Load() {
			return
		}
		exported, failed := c.exportEntriesToDir(ids, dir)
		if c.closed.Load() {
			return
		}
		if failed > 0 {
			c.toasts.Warning(win, fmt.Sprintf("已导出 %d 项，失败 %d 项", exported, failed))
		} else {
			c.toasts.Success(win, fmt.Sprintf("已导出 %d 项到 %s", exported, filepath.Base(dir)))
		}
	}()
}

func (c *controller) exportEntriesToDir(ids []string, dir string) (exported int, failed int) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, len(ids)
	}
	c.mu.Lock()
	byID := make(map[string]capturehistory.Entry, len(c.entries))
	for _, e := range c.entries {
		byID[e.ID] = e
	}
	c.mu.Unlock()

	for _, id := range ids {
		e, ok := byID[id]
		if !ok || strings.TrimSpace(e.ImagePath) == "" {
			failed++
			continue
		}
		dst := uniqueExportPath(dir, captureFilename(e))
		if err := copyFileTo(e.ImagePath, dst); err != nil {
			failed++
			continue
		}
		exported++
	}
	return exported, failed
}

func (c *controller) selectEntryByID(id string) {
	c.mu.Lock()
	var found capturehistory.Entry
	for _, e := range c.entries {
		if e.ID == id {
			found = e
			break
		}
	}
	c.mu.Unlock()
	if found.ID != "" {
		c.selectEntry(found)
	}
}

func (c *controller) selectEntry(sel capturehistory.Entry) {
	c.mu.Lock()
	changed := c.selectedID != sel.ID
	c.selectedID = sel.ID
	if changed {
		c.resetResultPanelsLocked()
	}
	needPreview := !sel.IsVideo() && sel.ID != "" && (changed || c.previewBmp == nil)
	needVideo := sel.IsVideo() && (changed || c.activeVideoPath != sel.ImagePath)
	c.mu.Unlock()

	if changed {
		c.disarmDelete()
	}

	c.runOnUI(func() {
		c.selectedIDSig.Set(sel.ID)
		c.selectedEntrySig.Set(sel)
		if changed {
			c.showOCRPanelSig.Set(false)
			c.ocrMetaSig.Set("")
			c.ocrTextSig.Set("")
			c.hasOCRTextSig.Set(false)
			c.showQRPanelSig.Set(false)
			c.qrMetaSig.Set("")
			c.qrTextSig.Set("")
			c.hasQRTextSig.Set(false)
		}
		if sel.IsVideo() {
			c.previewBmpSig.Set(nil)
			c.previewHintSig.Set("")
			if needVideo {
				c.openVideoForEntryOnUI(sel)
			}
		} else {
			c.mu.Lock()
			c.closeActiveVideoLocked()
			c.mu.Unlock()
			c.videoPlayerSig.Set(nil)
			c.videoErrSig.Set("")
		}
	})

	if needPreview {
		c.loadPreviewAsync(sel)
	}
}

func (c *controller) loadPreviewAsync(entry capturehistory.Entry) {
	id := entry.ID
	if id == "" || c.deps.Capture == nil {
		c.mu.Lock()
		c.previewBmp = nil
		c.previewHint = "截图预览不可用"
		c.mu.Unlock()
		c.runOnUI(func() {
			c.previewBmpSig.Set(nil)
			c.previewHintSig.Set("截图预览不可用")
		})
		return
	}

	if bmp, ok := c.bitmaps.Get(id); ok && bmp != nil {
		c.mu.Lock()
		c.previewBmp = bmp
		c.previewHint = ""
		c.mu.Unlock()
		c.runOnUI(func() {
			c.previewBmpSig.Set(bmp)
			c.previewHintSig.Set("")
		})
		return
	}

	c.mu.Lock()
	c.previewSeq++
	seq := c.previewSeq
	svc := c.deps.Capture
	c.previewBmp = nil
	c.previewHint = "正在加载预览图..."
	c.mu.Unlock()
	c.runOnUI(func() {
		c.previewBmpSig.Set(nil)
		c.previewHintSig.Set("正在加载预览图...")
	})

	go func() {
		if c.closed.Load() {
			return
		}
		// Decode directly from disk (no base64 round-trip!). Show thumbnail fast, then full preview.
		var shownThumb bool
		var thumbBmp *ui.Bitmap
		if entry.ThumbnailPath != "" {
			if raw, err := os.ReadFile(entry.ThumbnailPath); err == nil && len(raw) > 0 {
				if bmp := mygoui.DecodeImageScaled(raw, previewMaxSide); bmp != nil {
					thumbBmp = bmp
					c.thumbs.Set(id, bmp)
					if c.applyPreviewIfCurrent(seq, id, bmp, "") {
						shownThumb = true
					}
				}
			}
		}

		if bmp := decodeEntryBitmapFromDisk(entry, svc, previewMaxSide, false); bmp != nil {
			c.bitmaps.Set(id, bmp)
			c.applyPreviewIfCurrent(seq, id, bmp, "")
			return
		}
		if shownThumb && thumbBmp != nil {
			c.bitmaps.Set(id, thumbBmp)
			return
		}
		c.applyPreviewIfCurrent(seq, id, nil, "无法读取截图预览")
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
		c.previewBmpSig.Set(bmp)
		c.previewHintSig.Set(hint)
	})
	return true
}

func decodeEntryBitmapFromDisk(e capturehistory.Entry, svc *capturehistory.Service, maxSide int, preferThumb bool) *ui.Bitmap {
	paths := make([]string, 0, 2)
	if preferThumb {
		if strings.TrimSpace(e.ThumbnailPath) != "" {
			paths = append(paths, e.ThumbnailPath)
		}
		if strings.TrimSpace(e.ImagePath) != "" {
			paths = append(paths, e.ImagePath)
		}
	} else {
		if strings.TrimSpace(e.ImagePath) != "" {
			paths = append(paths, e.ImagePath)
		}
		if strings.TrimSpace(e.ThumbnailPath) != "" {
			paths = append(paths, e.ThumbnailPath)
		}
	}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil || len(raw) == 0 {
			continue
		}
		if bmp := mygoui.DecodeImageScaled(raw, maxSide); bmp != nil {
			return bmp
		}
	}
	if svc != nil {
		if preferThumb {
			if url := svc.ThumbnailDataURL(e.ID); url != "" {
				if bmp := mygoui.DecodeDataURLScaled(url, maxSide); bmp != nil {
					return bmp
				}
			}
		}
		if url := svc.ImageDataURL(e.ID); url != "" {
			if bmp := mygoui.DecodeDataURLScaled(url, maxSide); bmp != nil {
				return bmp
			}
		}
	}
	return nil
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
	c.runOnUI(func() { c.batchRunningSig.Set(true) })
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
		c.runOnUI(func() { c.batchRunningSig.Set(false) })
		msg := fmt.Sprintf("批量 OCR 索引完成：新增 %d，跳过 %d，失败 %d", res.Indexed, res.Skipped, res.Failed)
		if res.Failed > 0 && res.LastError != "" {
			msg += "（" + res.LastError + "）"
			c.toasts.Warning(c.window(), msg)
		} else {
			c.toasts.Success(c.window(), msg)
		}
		c.Refresh()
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
		c.runOnUI(func() { c.clearArmedSig.Set(true) })
		c.toasts.Warning(c.window(), "再次点击“确认清理”将删除所有未置顶截图")
		return
	}
	c.mu.Unlock()

	c.disarmClear()
	c.deps.Capture.ClearUnpinned()
	c.bitmaps.Clear()
	c.thumbs.Clear()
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
		c.runOnUI(func() { c.clearArmedSig.Set(false) })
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
		c.runOnUI(func() { c.deleteArmedIDSig.Set(sel.ID) })
		c.toasts.Warning(c.window(), "再次点击“确认删除”以移除该截图")
		return
	}
	c.mu.Unlock()

	c.disarmDelete()
	c.deps.Capture.Delete(sel.ID)
	c.bitmaps.Delete(sel.ID)
	c.thumbs.Delete(sel.ID)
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
		c.runOnUI(func() { c.deleteArmedIDSig.Set("") })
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
	c.runOnUI(func() {
		c.ocrRunningSig.Set(true)
		c.showOCRPanelSig.Set(true)
		c.ocrMetaSig.Set("正在识别文字...")
		c.ocrTextSig.Set("")
		c.hasOCRTextSig.Set(false)
	})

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
			c.runOnUI(func() { c.ocrRunningSig.Set(false) })
			return
		}
		c.showOCRPanel = true
		var (
			meta    string
			text    string
			hasText bool
		)
		if res.OK {
			meta = fmt.Sprintf("%s · %dms", nonEmpty(res.Provider, "OCR"), res.ElapsedMs)
			if len(res.Lines) > 0 {
				meta += fmt.Sprintf(" · %d 行", len(res.Lines))
			}
			trimmed := strings.TrimSpace(res.Text)
			if trimmed == "" {
				text = "未识别到文字"
				hasText = false
				c.ocrMeta = meta
				c.ocrText = text
				c.hasOCRText = false
				c.mu.Unlock()
				c.toasts.Info(c.window(), "OCR 完成：未识别到文字")
			} else {
				text = trimmed
				hasText = true
				c.ocrMeta = meta
				c.ocrText = text
				c.hasOCRText = true
				c.mu.Unlock()
				c.toasts.Success(c.window(), "OCR 识别完成")
			}
		} else {
			errMsg := nonEmpty(res.Error, "OCR 识别失败")
			meta = "识别失败"
			text = errMsg
			hasText = false
			c.ocrMeta = meta
			c.ocrText = text
			c.hasOCRText = false
			c.mu.Unlock()
			c.toasts.Error(c.window(), "OCR 失败："+errMsg)
		}
		c.runOnUI(func() {
			c.ocrRunningSig.Set(false)
			c.showOCRPanelSig.Set(true)
			c.ocrMetaSig.Set(meta)
			c.ocrTextSig.Set(text)
			c.hasOCRTextSig.Set(hasText)
		})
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
	c.runOnUI(func() {
		c.qrRunningSig.Set(true)
		c.showQRPanelSig.Set(true)
		c.qrMetaSig.Set("正在解析二维码...")
		c.qrTextSig.Set("")
		c.hasQRTextSig.Set(false)
	})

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
			c.runOnUI(func() { c.qrRunningSig.Set(false) })
			return
		}
		c.showQRPanel = true
		var (
			meta    string
			text    string
			hasText bool
		)
		if res.OK {
			meta = nonEmpty(res.Format, "QR_CODE")
			text = res.Text
			hasText = strings.TrimSpace(res.Text) != ""
			c.qrMeta = meta
			c.qrText = text
			c.hasQRText = hasText
			c.mu.Unlock()
			c.toasts.Success(c.window(), "已识别二维码内容")
		} else {
			errMsg := nonEmpty(res.Error, "未识别到二维码")
			meta = "未识别"
			text = errMsg
			hasText = false
			c.qrMeta = meta
			c.qrText = text
			c.hasQRText = false
			c.mu.Unlock()
			c.toasts.Warning(c.window(), errMsg)
		}
		c.runOnUI(func() {
			c.qrRunningSig.Set(false)
			c.showQRPanelSig.Set(true)
			c.qrMetaSig.Set(meta)
			c.qrTextSig.Set(text)
			c.hasQRTextSig.Set(hasText)
		})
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

func buildTagSourceOptions(entries []capturehistory.Entry) []tagSourceOption {
	sources := make(map[string]struct{})
	tags := make(map[string]struct{})
	for _, e := range entries {
		if src := strings.TrimSpace(e.Source); src != "" {
			sources[src] = struct{}{}
		}
		for _, t := range e.Tags {
			if ts := strings.TrimSpace(t); ts != "" {
				tags[ts] = struct{}{}
			}
		}
	}

	opts := []tagSourceOption{
		{Value: "", Label: "全部来源/标签"},
	}

	srcList := make([]string, 0, len(sources))
	for src := range sources {
		srcList = append(srcList, src)
	}
	sort.Strings(srcList)
	for _, src := range srcList {
		opts = append(opts, tagSourceOption{
			Value: "source:" + src,
			Label: "来源: " + src,
		})
	}

	tagList := make([]string, 0, len(tags))
	for t := range tags {
		tagList = append(tagList, t)
	}
	sort.Strings(tagList)
	for _, t := range tagList {
		opts = append(opts, tagSourceOption{
			Value: "tag:" + t,
			Label: "标签: " + t,
		})
	}
	return opts
}

func hasOptionValue(opts []tagSourceOption, val string) bool {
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
	if e.IsVideo() {
		return nonEmpty(e.ID, "未命名录屏") + ".mp4"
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

func formatDurationMS(ms int64) string {
	if ms <= 0 {
		return "00:00"
	}
	return formatDuration(time.Duration(ms) * time.Millisecond)
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	m := sec / 60
	rem := sec % 60
	if m >= 60 {
		h := m / 60
		m = m % 60
		return fmt.Sprintf("%d:%02d:%02d", h, m, rem)
	}
	return fmt.Sprintf("%02d:%02d", m, rem)
}

func uniqueExportPath(dir, name string) string {
	base := filepath.Base(name)
	if base == "" || base == "." {
		base = "capture.png"
	}
	candidate := filepath.Join(dir, base)
	if _, err := os.Stat(candidate); os.IsNotExist(err) {
		return candidate
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 1; i < 10000; i++ {
		next := filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, i, ext))
		if _, err := os.Stat(next); os.IsNotExist(err) {
			return next
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, time.Now().UnixNano(), ext))
}

func copyFileTo(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func nonEmpty(v, fallback string) string {
	if str := strings.TrimSpace(v); str != "" {
		return str
	}
	return fallback
}

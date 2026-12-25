package capture

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fancun/internal/capturehistory"
	"fancun/internal/clipboardhistory"
	"fancun/internal/fluiduiapp"
	"fancun/internal/imageindex"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"
	"fancun/internal/qrscan"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	fluidwin "github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

const (
	filterAll    = "all"
	filterPinned = "pinned"

	confirmWindow    = 3500 * time.Millisecond
	feedbackDuration = 3200 * time.Millisecond
	bitmapCacheLimit = 6

	previewBitmapID   = "capture-detail-preview-bmp"
	filterAllBtnID    = "capture-filter-all-btn"
	filterPinnedBtnID = "capture-filter-pinned-btn"
	clearUnpinnedID   = "capture-clear-unpinned-btn"
	deleteEntryBtnID  = "capture-delete-entry-btn"
)

// Deps holds backend services and callbacks for the Capture History Center window.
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

// NewContent constructs the GPU-rendered FluidUI content for the Capture History Center.
// The returned func triggers an on-demand refresh (safe to invoke anytime, including when re-showing the window).
func NewContent(deps Deps) (application.Content, func()) {
	c := newController(deps)
	c.Refresh()

	if deps.Capture != nil {
		capturehistory.RegisterEntryObserver(deps.Capture, func(_ capturehistory.Entry) {
			if !c.closed.Load() {
				c.Refresh()
			}
		})
	}

	content := fluidwin.Content(
		c.buildTree,
		fluidwin.WithView(func(v *fluidwin.View) {
			v.ShowTheme(fluiduiapp.LightTheme())
			c.attachView(v)
		}),
	)
	return content, c.Refresh
}

type bitmapCache struct {
	mu    sync.Mutex
	max   int
	order []string
	items map[string]*fluidui.Bitmap
}

func newBitmapCache(max int) *bitmapCache {
	if max <= 0 {
		max = bitmapCacheLimit
	}
	return &bitmapCache{
		max:   max,
		items: make(map[string]*fluidui.Bitmap, max),
	}
}

func (bc *bitmapCache) Get(key string) (*fluidui.Bitmap, bool) {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	bmp, ok := bc.items[key]
	return bmp, ok
}

func (bc *bitmapCache) Set(key string, bmp *fluidui.Bitmap) {
	if key == "" || bmp == nil {
		return
	}
	bc.mu.Lock()
	defer bc.mu.Unlock()
	if _, exists := bc.items[key]; !exists {
		if len(bc.order) >= bc.max {
			evict := bc.order[0]
			bc.order = bc.order[1:]
			delete(bc.items, evict)
		}
		bc.order = append(bc.order, key)
	}
	bc.items[key] = bmp
}

func (bc *bitmapCache) Delete(key string) {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	delete(bc.items, key)
}

func (bc *bitmapCache) Clear() {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	bc.items = make(map[string]*fluidui.Bitmap)
	bc.order = nil
}

type controller struct {
	deps   Deps
	closed atomic.Bool

	mu            sync.Mutex
	view          *fluidwin.View
	filterMode    string
	entries       []capturehistory.Entry
	selectedID    string
	previewSeq    uint64
	ocrSeq        uint64
	qrSeq         uint64
	clearArmed    bool
	clearTimer    *time.Timer
	deleteArmedID string
	deleteTimer   *time.Timer
	feedbackSeq   uint64
	feedbackTimer *time.Timer
	batchRunning  bool
	bitmaps       *bitmapCache

	// Header & toolbar reactive properties
	totalBadgeProp       *fluidui.Property[string]
	pinnedBadgeProp      *fluidui.Property[string]
	filteredCountProp    *fluidui.Property[string]
	queryProp            *fluidui.Property[string]
	filterAllVarProp     *fluidui.Property[fluidui.Variant]
	filterPinnedVarProp  *fluidui.Property[fluidui.Variant]
	clearBtnLabelProp    *fluidui.Property[string]
	clearBtnVariantProp  *fluidui.Property[fluidui.Variant]
	batchBtnLabelProp    *fluidui.Property[string]
	batchIdleProp        *fluidui.Property[bool]
	bannerTextProp       *fluidui.Property[string]
	bannerVisibleProp    *fluidui.Property[bool]

	// List reactive properties
	entriesProp    *fluidui.Property[[]capturehistory.Entry]
	selectedProp   *fluidui.Property[capturehistory.Entry]
	hasEntriesProp *fluidui.Property[bool]
	emptyListProp  *fluidui.Property[bool]

	// Detail reactive properties
	hasSelectedProp     *fluidui.Property[bool]
	noSelectedProp      *fluidui.Property[bool]
	detailTitleProp     *fluidui.Property[string]
	detailSubProp       *fluidui.Property[string]
	detailPinnedProp    *fluidui.Property[string]
	previewBmpProp      *fluidui.Property[*fluidui.Bitmap]
	showPreviewBmpProp  *fluidui.Property[bool]
	previewHintProp     *fluidui.Property[string]
	showPreviewHintProp *fluidui.Property[bool]

	// Action reactive properties
	pinBtnLabelProp     *fluidui.Property[string]
	ocrBtnLabelProp     *fluidui.Property[string]
	ocrIdleProp         *fluidui.Property[bool]
	qrBtnLabelProp      *fluidui.Property[string]
	qrIdleProp          *fluidui.Property[bool]
	deleteBtnLabelProp  *fluidui.Property[string]
	deleteBtnVarProp    *fluidui.Property[fluidui.Variant]
	canOpenPathProp     *fluidui.Property[bool]

	// OCR & QR result reactive properties
	showOCRPanelProp *fluidui.Property[bool]
	ocrMetaProp      *fluidui.Property[string]
	ocrTextProp      *fluidui.Property[string]
	hasOCRTextProp   *fluidui.Property[bool]

	showQRPanelProp *fluidui.Property[bool]
	qrMetaProp      *fluidui.Property[string]
	qrTextProp      *fluidui.Property[string]
	hasQRTextProp   *fluidui.Property[bool]

	// Metadata reactive properties
	metaNameProp   *fluidui.Property[string]
	metaDimsProp   *fluidui.Property[string]
	metaSourceProp *fluidui.Property[string]
	metaTimeProp   *fluidui.Property[string]
	metaPathProp   *fluidui.Property[string]
	metaSigProp    *fluidui.Property[string]
}

func newController(deps Deps) *controller {
	c := &controller{
		deps:                deps,
		filterMode:          filterAll,
		bitmaps:             newBitmapCache(bitmapCacheLimit),
		totalBadgeProp:      fluidui.NewProperty("0 张"),
		pinnedBadgeProp:     fluidui.NewProperty("置顶 0"),
		filteredCountProp:   fluidui.NewProperty("0"),
		queryProp:           fluidui.NewProperty(""),
		filterAllVarProp:    fluidui.NewProperty(fluidui.Default),
		filterPinnedVarProp: fluidui.NewProperty(fluidui.Outline),
		clearBtnLabelProp:   fluidui.NewProperty("清理未置顶"),
		clearBtnVariantProp: fluidui.NewProperty(fluidui.Outline),
		batchBtnLabelProp:   fluidui.NewProperty("批量OCR索引"),
		batchIdleProp:       fluidui.NewProperty(deps.ImageIndex != nil),
		bannerTextProp:      fluidui.NewProperty(""),
		bannerVisibleProp:   fluidui.NewProperty(false),
		entriesProp:         fluidui.NewProperty([]capturehistory.Entry(nil)),
		selectedProp:        fluidui.NewProperty(capturehistory.Entry{}),
		hasEntriesProp:      fluidui.NewProperty(false),
		emptyListProp:       fluidui.NewProperty(true),
		hasSelectedProp:     fluidui.NewProperty(false),
		noSelectedProp:      fluidui.NewProperty(true),
		detailTitleProp:     fluidui.NewProperty(""),
		detailSubProp:       fluidui.NewProperty(""),
		detailPinnedProp:    fluidui.NewProperty("未置顶"),
		previewBmpProp:      fluidui.NewProperty[*fluidui.Bitmap](nil),
		showPreviewBmpProp:  fluidui.NewProperty(false),
		previewHintProp:     fluidui.NewProperty(""),
		showPreviewHintProp: fluidui.NewProperty(false),
		pinBtnLabelProp:     fluidui.NewProperty("置顶"),
		ocrBtnLabelProp:     fluidui.NewProperty("OCR 识别"),
		ocrIdleProp:         fluidui.NewProperty(true),
		qrBtnLabelProp:      fluidui.NewProperty("二维码识别"),
		qrIdleProp:          fluidui.NewProperty(true),
		deleteBtnLabelProp:  fluidui.NewProperty("删除"),
		deleteBtnVarProp:    fluidui.NewProperty(fluidui.Outline),
		canOpenPathProp:     fluidui.NewProperty(deps.OpenPath != nil),
		showOCRPanelProp:    fluidui.NewProperty(false),
		ocrMetaProp:         fluidui.NewProperty(""),
		ocrTextProp:         fluidui.NewProperty(""),
		hasOCRTextProp:      fluidui.NewProperty(false),
		showQRPanelProp:     fluidui.NewProperty(false),
		qrMetaProp:          fluidui.NewProperty(""),
		qrTextProp:          fluidui.NewProperty(""),
		hasQRTextProp:       fluidui.NewProperty(false),
		metaNameProp:        fluidui.NewProperty("-"),
		metaDimsProp:        fluidui.NewProperty("-"),
		metaSourceProp:      fluidui.NewProperty("-"),
		metaTimeProp:        fluidui.NewProperty("-"),
		metaPathProp:        fluidui.NewProperty("-"),
		metaSigProp:         fluidui.NewProperty("-"),
	}

	c.queryProp.Watch(func(_ string) {
		if !c.closed.Load() {
			c.Refresh()
		}
	})
	c.selectedProp.Watch(func(sel capturehistory.Entry) {
		if !c.closed.Load() {
			c.handleSelectionChanged(sel)
		}
	})
	return c
}

func (c *controller) attachView(v *fluidwin.View) {
	c.mu.Lock()
	c.view = v
	c.mu.Unlock()

	fluiduiapp.BindBitmap(v.UI, previewBitmapID, c.previewBmpProp)
	bindVariant(v.UI, filterAllBtnID, c.filterAllVarProp)
	bindVariant(v.UI, filterPinnedBtnID, c.filterPinnedVarProp)
	bindVariant(v.UI, clearUnpinnedID, c.clearBtnVariantProp)
	bindVariant(v.UI, deleteEntryBtnID, c.deleteBtnVarProp)

	v.Close = c.close
}

func (c *controller) close() {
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
	if c.feedbackTimer != nil {
		c.feedbackTimer.Stop()
		c.feedbackTimer = nil
	}
	c.view = nil
	c.entries = nil
	c.mu.Unlock()
	c.bitmaps.Clear()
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
		"截图历史",
		"本地截图归档 · 视觉回看与文字提取",
		fluidui.NewBadge("0 张", fluidui.Secondary).BindText(c.totalBadgeProp).NoShrink(),
		fluidui.NewBadge("置顶 0", fluidui.Outline).BindText(c.pinnedBadgeProp).NoShrink(),
	)

	toolbar := fluidui.FlexRow(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Search, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(15)).Height(fluidui.Px(15)).NoShrink(),
			fluidui.Input().
				Placeholder("搜索文件名、尺寸、来源、路径或标签...").
				BindValue(c.queryProp).
				Grow(1),
		).Gap(8).Align(fluidui.AlignCenter).Grow(1).MinWidth(fluidui.Px(180)),
		fluidui.FlexRow(
			fluidui.NewButton("全部", fluidui.ButtonProps{
				Variant: fluidui.Default,
				OnClick: func() { c.setFilter(filterAll) },
			}).ID(filterAllBtnID).Small(),
			fluidui.NewButton("已置顶", fluidui.ButtonProps{
				Variant: fluidui.Outline,
				OnClick: func() { c.setFilter(filterPinned) },
			}).ID(filterPinnedBtnID).Small(),
		).Gap(4).Align(fluidui.AlignCenter).NoShrink(),
		fluidui.NewButton("新建截图", fluidui.ButtonProps{
			Variant: fluidui.Default,
			Icons:   fluidui.IconSlots{Leading: lucide.Camera},
			OnClick: c.triggerNewCapture,
		}).Small().NoShrink(),
		fluidui.NewButton("批量OCR索引", fluidui.ButtonProps{
			Variant: fluidui.Secondary,
			Icons:   fluidui.IconSlots{Leading: lucide.ScanText},
			OnClick: c.triggerBatchOCRIndex,
		}).BindText(c.batchBtnLabelProp).BindEnabled(c.batchIdleProp).Small().NoShrink(),
		fluidui.NewButton("清理未置顶", fluidui.ButtonProps{
			Variant: fluidui.Outline,
			Icons:   fluidui.IconSlots{Leading: lucide.Trash},
			OnClick: c.handleClearUnpinnedClick,
		}).ID(clearUnpinnedID).BindText(c.clearBtnLabelProp).Small().NoShrink(),
	).
		Padding(10, 18).
		Gap(10).
		Align(fluidui.AlignCenter).
		Wrap().
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()

	// Left list pane
	listHeader := fluidui.FlexRow(
		fluidui.Text("截图列表").FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
		fluidui.NewBadge("0", fluidui.Secondary).BindText(c.filteredCountProp).NoShrink(),
	).Align(fluidui.AlignCenter).Padding(4, 6, 8, 6).NoShrink()

	captureList := fluidui.List(c.entriesProp, c.renderRow).
		Key(func(e capturehistory.Entry) string { return e.ID }).
		Select(c.selectedProp).
		Grow(1).
		BindVisible(c.hasEntriesProp)

	emptyList := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Camera, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(24)).Height(fluidui.Px(24)),
		fluidui.Text("没有匹配的截图记录").FontSize(13).Weight(500).Color(fluiduiapp.ColorForeground),
		fluidui.Text("调整搜索关键词或点击上方“新建截图”").FontSize(11.5).Muted(),
	).Center().Gap(6).Grow(1).BindVisible(c.emptyListProp)

	leftPane := fluidui.FlexColumn(
		listHeader,
		captureList,
		emptyList,
	).
		Width(fluidui.Px(330)).
		Padding(12, 12, 12, 16).
		Gap(4).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		ClipContent(true).
		NoShrink()

	// Right detail pane
	detailHeader := fluidui.FlexRow(
		fluidui.FlexColumn(
			fluidui.Text("").BindText(c.detailTitleProp).FontSize(15).Weight(700).Color(fluiduiapp.ColorForeground).Truncate(true),
			fluidui.Text("").BindText(c.detailSubProp).FontSize(12).Muted().Truncate(true),
		).Gap(2).Grow(1).MinWidth(fluidui.Px(0)),
		fluidui.NewBadge("未置顶", fluidui.Secondary).BindText(c.detailPinnedProp).NoShrink(),
	).Gap(10).Align(fluidui.AlignCenter).NoShrink()

	previewBox := fluidui.FlexColumn(
		fluidui.Image(nil).
			ID(previewBitmapID).
			Fit(fluidui.ImageContain).
			Width(fluidui.Percent(100)).
			Height(fluidui.Px(260)).
			Radius(8).
			BindVisible(c.showPreviewBmpProp),
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Image, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(18)).Height(fluidui.Px(18)).NoShrink(),
			fluidui.Text("").BindText(c.previewHintProp).FontSize(12.5).Muted(),
		).Center().Gap(8).Height(fluidui.Px(140)).BindVisible(c.showPreviewHintProp),
	).
		Padding(10).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	actionBar := fluidui.FlexRow(
		fluidui.NewButton("贴图", fluidui.ButtonProps{
			Variant: fluidui.Default,
			Icons:   fluidui.IconSlots{Leading: lucide.Pin},
			OnClick: c.pinSelectedToScreen,
		}).Small(),
		fluidui.NewButton("复制图片", fluidui.ButtonProps{
			Variant: fluidui.Outline,
			Icons:   fluidui.IconSlots{Leading: lucide.Copy},
			OnClick: c.copySelectedImage,
		}).Small(),
		fluidui.NewButton("复制路径", fluidui.ButtonProps{
			Variant: fluidui.Outline,
			Icons:   fluidui.IconSlots{Leading: lucide.Copy},
			OnClick: c.copySelectedPath,
		}).Small(),
		fluidui.NewButton("打开文件", fluidui.ButtonProps{
			Variant: fluidui.Outline,
			Icons:   fluidui.IconSlots{Leading: lucide.FolderOpen},
			OnClick: c.openSelectedPath,
		}).Small().BindVisible(c.canOpenPathProp),
		fluidui.NewButton("置顶", fluidui.ButtonProps{
			Variant: fluidui.Outline,
			Icons:   fluidui.IconSlots{Leading: lucide.Pin},
			OnClick: c.toggleSelectedPin,
		}).BindText(c.pinBtnLabelProp).Small(),
		fluidui.NewButton("OCR 识别", fluidui.ButtonProps{
			Variant: fluidui.Secondary,
			Icons:   fluidui.IconSlots{Leading: lucide.FileText},
			OnClick: c.runOCRForSelected,
		}).BindText(c.ocrBtnLabelProp).BindEnabled(c.ocrIdleProp).Small(),
		fluidui.NewButton("二维码识别", fluidui.ButtonProps{
			Variant: fluidui.Secondary,
			Icons:   fluidui.IconSlots{Leading: lucide.QrCode},
			OnClick: c.runQRForSelected,
		}).BindText(c.qrBtnLabelProp).BindEnabled(c.qrIdleProp).Small(),
		fluidui.NewButton("删除", fluidui.ButtonProps{
			Variant: fluidui.Outline,
			Icons:   fluidui.IconSlots{Leading: lucide.Trash},
			OnClick: c.handleDeleteSelectedClick,
		}).ID(deleteEntryBtnID).BindText(c.deleteBtnLabelProp).Small(),
	).Gap(8).Wrap().NoShrink()

	ocrPanel := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.FileText, fluidui.IconOptions{Color: fluiduiapp.ColorPrimary}).Width(fluidui.Px(15)).Height(fluidui.Px(15)).NoShrink(),
			fluidui.Text("OCR 识别结果").FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).NoShrink(),
			fluidui.Text("").BindText(c.ocrMetaProp).FontSize(11.5).Muted().Grow(1).Truncate(true),
			fluidui.NewButton("复制 OCR 文本", fluidui.ButtonProps{
				Variant: fluidui.Outline,
				Icons:   fluidui.IconSlots{Leading: lucide.Copy},
				OnClick: c.copyOCRText,
			}).BindEnabled(c.hasOCRTextProp).Small().NoShrink(),
		).Gap(8).Align(fluidui.AlignCenter),
		readOnlyTextarea(c.ocrTextProp, "OCR 识别文本将显示在此处", 120),
	).
		Padding(12).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		BindVisible(c.showOCRPanelProp).
		NoShrink()

	qrPanel := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.QrCode, fluidui.IconOptions{Color: fluiduiapp.ColorInfo}).Width(fluidui.Px(15)).Height(fluidui.Px(15)).NoShrink(),
			fluidui.Text("二维码识别").FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).NoShrink(),
			fluidui.Text("").BindText(c.qrMetaProp).FontSize(11.5).Muted().Grow(1).Truncate(true),
			fluidui.NewButton("复制二维码", fluidui.ButtonProps{
				Variant: fluidui.Outline,
				Icons:   fluidui.IconSlots{Leading: lucide.Copy},
				OnClick: c.copyQRText,
			}).BindEnabled(c.hasQRTextProp).Small().NoShrink(),
		).Gap(8).Align(fluidui.AlignCenter),
		readOnlyTextarea(c.qrTextProp, "二维码内容将显示在此处", 68),
	).
		Padding(12).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		BindVisible(c.showQRPanelProp).
		NoShrink()

	metaCard := fluidui.FlexColumn(
		fluidui.Text("截图信息").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground),
		metaRow("文件名", c.metaNameProp),
		metaRow("尺寸与大小", c.metaDimsProp),
		metaRow("来源", c.metaSourceProp),
		metaRow("创建时间", c.metaTimeProp),
		metaRow("文件路径", c.metaPathProp),
		metaRow("内容签名", c.metaSigProp),
	).
		Padding(12).
		Gap(6).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	detailScroll := fluidui.ScrollArea(
		fluidui.FlexColumn(
			detailHeader,
			previewBox,
			actionBar,
			ocrPanel,
			qrPanel,
			metaCard,
		).Gap(12).Padding(0, 4, 12, 0).Fluid(),
	).Grow(1).BindVisible(c.hasSelectedProp)

	detailEmpty := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Image, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(26)).Height(fluidui.Px(26)),
		fluidui.Text("选择一张截图查看详情").FontSize(13.5).Weight(600).Color(fluiduiapp.ColorForeground),
		fluidui.Text("支持贴图、复制图片/路径、OCR 文字识别与二维码识别").FontSize(12).Muted(),
	).Center().Gap(8).Grow(1).BindVisible(c.noSelectedProp)

	rightPane := fluidui.FlexColumn(
		detailScroll,
		detailEmpty,
	).
		Grow(1).
		Padding(14, 18).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		ClipContent(true)

	workspace := fluidui.FlexRow(
		leftPane,
		fluiduiapp.DividerV(),
		rightPane,
	).Grow(1).ClipContent(true)

	return fluidui.FlexColumn(
		header,
		fluiduiapp.DividerH(),
		toolbar,
		fluiduiapp.DividerH(),
		workspace,
		fluiduiapp.FloatingTip("capture-banner", c.bannerTextProp, c.bannerVisibleProp),
	).Fill().Background(fluidui.Solid(fluiduiapp.ColorShellBg))
}

func (c *controller) renderRow(e capturehistory.Entry) fluidui.Element {
	icon := lucide.Image
	iconColor := fluiduiapp.ColorMuted
	if e.Pinned {
		icon = lucide.Pin
		iconColor = fluiduiapp.ColorPrimary
	}

	iconBox := fluidui.FlexRow(
		fluidui.NewIcon(icon, fluidui.IconOptions{Color: iconColor, StrokeWidth: 1.9}).Width(fluidui.Px(16)).Height(fluidui.Px(16)),
	).
		Width(fluidui.Px(30)).
		Height(fluidui.Px(30)).
		Center().
		Radius(8).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	titleChildren := []fluidui.Element{
		fluidui.Text(captureFilename(e)).FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1).Truncate(true),
	}
	if e.Pinned {
		titleChildren = append(titleChildren, fluidui.NewBadge("置顶", fluidui.Secondary).NoShrink())
	}

	meta := fmt.Sprintf("%s · %s · %s", formatDimensions(e.Width, e.Height), fluiduiapp.FormatTimestamp(e.CreatedAt), fluiduiapp.FormatBytes(e.Bytes))
	textCol := fluidui.FlexColumn(
		fluidui.FlexRow(titleChildren...).Gap(6).Align(fluidui.AlignCenter),
		fluidui.Text(meta).FontSize(11).Muted().Truncate(true),
	).Gap(2).Grow(1).MinWidth(fluidui.Px(0))

	return fluidui.FlexRow(iconBox, textCol).
		Padding(6, 8).
		Gap(10).
		Align(fluidui.AlignCenter).
		Fluid()
}

// Refresh reloads capture entries and status from the backend service.
func (c *controller) Refresh() {
	if c.closed.Load() {
		return
	}
	c.mu.Lock()
	mode := c.filterMode
	prevSelectedID := c.selectedID
	svc := c.deps.Capture
	c.mu.Unlock()

	query := strings.TrimSpace(c.queryProp.Get())
	var (
		all     []capturehistory.Entry
		status  capturehistory.Status
		total   int
		pinnedN int
	)
	if svc != nil {
		status = svc.Status()
		total = status.Count
		pinnedN = status.PinnedCount
		all = svc.List(query, 500)
	}

	filtered := filterEntries(all, mode)
	c.totalBadgeProp.Set(fmt.Sprintf("%d 张", total))
	c.pinnedBadgeProp.Set(fmt.Sprintf("置顶 %d", pinnedN))
	c.filteredCountProp.Set(fmt.Sprintf("%d", len(filtered)))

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

	c.mu.Lock()
	c.entries = filtered
	c.selectedID = nextSel.ID
	c.mu.Unlock()

	c.entriesProp.Set(filtered)
	c.hasEntriesProp.Set(len(filtered) > 0)
	c.emptyListProp.Set(len(filtered) == 0)
	c.selectedProp.Set(nextSel)
	c.syncDetail(nextSel, prevSelectedID != nextSel.ID)
	c.invalidate()
}

func (c *controller) setFilter(mode string) {
	c.mu.Lock()
	if c.filterMode == mode {
		c.mu.Unlock()
		return
	}
	c.filterMode = mode
	c.mu.Unlock()

	if mode == filterPinned {
		c.filterAllVarProp.Set(fluidui.Outline)
		c.filterPinnedVarProp.Set(fluidui.Default)
	} else {
		c.filterAllVarProp.Set(fluidui.Default)
		c.filterPinnedVarProp.Set(fluidui.Outline)
	}
	c.Refresh()
}

func (c *controller) handleSelectionChanged(sel capturehistory.Entry) {
	c.mu.Lock()
	changed := c.selectedID != sel.ID
	c.selectedID = sel.ID
	c.mu.Unlock()
	if changed {
		c.disarmDelete()
	}
	c.syncDetail(sel, changed)
}

func (c *controller) syncDetail(sel capturehistory.Entry, selectionChanged bool) {
	if sel.ID == "" {
		c.hasSelectedProp.Set(false)
		c.noSelectedProp.Set(true)
		c.previewBmpProp.Set(nil)
		c.showPreviewBmpProp.Set(false)
		c.showPreviewHintProp.Set(false)
		c.showOCRPanelProp.Set(false)
		c.showQRPanelProp.Set(false)
		return
	}

	c.hasSelectedProp.Set(true)
	c.noSelectedProp.Set(false)
	c.detailTitleProp.Set(captureFilename(sel))
	c.detailSubProp.Set(fmt.Sprintf("%s · %s · %s · %s",
		formatDimensions(sel.Width, sel.Height),
		fluiduiapp.FormatBytes(sel.Bytes),
		nonEmpty(sel.Source, "capture"),
		fluiduiapp.FormatTimestamp(sel.CreatedAt),
	))
	if sel.Pinned {
		c.detailPinnedProp.Set("已置顶")
		c.pinBtnLabelProp.Set("取消置顶")
	} else {
		c.detailPinnedProp.Set("未置顶")
		c.pinBtnLabelProp.Set("置顶")
	}

	c.metaNameProp.Set(captureFilename(sel))
	c.metaDimsProp.Set(fmt.Sprintf("%s · %s", formatDimensions(sel.Width, sel.Height), fluiduiapp.FormatBytes(sel.Bytes)))
	c.metaSourceProp.Set(nonEmpty(sel.Source, "-"))
	c.metaTimeProp.Set(fluiduiapp.FormatTimestamp(sel.CreatedAt))
	c.metaPathProp.Set(nonEmpty(sel.ImagePath, "-"))
	c.metaSigProp.Set(nonEmpty(sel.Signature, "-"))

	if selectionChanged || c.previewBmpProp.Get() == nil {
		if selectionChanged {
			c.showOCRPanelProp.Set(false)
			c.ocrMetaProp.Set("")
			c.ocrTextProp.Set("")
			c.hasOCRTextProp.Set(false)
			c.showQRPanelProp.Set(false)
			c.qrMetaProp.Set("")
			c.qrTextProp.Set("")
			c.hasQRTextProp.Set(false)
		}
		c.loadPreviewAsync(sel.ID)
	}
}

func (c *controller) loadPreviewAsync(id string) {
	if id == "" || c.deps.Capture == nil {
		c.previewBmpProp.Set(nil)
		c.showPreviewBmpProp.Set(false)
		c.previewHintProp.Set("截图预览不可用")
		c.showPreviewHintProp.Set(true)
		return
	}

	if bmp, ok := c.bitmaps.Get(id); ok && bmp != nil {
		c.previewBmpProp.Set(bmp)
		c.showPreviewBmpProp.Set(true)
		c.showPreviewHintProp.Set(false)
		return
	}

	c.mu.Lock()
	c.previewSeq++
	seq := c.previewSeq
	svc := c.deps.Capture
	c.mu.Unlock()

	c.previewBmpProp.Set(nil)
	c.showPreviewBmpProp.Set(false)
	c.previewHintProp.Set("正在加载预览图...")
	c.showPreviewHintProp.Set(true)

	go func() {
		if c.closed.Load() {
			return
		}
		thumbURL := svc.ThumbnailDataURL(id)
		var shownThumb bool
		if thumbURL != "" {
			if bmp := fluiduiapp.DecodeDataURLBitmap(thumbURL); bmp != nil {
				if c.isPreviewCurrent(seq, id) {
					c.previewBmpProp.Set(bmp)
					c.showPreviewBmpProp.Set(true)
					c.showPreviewHintProp.Set(false)
					c.invalidate()
					shownThumb = true
				}
			}
		}

		fullURL := svc.ImageDataURL(id)
		if fullURL != "" && fullURL != thumbURL {
			if bmp := fluiduiapp.DecodeDataURLBitmap(fullURL); bmp != nil {
				c.bitmaps.Set(id, bmp)
				if c.isPreviewCurrent(seq, id) {
					c.previewBmpProp.Set(bmp)
					c.showPreviewBmpProp.Set(true)
					c.showPreviewHintProp.Set(false)
					c.invalidate()
				}
				return
			}
		} else if shownThumb {
			if bmp := c.previewBmpProp.Get(); bmp != nil {
				c.bitmaps.Set(id, bmp)
			}
			return
		}

		if !shownThumb && c.isPreviewCurrent(seq, id) {
			c.previewBmpProp.Set(nil)
			c.showPreviewBmpProp.Set(false)
			c.previewHintProp.Set("无法读取截图预览")
			c.showPreviewHintProp.Set(true)
			c.invalidate()
		}
	}()
}

func (c *controller) isPreviewCurrent(seq uint64, id string) bool {
	if c.closed.Load() {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.previewSeq == seq && c.selectedID == id
}

func (c *controller) currentSelected() capturehistory.Entry {
	sel := c.selectedProp.Get()
	if sel.ID != "" {
		return sel
	}
	c.mu.Lock()
	id := c.selectedID
	entries := c.entries
	c.mu.Unlock()
	for _, e := range entries {
		if e.ID == id {
			return e
		}
	}
	return capturehistory.Entry{}
}

func (c *controller) triggerNewCapture() {
	if c.deps.OpenCaptureOverlay != nil {
		if c.deps.OpenCaptureOverlay() {
			c.showFeedback("已启动区域截图")
			return
		}
	}
	if c.deps.Capture == nil {
		c.showFeedback("截图服务不可用")
		return
	}
	c.showFeedback("正在捕获屏幕...")
	go func() {
		status := c.deps.Capture.CaptureScreen("capture_center")
		if c.closed.Load() {
			return
		}
		if status.LastCaptureError != "" {
			c.showFeedback("截图失败：" + status.LastCaptureError)
		} else {
			c.showFeedback("已保存新截图")
		}
		c.Refresh()
	}()
}

func (c *controller) triggerBatchOCRIndex() {
	if c.deps.ImageIndex == nil {
		c.showFeedback("图片 OCR 索引服务不可用")
		return
	}
	c.mu.Lock()
	if c.batchRunning {
		c.mu.Unlock()
		return
	}
	c.batchRunning = true
	c.mu.Unlock()

	c.batchIdleProp.Set(false)
	c.batchBtnLabelProp.Set("索引中...")
	c.showFeedback("正在批量执行本地 OCR 索引...")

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
		c.batchIdleProp.Set(true)
		c.batchBtnLabelProp.Set("批量OCR索引")
		msg := fmt.Sprintf("批量 OCR 索引完成：新增 %d，跳过 %d，失败 %d", res.Indexed, res.Skipped, res.Failed)
		if res.Failed > 0 && res.LastError != "" {
			msg += "（" + res.LastError + "）"
		}
		c.showFeedback(msg)
		c.invalidate()
	}()
}

func (c *controller) handleClearUnpinnedClick() {
	if c.deps.Capture == nil {
		c.showFeedback("截图历史服务不可用")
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
		c.clearBtnLabelProp.Set("确认清理")
		c.clearBtnVariantProp.Set(fluidui.Destructive)
		c.showFeedback("再次点击“确认清理”将删除所有未置顶截图")
		c.invalidate()
		return
	}
	c.mu.Unlock()

	c.disarmClear()
	c.deps.Capture.ClearUnpinned()
	c.bitmaps.Clear()
	c.showFeedback("已清理所有未置顶截图")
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
		c.clearBtnLabelProp.Set("清理未置顶")
		c.clearBtnVariantProp.Set(fluidui.Outline)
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
		c.deleteBtnLabelProp.Set("确认删除")
		c.deleteBtnVarProp.Set(fluidui.Destructive)
		c.showFeedback("再次点击“确认删除”以移除该截图")
		c.invalidate()
		return
	}
	c.mu.Unlock()

	c.disarmDelete()
	c.deps.Capture.Delete(sel.ID)
	c.bitmaps.Delete(sel.ID)
	c.showFeedback("已删除截图")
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
		c.deleteBtnLabelProp.Set("删除")
		c.deleteBtnVarProp.Set(fluidui.Outline)
		c.invalidate()
	}
}

func (c *controller) pinSelectedToScreen() {
	sel := c.currentSelected()
	if sel.ID == "" {
		return
	}
	if c.deps.Pinned == nil {
		c.showFeedback("贴图服务不可用")
		return
	}
	go func() {
		res := c.deps.Pinned.OpenCapture(sel.ID)
		if c.closed.Load() {
			return
		}
		if res.OK {
			c.showFeedback("已创建桌面贴图")
		} else {
			c.showFeedback(nonEmpty(res.Message, "创建贴图失败"))
		}
	}()
}

func (c *controller) copySelectedImage() {
	sel := c.currentSelected()
	if sel.ID == "" || strings.TrimSpace(sel.ImagePath) == "" {
		c.showFeedback("截图文件不存在")
		return
	}
	go func() {
		if err := clipboardhistory.WriteImageToSystemClipboard(sel.ImagePath); err != nil {
			if !c.closed.Load() {
				c.showFeedback("复制图片失败：" + err.Error())
			}
			return
		}
		if !c.closed.Load() {
			c.showFeedback("截图图片已复制到剪贴板")
		}
	}()
}

func (c *controller) copySelectedPath() {
	sel := c.currentSelected()
	if sel.ID == "" || strings.TrimSpace(sel.ImagePath) == "" {
		return
	}
	if c.copyText(sel.ImagePath) {
		c.showFeedback("已复制文件路径")
	} else {
		c.showFeedback("复制路径失败")
	}
}

func (c *controller) openSelectedPath() {
	sel := c.currentSelected()
	if sel.ID == "" || strings.TrimSpace(sel.ImagePath) == "" || c.deps.OpenPath == nil {
		return
	}
	c.deps.OpenPath(sel.ImagePath)
}

func (c *controller) toggleSelectedPin() {
	sel := c.currentSelected()
	if sel.ID == "" || c.deps.Capture == nil {
		return
	}
	nextPinned := !sel.Pinned
	c.deps.Capture.TogglePin(sel.ID)
	if nextPinned {
		c.showFeedback("已置顶截图")
	} else {
		c.showFeedback("已取消置顶")
	}
	c.Refresh()
}

func (c *controller) runOCRForSelected() {
	sel := c.currentSelected()
	if sel.ID == "" {
		return
	}
	if c.deps.OCR == nil {
		c.showFeedback("OCR 服务不可用")
		return
	}

	c.mu.Lock()
	c.ocrSeq++
	seq := c.ocrSeq
	c.mu.Unlock()

	c.ocrIdleProp.Set(false)
	c.ocrBtnLabelProp.Set("OCR 中...")
	c.showOCRPanelProp.Set(true)
	c.ocrMetaProp.Set("正在识别文字...")
	c.ocrTextProp.Set("")
	c.hasOCRTextProp.Set(false)

	go func() {
		res := c.deps.OCR.RecognizeCapture(sel.ID)
		c.mu.Lock()
		current := !c.closed.Load() && c.ocrSeq == seq && c.selectedID == sel.ID
		c.mu.Unlock()
		if c.closed.Load() {
			return
		}
		c.ocrIdleProp.Set(true)
		c.ocrBtnLabelProp.Set("OCR 识别")
		if !current {
			c.invalidate()
			return
		}
		c.showOCRPanelProp.Set(true)
		if res.OK {
			meta := fmt.Sprintf("%s · %dms", nonEmpty(res.Provider, "OCR"), res.ElapsedMs)
			if len(res.Lines) > 0 {
				meta += fmt.Sprintf(" · %d 行", len(res.Lines))
			}
			c.ocrMetaProp.Set(meta)
			text := strings.TrimSpace(res.Text)
			if text == "" {
				c.ocrTextProp.Set("未识别到文字")
				c.hasOCRTextProp.Set(false)
				c.showFeedback("OCR 完成：未识别到文字")
			} else {
				c.ocrTextProp.Set(text)
				c.hasOCRTextProp.Set(true)
				c.showFeedback("OCR 识别完成")
			}
		} else {
			errMsg := nonEmpty(res.Error, "OCR 识别失败")
			c.ocrMetaProp.Set("识别失败")
			c.ocrTextProp.Set(errMsg)
			c.hasOCRTextProp.Set(false)
			c.showFeedback("OCR 失败：" + errMsg)
		}
		c.invalidate()
	}()
}

func (c *controller) copyOCRText() {
	text := strings.TrimSpace(c.ocrTextProp.Get())
	if text == "" || !c.hasOCRTextProp.Get() {
		return
	}
	if c.copyText(text) {
		c.showFeedback("已复制 OCR 文本")
	} else {
		c.showFeedback("复制 OCR 文本失败")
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
	c.mu.Unlock()

	c.qrIdleProp.Set(false)
	c.qrBtnLabelProp.Set("识别中...")
	c.showQRPanelProp.Set(true)
	c.qrMetaProp.Set("正在解析二维码...")
	c.qrTextProp.Set("")
	c.hasQRTextProp.Set(false)

	go func() {
		var res qrscan.Result
		if c.deps.QRScan != nil {
			res = c.deps.QRScan.DecodeCapture(sel.ID)
		} else {
			res = qrscan.DecodeImagePath(sel.ImagePath)
		}
		c.mu.Lock()
		current := !c.closed.Load() && c.qrSeq == seq && c.selectedID == sel.ID
		c.mu.Unlock()
		if c.closed.Load() {
			return
		}
		c.qrIdleProp.Set(true)
		c.qrBtnLabelProp.Set("二维码识别")
		if !current {
			c.invalidate()
			return
		}
		c.showQRPanelProp.Set(true)
		if res.OK {
			c.qrMetaProp.Set(nonEmpty(res.Format, "QR_CODE"))
			c.qrTextProp.Set(res.Text)
			c.hasQRTextProp.Set(strings.TrimSpace(res.Text) != "")
			c.showFeedback("已识别二维码内容")
		} else {
			errMsg := nonEmpty(res.Error, "未识别到二维码")
			c.qrMetaProp.Set("未识别")
			c.qrTextProp.Set(errMsg)
			c.hasQRTextProp.Set(false)
			c.showFeedback(errMsg)
		}
		c.invalidate()
	}()
}

func (c *controller) copyQRText() {
	text := strings.TrimSpace(c.qrTextProp.Get())
	if text == "" || !c.hasQRTextProp.Get() {
		return
	}
	if c.copyText(text) {
		c.showFeedback("已复制二维码内容")
	} else {
		c.showFeedback("复制二维码内容失败")
	}
}

func (c *controller) copyText(text string) bool {
	if c.deps.CopyText != nil {
		return c.deps.CopyText(text)
	}
	return clipboardhistory.WriteTextToSystemClipboard(text) == nil
}

func (c *controller) showFeedback(message string) {
	if c.closed.Load() {
		return
	}
	c.mu.Lock()
	c.feedbackSeq++
	seq := c.feedbackSeq
	if c.feedbackTimer != nil {
		c.feedbackTimer.Stop()
	}
	c.feedbackTimer = time.AfterFunc(feedbackDuration, func() {
		c.mu.Lock()
		stillSame := c.feedbackSeq == seq
		c.mu.Unlock()
		if stillSame && !c.closed.Load() {
			c.bannerVisibleProp.Set(false)
			c.invalidate()
		}
	})
	c.mu.Unlock()

	c.bannerTextProp.Set(message)
	c.bannerVisibleProp.Set(strings.TrimSpace(message) != "")
	c.invalidate()
}

func filterEntries(entries []capturehistory.Entry, mode string) []capturehistory.Entry {
	if mode != filterPinned {
		return entries
	}
	out := make([]capturehistory.Entry, 0, len(entries))
	for _, e := range entries {
		if e.Pinned {
			out = append(out, e)
		}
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

func metaRow(label string, valueProp *fluidui.Property[string]) fluidui.Element {
	return fluidui.FlexRow(
		fluidui.Text(label).FontSize(11.5).Muted().Width(fluidui.Px(76)).NoShrink(),
		fluidui.Text("").BindText(valueProp).FontSize(12).Color(fluiduiapp.ColorForeground).Grow(1).Truncate(true),
	).Gap(8).Align(fluidui.AlignCenter)
}

func readOnlyTextarea(prop *fluidui.Property[string], placeholder string, height float64) fluidui.Element {
	el := fluidui.Textarea().
		Placeholder(placeholder).
		BindValue(prop).
		WithFontFamily(fluidui.MonospaceFont).
		FontSize(12.5).
		Height(fluidui.Px(height)).
		Width(fluidui.Percent(100))
	if el.Widget != nil {
		el.Widget.ReadOnly = true
	}
	return el
}

func bindVariant(ui *fluidui.UI, id string, prop *fluidui.Property[fluidui.Variant]) {
	if ui == nil || prop == nil || id == "" {
		return
	}
	_, _ = fluidui.Bind(ui, id, prop, fluidui.Target[fluidui.Variant]{
		Name:   "variant",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, v fluidui.Variant) error {
			w.Variant = v
			return nil
		},
	})
}

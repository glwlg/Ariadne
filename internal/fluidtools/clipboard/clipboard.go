package clipboard

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"fancun/internal/clipboardhistory"
	"fancun/internal/fluiduiapp"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	fluidwin "github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

const (
	kindAll    = "all"
	kindText   = "text"
	kindImage  = "image"
	kindPinned = "pinned"

	confirmWindow    = 3500 * time.Millisecond
	feedbackDuration = 3200 * time.Millisecond
	bitmapCacheLimit = 6

	previewBitmapID   = "clipboard-detail-preview-bmp"
	filterAllBtnID    = "clipboard-filter-all-btn"
	filterTextBtnID   = "clipboard-filter-text-btn"
	filterImageBtnID  = "clipboard-filter-image-btn"
	filterPinnedBtnID = "clipboard-filter-pinned-btn"
	clearUnpinnedID   = "clipboard-clear-unpinned-btn"
	deleteEntryBtnID  = "clipboard-delete-entry-btn"
)

// Deps holds backend services and callbacks for the Clipboard History Center window.
type Deps struct {
	Clipboard *clipboardhistory.Service
	Pinned    *pinnedimage.Service
	OCR       *ocr.Service
	CopyText  func(string) bool
}

// NewContent constructs the GPU-rendered FluidUI content for the Clipboard History Center.
// The returned func triggers an on-demand refresh (safe to invoke anytime, including when re-showing the window).
func NewContent(deps Deps) (application.Content, func()) {
	c := newController(deps)
	c.Refresh()

	if deps.Clipboard != nil {
		clipboardhistory.RegisterChangeHandler(deps.Clipboard, func() {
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
	kindFilter    string
	entries       []clipboardhistory.Entry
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
	bitmaps       *bitmapCache

	// Header & toolbar reactive properties
	totalBadgeProp       *fluidui.Property[string]
	pinnedBadgeProp      *fluidui.Property[string]
	imageBadgeProp       *fluidui.Property[string]
	watcherBadgeProp     *fluidui.Property[string]
	filteredCountProp    *fluidui.Property[string]
	queryProp            *fluidui.Property[string]
	filterAllVarProp     *fluidui.Property[fluidui.Variant]
	filterTextVarProp    *fluidui.Property[fluidui.Variant]
	filterImageVarProp   *fluidui.Property[fluidui.Variant]
	filterPinnedVarProp  *fluidui.Property[fluidui.Variant]
	clearBtnLabelProp    *fluidui.Property[string]
	clearBtnVariantProp  *fluidui.Property[fluidui.Variant]
	bannerTextProp       *fluidui.Property[string]
	bannerVisibleProp    *fluidui.Property[bool]

	// List reactive properties
	entriesProp    *fluidui.Property[[]clipboardhistory.Entry]
	selectedProp   *fluidui.Property[clipboardhistory.Entry]
	hasEntriesProp *fluidui.Property[bool]
	emptyListProp  *fluidui.Property[bool]

	// Detail reactive properties
	hasSelectedProp     *fluidui.Property[bool]
	noSelectedProp      *fluidui.Property[bool]
	detailKindBadgeProp *fluidui.Property[string]
	detailTitleProp     *fluidui.Property[string]
	detailSubProp       *fluidui.Property[string]
	detailPinnedProp    *fluidui.Property[string]
	isTextProp          *fluidui.Property[bool]
	isImageProp         *fluidui.Property[bool]
	detailTextProp      *fluidui.Property[string]
	previewBmpProp      *fluidui.Property[*fluidui.Bitmap]
	showPreviewBmpProp  *fluidui.Property[bool]
	previewHintProp     *fluidui.Property[string]
	showPreviewHintProp *fluidui.Property[bool]
	imageCaptionProp    *fluidui.Property[string]

	// Action reactive properties
	copyBtnLabelProp   *fluidui.Property[string]
	pinBtnLabelProp    *fluidui.Property[string]
	ocrBtnLabelProp    *fluidui.Property[string]
	ocrIdleProp        *fluidui.Property[bool]
	qrBtnLabelProp     *fluidui.Property[string]
	qrIdleProp         *fluidui.Property[bool]
	deleteBtnLabelProp *fluidui.Property[string]
	deleteBtnVarProp   *fluidui.Property[fluidui.Variant]

	// Inline OCR & QR output
	showOCRPanelProp *fluidui.Property[bool]
	ocrMetaProp      *fluidui.Property[string]
	ocrTextProp      *fluidui.Property[string]
	hasOCRTextProp   *fluidui.Property[bool]

	showQRPanelProp *fluidui.Property[bool]
	qrMetaProp      *fluidui.Property[string]
	qrTextProp      *fluidui.Property[string]
	hasQRTextProp   *fluidui.Property[bool]

	// Metadata
	metaTypeProp   *fluidui.Property[string]
	metaSourceProp *fluidui.Property[string]
	metaSizeProp   *fluidui.Property[string]
	metaTimeProp   *fluidui.Property[string]
	metaPathProp   *fluidui.Property[string]
	metaSigProp    *fluidui.Property[string]
}

func newController(deps Deps) *controller {
	c := &controller{
		deps:                deps,
		kindFilter:          kindAll,
		bitmaps:             newBitmapCache(bitmapCacheLimit),
		totalBadgeProp:      fluidui.NewProperty("0 条"),
		pinnedBadgeProp:     fluidui.NewProperty("置顶 0"),
		imageBadgeProp:      fluidui.NewProperty("图片 0"),
		watcherBadgeProp:    fluidui.NewProperty("监听暂停"),
		filteredCountProp:   fluidui.NewProperty("0"),
		queryProp:           fluidui.NewProperty(""),
		filterAllVarProp:    fluidui.NewProperty(fluidui.Default),
		filterTextVarProp:   fluidui.NewProperty(fluidui.Outline),
		filterImageVarProp:  fluidui.NewProperty(fluidui.Outline),
		filterPinnedVarProp: fluidui.NewProperty(fluidui.Outline),
		clearBtnLabelProp:   fluidui.NewProperty("清理未置顶"),
		clearBtnVariantProp: fluidui.NewProperty(fluidui.Outline),
		bannerTextProp:      fluidui.NewProperty(""),
		bannerVisibleProp:   fluidui.NewProperty(false),
		entriesProp:         fluidui.NewProperty([]clipboardhistory.Entry(nil)),
		selectedProp:        fluidui.NewProperty(clipboardhistory.Entry{}),
		hasEntriesProp:      fluidui.NewProperty(false),
		emptyListProp:       fluidui.NewProperty(true),
		hasSelectedProp:     fluidui.NewProperty(false),
		noSelectedProp:      fluidui.NewProperty(true),
		detailKindBadgeProp: fluidui.NewProperty("文本"),
		detailTitleProp:     fluidui.NewProperty(""),
		detailSubProp:       fluidui.NewProperty(""),
		detailPinnedProp:    fluidui.NewProperty("未置顶"),
		isTextProp:          fluidui.NewProperty(false),
		isImageProp:         fluidui.NewProperty(false),
		detailTextProp:      fluidui.NewProperty(""),
		previewBmpProp:      fluidui.NewProperty[*fluidui.Bitmap](nil),
		showPreviewBmpProp:  fluidui.NewProperty(false),
		previewHintProp:     fluidui.NewProperty(""),
		showPreviewHintProp: fluidui.NewProperty(false),
		imageCaptionProp:    fluidui.NewProperty(""),
		copyBtnLabelProp:    fluidui.NewProperty("复制文本"),
		pinBtnLabelProp:     fluidui.NewProperty("置顶"),
		ocrBtnLabelProp:     fluidui.NewProperty("OCR 识别"),
		ocrIdleProp:         fluidui.NewProperty(true),
		qrBtnLabelProp:      fluidui.NewProperty("二维码识别"),
		qrIdleProp:          fluidui.NewProperty(true),
		deleteBtnLabelProp:  fluidui.NewProperty("删除"),
		deleteBtnVarProp:    fluidui.NewProperty(fluidui.Outline),
		showOCRPanelProp:    fluidui.NewProperty(false),
		ocrMetaProp:         fluidui.NewProperty(""),
		ocrTextProp:         fluidui.NewProperty(""),
		hasOCRTextProp:      fluidui.NewProperty(false),
		showQRPanelProp:     fluidui.NewProperty(false),
		qrMetaProp:          fluidui.NewProperty(""),
		qrTextProp:          fluidui.NewProperty(""),
		hasQRTextProp:       fluidui.NewProperty(false),
		metaTypeProp:        fluidui.NewProperty("-"),
		metaSourceProp:      fluidui.NewProperty("-"),
		metaSizeProp:        fluidui.NewProperty("-"),
		metaTimeProp:        fluidui.NewProperty("-"),
		metaPathProp:        fluidui.NewProperty("-"),
		metaSigProp:         fluidui.NewProperty("-"),
	}

	c.queryProp.Watch(func(_ string) {
		if !c.closed.Load() {
			c.Refresh()
		}
	})
	c.selectedProp.Watch(func(sel clipboardhistory.Entry) {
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
	bindVariant(v.UI, filterTextBtnID, c.filterTextVarProp)
	bindVariant(v.UI, filterImageBtnID, c.filterImageVarProp)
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
		"剪贴板历史",
		"本地文本与图片时间线 · 置顶复用",
		fluidui.NewBadge("0 条", fluidui.Secondary).BindText(c.totalBadgeProp).NoShrink(),
		fluidui.NewBadge("置顶 0", fluidui.Outline).BindText(c.pinnedBadgeProp).NoShrink(),
		fluidui.NewBadge("图片 0", fluidui.Outline).BindText(c.imageBadgeProp).NoShrink(),
		fluidui.NewBadge("监听暂停", fluidui.Secondary).BindText(c.watcherBadgeProp).NoShrink(),
	)

	toolbar := fluidui.FlexRow(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Search, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(15)).Height(fluidui.Px(15)).NoShrink(),
			fluidui.Input().
				Placeholder("搜索剪贴板文本、JSON、URL、命令或路径...").
				BindValue(c.queryProp).
				Grow(1),
		).Gap(8).Align(fluidui.AlignCenter).Grow(1).MinWidth(fluidui.Px(180)),
		fluidui.FlexRow(
			fluidui.NewButton("全部", fluidui.ButtonProps{
				Variant: fluidui.Default,
				OnClick: func() { c.setKindFilter(kindAll) },
			}).ID(filterAllBtnID).Small(),
			fluidui.NewButton("文本", fluidui.ButtonProps{
				Variant: fluidui.Outline,
				OnClick: func() { c.setKindFilter(kindText) },
			}).ID(filterTextBtnID).Small(),
			fluidui.NewButton("图片", fluidui.ButtonProps{
				Variant: fluidui.Outline,
				OnClick: func() { c.setKindFilter(kindImage) },
			}).ID(filterImageBtnID).Small(),
			fluidui.NewButton("置顶", fluidui.ButtonProps{
				Variant: fluidui.Outline,
				OnClick: func() { c.setKindFilter(kindPinned) },
			}).ID(filterPinnedBtnID).Small(),
		).Gap(4).Align(fluidui.AlignCenter).NoShrink(),
		fluidui.NewButton("刷新", fluidui.ButtonProps{
			Variant: fluidui.Outline,
			Icons:   fluidui.IconSlots{Leading: lucide.RefreshCw},
			OnClick: func() {
				c.Refresh()
				c.showFeedback("已刷新剪贴板历史")
			},
		}).Small().NoShrink(),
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
		fluidui.Text("历史记录").FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1),
		fluidui.NewBadge("0", fluidui.Secondary).BindText(c.filteredCountProp).NoShrink(),
	).Align(fluidui.AlignCenter).Padding(4, 6, 8, 6).NoShrink()

	entryList := fluidui.List(c.entriesProp, c.renderRow).
		Key(func(e clipboardhistory.Entry) string { return e.ID }).
		Select(c.selectedProp).
		OnRow(func(e clipboardhistory.Entry) error {
			c.copyEntry(e)
			return nil
		}).
		Grow(1).
		BindVisible(c.hasEntriesProp)

	emptyList := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Clipboard, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(24)).Height(fluidui.Px(24)),
		fluidui.Text("没有匹配的剪贴板记录").FontSize(13).Weight(500).Color(fluiduiapp.ColorForeground),
		fluidui.Text("切换筛选条件或复制新的文本与图片").FontSize(11.5).Muted(),
	).Center().Gap(6).Grow(1).BindVisible(c.emptyListProp)

	leftPane := fluidui.FlexColumn(
		listHeader,
		entryList,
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
			fluidui.FlexRow(
				fluidui.NewBadge("文本", fluidui.Secondary).BindText(c.detailKindBadgeProp).NoShrink(),
				fluidui.Text("").BindText(c.detailTitleProp).FontSize(15).Weight(700).Color(fluiduiapp.ColorForeground).Grow(1).Truncate(true),
			).Gap(8).Align(fluidui.AlignCenter),
			fluidui.Text("").BindText(c.detailSubProp).FontSize(12).Muted().Truncate(true),
		).Gap(3).Grow(1).MinWidth(fluidui.Px(0)),
		fluidui.NewBadge("未置顶", fluidui.Outline).BindText(c.detailPinnedProp).NoShrink(),
	).Gap(10).Align(fluidui.AlignCenter).NoShrink()

	actionBar := fluidui.FlexRow(
		fluidui.NewButton("复制文本", fluidui.ButtonProps{
			Variant: fluidui.Default,
			Icons:   fluidui.IconSlots{Leading: lucide.Copy},
			OnClick: c.copySelected,
		}).BindText(c.copyBtnLabelProp).Small(),
		fluidui.NewButton("置顶", fluidui.ButtonProps{
			Variant: fluidui.Outline,
			Icons:   fluidui.IconSlots{Leading: lucide.Pin},
			OnClick: c.toggleSelectedPin,
		}).BindText(c.pinBtnLabelProp).Small(),
		fluidui.NewButton("贴图", fluidui.ButtonProps{
			Variant: fluidui.Outline,
			Icons:   fluidui.IconSlots{Leading: lucide.Pin},
			OnClick: c.pinSelectedImage,
		}).Small().BindVisible(c.isImageProp),
		fluidui.NewButton("加入截图历史", fluidui.ButtonProps{
			Variant: fluidui.Outline,
			Icons:   fluidui.IconSlots{Leading: lucide.Image},
			OnClick: c.addSelectedImageToCapture,
		}).Small().BindVisible(c.isImageProp),
		fluidui.NewButton("OCR 识别", fluidui.ButtonProps{
			Variant: fluidui.Secondary,
			Icons:   fluidui.IconSlots{Leading: lucide.FileText},
			OnClick: c.runOCRForSelected,
		}).BindText(c.ocrBtnLabelProp).BindEnabled(c.ocrIdleProp).Small().BindVisible(c.isImageProp),
		fluidui.NewButton("二维码识别", fluidui.ButtonProps{
			Variant: fluidui.Secondary,
			Icons:   fluidui.IconSlots{Leading: lucide.QrCode},
			OnClick: c.runQRForSelected,
		}).BindText(c.qrBtnLabelProp).BindEnabled(c.qrIdleProp).Small().BindVisible(c.isImageProp),
		fluidui.NewButton("删除", fluidui.ButtonProps{
			Variant: fluidui.Outline,
			Icons:   fluidui.IconSlots{Leading: lucide.Trash},
			OnClick: c.handleDeleteSelectedClick,
		}).ID(deleteEntryBtnID).BindText(c.deleteBtnLabelProp).Small(),
	).Gap(8).Wrap().NoShrink()

	textPreviewBox := fluidui.FlexColumn(
		fluidui.Text("完整文本内容").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground),
		readOnlyTextarea(c.detailTextProp, "剪贴板文本内容", 260),
	).
		Padding(12).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		BindVisible(c.isTextProp).
		NoShrink()

	imagePreviewBox := fluidui.FlexColumn(
		fluidui.Image(nil).
			ID(previewBitmapID).
			Fit(fluidui.ImageContain).
			Width(fluidui.Percent(100)).
			Height(fluidui.Px(250)).
			Radius(8).
			BindVisible(c.showPreviewBmpProp),
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Image, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(18)).Height(fluidui.Px(18)).NoShrink(),
			fluidui.Text("").BindText(c.previewHintProp).FontSize(12.5).Muted(),
		).Center().Gap(8).Height(fluidui.Px(130)).BindVisible(c.showPreviewHintProp),
		fluidui.Text("").BindText(c.imageCaptionProp).FontSize(11.5).Muted(),
	).
		Padding(12).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		BindVisible(c.isImageProp).
		NoShrink()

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
		readOnlyTextarea(c.ocrTextProp, "OCR 文本输出", 110),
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
		readOnlyTextarea(c.qrTextProp, "二维码内容输出", 68),
	).
		Padding(12).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		BindVisible(c.showQRPanelProp).
		NoShrink()

	metaCard := fluidui.FlexColumn(
		fluidui.Text("记录信息").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground),
		metaRow("内容类型", c.metaTypeProp),
		metaRow("来源", c.metaSourceProp),
		metaRow("尺寸/长度", c.metaSizeProp),
		metaRow("创建时间", c.metaTimeProp),
		metaRow("存储位置", c.metaPathProp),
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
			actionBar,
			textPreviewBox,
			imagePreviewBox,
			ocrPanel,
			qrPanel,
			metaCard,
		).Gap(12).Padding(0, 4, 12, 0).Fluid(),
	).Grow(1).BindVisible(c.hasSelectedProp)

	detailEmpty := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Clipboard, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(26)).Height(fluidui.Px(26)),
		fluidui.Text("选择一条剪贴板记录查看详情").FontSize(13.5).Weight(600).Color(fluiduiapp.ColorForeground),
		fluidui.Text("双击左侧条目可快速复制内容，支持图片贴图与 OCR 识别").FontSize(12).Muted(),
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
		fluiduiapp.FloatingTip("clipboard-banner", c.bannerTextProp, c.bannerVisibleProp),
	).Fill().Background(fluidui.Solid(fluiduiapp.ColorShellBg))
}

func (c *controller) renderRow(e clipboardhistory.Entry) fluidui.Element {
	icon := lucide.Clipboard
	iconColor := fluiduiapp.ColorMuted
	switch {
	case e.Pinned:
		icon = lucide.Pin
		iconColor = fluiduiapp.ColorPrimary
	case e.Type == clipboardhistory.EntryImage:
		icon = lucide.Image
		iconColor = fluiduiapp.ColorInfo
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
		fluidui.Text(entryTitle(e)).FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).Grow(1).Truncate(true),
	}
	if e.Pinned {
		titleChildren = append(titleChildren, fluidui.NewBadge("置顶", fluidui.Secondary).NoShrink())
	}

	metaParts := []string{contentTypeLabel(e)}
	if e.Type == clipboardhistory.EntryImage && e.Width > 0 && e.Height > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%dx%d", e.Width, e.Height))
	}
	metaParts = append(metaParts, fluiduiapp.FormatTimestamp(e.CreatedAt))

	textCol := fluidui.FlexColumn(
		fluidui.FlexRow(titleChildren...).Gap(6).Align(fluidui.AlignCenter),
		fluidui.Text(strings.Join(metaParts, " · ")).FontSize(11).Muted().Truncate(true),
	).Gap(2).Grow(1).MinWidth(fluidui.Px(0))

	return fluidui.FlexRow(iconBox, textCol).
		Padding(6, 8).
		Gap(10).
		Align(fluidui.AlignCenter).
		Fluid()
}

// Refresh reloads clipboard entries and status from the backend service.
func (c *controller) Refresh() {
	if c.closed.Load() {
		return
	}
	c.mu.Lock()
	kind := c.kindFilter
	prevSelectedID := c.selectedID
	svc := c.deps.Clipboard
	c.mu.Unlock()

	query := strings.TrimSpace(c.queryProp.Get())
	var (
		all    []clipboardhistory.Entry
		status clipboardhistory.Status
	)
	if svc != nil {
		status = svc.Status()
		all = svc.List(query, 500)
	}

	filtered := filterEntries(all, kind)
	c.totalBadgeProp.Set(fmt.Sprintf("%d 条", status.Count))
	c.pinnedBadgeProp.Set(fmt.Sprintf("置顶 %d", status.PinnedCount))
	c.imageBadgeProp.Set(fmt.Sprintf("图片 %d", status.ImageCount))
	if status.WatcherRunning {
		c.watcherBadgeProp.Set("监听中")
	} else {
		c.watcherBadgeProp.Set("监听暂停")
	}
	c.filteredCountProp.Set(fmt.Sprintf("%d", len(filtered)))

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

	c.mu.Lock()
	c.entries = filtered
	c.selectedID = nextSel.ID
	c.mu.Unlock()

	c.entriesProp.Set(filtered)
	c.hasEntriesProp.Set(len(filtered) > 0)
	c.emptyListProp.Set(len(filtered) == 0)
	c.selectedProp.Set(nextSel)
	c.syncDetail(nextSel, prevSelectedID != nextSel.ID, status.Path)
	c.invalidate()
}

func (c *controller) setKindFilter(kind string) {
	c.mu.Lock()
	if c.kindFilter == kind {
		c.mu.Unlock()
		return
	}
	c.kindFilter = kind
	c.mu.Unlock()

	setFilterVariant := func(target string) fluidui.Variant {
		if target == kind {
			return fluidui.Default
		}
		return fluidui.Outline
	}
	c.filterAllVarProp.Set(setFilterVariant(kindAll))
	c.filterTextVarProp.Set(setFilterVariant(kindText))
	c.filterImageVarProp.Set(setFilterVariant(kindImage))
	c.filterPinnedVarProp.Set(setFilterVariant(kindPinned))
	c.Refresh()
}

func (c *controller) handleSelectionChanged(sel clipboardhistory.Entry) {
	c.mu.Lock()
	changed := c.selectedID != sel.ID
	c.selectedID = sel.ID
	c.mu.Unlock()
	if changed {
		c.disarmDelete()
	}
	var dbPath string
	if c.deps.Clipboard != nil {
		dbPath = c.deps.Clipboard.Status().Path
	}
	c.syncDetail(sel, changed, dbPath)
}

func (c *controller) syncDetail(sel clipboardhistory.Entry, selectionChanged bool, dbPath string) {
	if sel.ID == "" {
		c.hasSelectedProp.Set(false)
		c.noSelectedProp.Set(true)
		c.isTextProp.Set(false)
		c.isImageProp.Set(false)
		c.previewBmpProp.Set(nil)
		c.showPreviewBmpProp.Set(false)
		c.showPreviewHintProp.Set(false)
		c.showOCRPanelProp.Set(false)
		c.showQRPanelProp.Set(false)
		return
	}

	isImg := sel.Type == clipboardhistory.EntryImage
	c.hasSelectedProp.Set(true)
	c.noSelectedProp.Set(false)
	c.isImageProp.Set(isImg)
	c.isTextProp.Set(!isImg)

	c.detailKindBadgeProp.Set(contentTypeLabel(sel))
	c.detailTitleProp.Set(entryTitle(sel))
	c.detailSubProp.Set(fmt.Sprintf("%s · %s", fluiduiapp.FormatTimestamp(sel.CreatedAt), nonEmpty(sel.Source, "clipboard")))
	if sel.Pinned {
		c.detailPinnedProp.Set("已置顶")
		c.pinBtnLabelProp.Set("取消置顶")
	} else {
		c.detailPinnedProp.Set("未置顶")
		c.pinBtnLabelProp.Set("置顶")
	}

	if isImg {
		c.copyBtnLabelProp.Set("复制图片")
		c.detailTextProp.Set("")
		c.imageCaptionProp.Set(fmt.Sprintf("%d × %d · %s", sel.Width, sel.Height, fluiduiapp.FormatBytes(sel.Bytes)))
		c.metaSizeProp.Set(fmt.Sprintf("%d × %d · %s", sel.Width, sel.Height, fluiduiapp.FormatBytes(sel.Bytes)))
		c.metaPathProp.Set(nonEmpty(sel.ImagePath, "-"))
	} else {
		c.copyBtnLabelProp.Set("复制文本")
		c.detailTextProp.Set(sel.Text)
		c.previewBmpProp.Set(nil)
		c.showPreviewBmpProp.Set(false)
		c.showPreviewHintProp.Set(false)
		c.metaSizeProp.Set(fmt.Sprintf("%d 字符 · %s", utf8.RuneCountInString(sel.Text), fluiduiapp.FormatBytes(int64(len(sel.Text)))))
		c.metaPathProp.Set(nonEmpty(dbPath, "-"))
	}

	c.metaTypeProp.Set(contentTypeLabel(sel))
	c.metaSourceProp.Set(nonEmpty(sel.Source, "-"))
	c.metaTimeProp.Set(fluiduiapp.FormatTimestamp(sel.CreatedAt))
	c.metaSigProp.Set(nonEmpty(sel.Signature, "-"))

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
	if isImg && (selectionChanged || c.previewBmpProp.Get() == nil) {
		c.loadPreviewAsync(sel.ID)
	}
}

func (c *controller) loadPreviewAsync(id string) {
	if id == "" || c.deps.Clipboard == nil {
		c.previewBmpProp.Set(nil)
		c.showPreviewBmpProp.Set(false)
		c.previewHintProp.Set("图片预览不可用")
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
	svc := c.deps.Clipboard
	c.mu.Unlock()

	c.previewBmpProp.Set(nil)
	c.showPreviewBmpProp.Set(false)
	c.previewHintProp.Set("正在加载图片预览...")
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
			c.previewHintProp.Set("无法读取图片预览")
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

func (c *controller) currentSelected() clipboardhistory.Entry {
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
	return clipboardhistory.Entry{}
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
			c.showFeedback("剪贴板服务不可用")
			return
		}
		go func() {
			res := c.deps.Clipboard.CopyImage(entry.ID)
			if c.closed.Load() {
				return
			}
			if res.OK {
				c.showFeedback("图片已复制到剪贴板")
			} else {
				c.showFeedback(nonEmpty(res.Message, "复制图片失败"))
			}
		}()
		return
	}
	if c.copyText(entry.Text) {
		c.showFeedback("文本已复制到剪贴板")
	} else {
		c.showFeedback("复制文本失败")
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
		c.showFeedback("已置顶记录")
	} else {
		c.showFeedback("已取消置顶")
	}
	c.Refresh()
}

func (c *controller) pinSelectedImage() {
	sel := c.currentSelected()
	if sel.ID == "" || sel.Type != clipboardhistory.EntryImage {
		return
	}
	if c.deps.Pinned == nil {
		c.showFeedback("贴图服务不可用")
		return
	}
	go func() {
		res := c.deps.Pinned.OpenClipboardImage(sel.ID)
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
			c.showFeedback("加入截图历史失败：" + status.LastCaptureError)
		} else {
			c.showFeedback("已加入截图历史")
		}
	}()
}

func (c *controller) runOCRForSelected() {
	sel := c.currentSelected()
	if sel.ID == "" || sel.Type != clipboardhistory.EntryImage {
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
		res := c.deps.OCR.RecognizeClipboardImage(sel.ID)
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
	if sel.ID == "" || sel.Type != clipboardhistory.EntryImage || c.deps.Clipboard == nil {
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
		res := c.deps.Clipboard.DecodeImageQRCode(sel.ID)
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

func (c *controller) handleClearUnpinnedClick() {
	if c.deps.Clipboard == nil {
		c.showFeedback("剪贴板历史服务不可用")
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
		c.showFeedback("再次点击“确认清理”将删除所有未置顶记录")
		c.invalidate()
		return
	}
	c.mu.Unlock()

	c.disarmClear()
	c.deps.Clipboard.ClearUnpinned()
	c.bitmaps.Clear()
	c.showFeedback("已清理所有未置顶剪贴板记录")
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
		c.deleteBtnLabelProp.Set("确认删除")
		c.deleteBtnVarProp.Set(fluidui.Destructive)
		c.showFeedback("再次点击“确认删除”以移除该记录")
		c.invalidate()
		return
	}
	c.mu.Unlock()

	c.disarmDelete()
	c.deps.Clipboard.Delete(sel.ID)
	c.bitmaps.Delete(sel.ID)
	c.showFeedback("已删除记录")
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
		return s
	}
	if e.Type == clipboardhistory.EntryImage {
		if e.Width > 0 && e.Height > 0 {
			return fmt.Sprintf("剪贴板图片 %dx%d", e.Width, e.Height)
		}
		return "剪贴板图片"
	}
	trimmed := strings.TrimSpace(strings.ReplaceAll(e.Text, "\n", " "))
	if trimmed != "" {
		return trimmed
	}
	return "剪贴板记录"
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

package fluidlauncher

import (
	"bytes"
	"context"
	"fmt"
	"image/color"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"fancun/internal/contracts"
	"fancun/internal/filesearch"
	"fancun/internal/launcherwindow"
	"fancun/internal/search"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	fluidwin "github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

const (
	searchDebounceDelay = 90 * time.Millisecond
	searchInputID       = "launcher-search-input"
	previewBitmapID     = "launcher-preview-bitmap"
	previewHeaderBmpID  = "launcher-preview-header-bmp"
	previewHeaderIconID = "launcher-preview-header-icon"
	maxActionSlots      = 4
	maxMetaSlots        = 4
	maxExampleSlots     = 3
)

type Deps struct {
	ActionDeps
	Search       *search.Service
	FileSearch   *filesearch.Service
	ToggleHotkey func() string
	OnRequestHide func()
	OnDidResize   func()
}

type Controller struct {
	deps Deps

	mu                sync.Mutex
	app               *application.App
	window            application.Window
	view              *fluidwin.View
	results           []contracts.SearchResult
	selected          *contracts.SearchResult
	selectedID        string
	lastAction        *contracts.ActionResult
	pendingConfirmKey string
	confirmTimer      *time.Timer
	lastActionTimer   *time.Timer
	debounceTimer     *time.Timer
	searchCancel      context.CancelFunc
	searchSeq         uint64
	previewSeq        uint64
	expanded          bool
	isSearching       bool
	elapsedMs         int64
	isComposing       bool
	iconBitmaps       *bitmapCache
	previewBitmaps    *bitmapCache

	// Reactive UI properties (all thread-safe fluidui.Property)
	queryProp          *fluidui.Property[string]
	hotkeyProp         *fluidui.Property[string]
	expandedProp       *fluidui.Property[bool]
	showFooterProp     *fluidui.Property[bool]
	resultsProp        *fluidui.Property[[]contracts.SearchResult]
	selectedProp       *fluidui.Property[contracts.SearchResult]
	countLabelProp     *fluidui.Property[string]
	showEmptyProp      *fluidui.Property[bool]
	emptyMessageProp   *fluidui.Property[string]
	hasSelectedProp    *fluidui.Property[bool]
	noSelectedProp     *fluidui.Property[bool]
	emptyPreviewProp   *fluidui.Property[string]
	previewTitleProp   *fluidui.Property[string]
	previewSubProp     *fluidui.Property[string]
	showPreviewSubProp *fluidui.Property[bool]
	previewTextProp    *fluidui.Property[string]
	showPreviewTxtProp *fluidui.Property[bool]
	previewImgProp     *fluidui.Property[*fluidui.Bitmap]
	showPreviewImgProp *fluidui.Property[bool]
	previewImgHintProp *fluidui.Property[string]
	showImgHintProp    *fluidui.Property[bool]
	previewHdrBmpProp  *fluidui.Property[*fluidui.Bitmap]
	showHdrBmpProp     *fluidui.Property[bool]
	showHdrIconProp    *fluidui.Property[bool]
	previewHdrIconProp *fluidui.Property[lucide.Icon]
	cmdUsageProp       *fluidui.Property[string]
	showCmdProp        *fluidui.Property[bool]
	footerStatusProp   *fluidui.Property[string]
	footerToneProp     *fluidui.Property[color.NRGBA]

	metaLabelProps [maxMetaSlots]*fluidui.Property[string]
	metaValueProps [maxMetaSlots]*fluidui.Property[string]
	metaVisProps   [maxMetaSlots]*fluidui.Property[bool]

	exampleProps    [maxExampleSlots]*fluidui.Property[string]
	exampleVisProps [maxExampleSlots]*fluidui.Property[bool]

	actionLabels [maxActionSlots]*fluidui.Property[string]
	actionVis    [maxActionSlots]*fluidui.Property[bool]
	actionItems  [maxActionSlots]contracts.PreviewAction
	showMetaProp *fluidui.Property[bool]
}

func NewController(deps Deps) *Controller {
	hotkey := "Alt Q"
	if deps.ToggleHotkey != nil {
		if h := strings.TrimSpace(deps.ToggleHotkey()); h != "" {
			hotkey = strings.ReplaceAll(h, "+", " ")
		}
	}
	c := &Controller{
		deps:               deps,
		iconBitmaps:        newBitmapCache(128),
		previewBitmaps:     newBitmapCache(32),
		queryProp:          fluidui.NewProperty(""),
		hotkeyProp:         fluidui.NewProperty(hotkey),
		expandedProp:       fluidui.NewProperty(false),
		showFooterProp:     fluidui.NewProperty(false),
		resultsProp:        fluidui.NewProperty([]contracts.SearchResult(nil)),
		selectedProp:       fluidui.NewProperty(contracts.SearchResult{}),
		countLabelProp:     fluidui.NewProperty("0"),
		showEmptyProp:      fluidui.NewProperty(false),
		emptyMessageProp:   fluidui.NewProperty("没有找到匹配线索"),
		hasSelectedProp:    fluidui.NewProperty(false),
		noSelectedProp:     fluidui.NewProperty(true),
		emptyPreviewProp:   fluidui.NewProperty("输入关键词或选择左侧结果查看预览"),
		previewTitleProp:   fluidui.NewProperty(""),
		previewSubProp:     fluidui.NewProperty(""),
		showPreviewSubProp: fluidui.NewProperty(false),
		previewTextProp:    fluidui.NewProperty(""),
		showPreviewTxtProp: fluidui.NewProperty(false),
		previewImgProp:     fluidui.NewProperty[*fluidui.Bitmap](nil),
		showPreviewImgProp: fluidui.NewProperty(false),
		previewImgHintProp: fluidui.NewProperty(""),
		showImgHintProp:    fluidui.NewProperty(false),
		previewHdrBmpProp:  fluidui.NewProperty[*fluidui.Bitmap](nil),
		showHdrBmpProp:     fluidui.NewProperty(false),
		showHdrIconProp:    fluidui.NewProperty(true),
		previewHdrIconProp: fluidui.NewProperty(lucide.FileText),
		cmdUsageProp:       fluidui.NewProperty(""),
		showCmdProp:        fluidui.NewProperty(false),
		showMetaProp:       fluidui.NewProperty(false),
		footerStatusProp:   fluidui.NewProperty("搜索耗时 0 毫秒"),
		footerToneProp:     fluidui.NewProperty(colorMutedText),
	}
	for i := 0; i < maxMetaSlots; i++ {
		c.metaLabelProps[i] = fluidui.NewProperty("")
		c.metaValueProps[i] = fluidui.NewProperty("")
		c.metaVisProps[i] = fluidui.NewProperty(false)
	}
	for i := 0; i < maxExampleSlots; i++ {
		c.exampleProps[i] = fluidui.NewProperty("")
		c.exampleVisProps[i] = fluidui.NewProperty(false)
	}
	for i := 0; i < maxActionSlots; i++ {
		c.actionLabels[i] = fluidui.NewProperty("")
		c.actionVis[i] = fluidui.NewProperty(false)
	}

	c.queryProp.Watch(func(next string) {
		c.handleQueryChanged(next)
	})
	c.selectedProp.Watch(func(sel contracts.SearchResult) {
		c.handleSelectionChanged(sel)
	})
	return c
}

// CreateWindow builds the frameless GPU-rendered FluidUI launcher window.
func (c *Controller) CreateWindow(app *application.App, name string, hidden bool) application.Window {
	c.mu.Lock()
	c.app = app
	c.mu.Unlock()

	var primaryScreen *application.Screen
	if app != nil && app.Screen != nil {
		primaryScreen = app.Screen.GetPrimary()
	}
	pos, x, y, screen := launcherwindow.InitialPlacement(primaryScreen)
	content := fluidwin.Content(
		c.buildTree,
		fluidwin.WithView(func(v *fluidwin.View) {
			v.ShowTheme(fancunLightTheme())
			c.attachView(v)
		}),
	)

	win := app.Window.NewFluidUIWindow(application.FluidUIWindowOptions{
		Name:             name,
		Title:            "Fancun",
		Content:          content,
		Width:            launcherwindow.Width,
		Height:           launcherwindow.CollapsedHeight,
		X:                x,
		Y:                y,
		AlwaysOnTop:      false,
		Frameless:        true,
		DisableResize:    false,
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		InitialPosition:  pos,
		Screen:           screen,
		Hidden:           hidden,
		Windows: application.WindowsWindow{
			Theme:                             application.Light,
			DisableIcon:                       true,
			DisableFramelessWindowDecorations: true,
			HiddenOnTaskbar:                   true,
		},
	})

	c.mu.Lock()
	c.window = win
	c.mu.Unlock()
	return win
}

func (c *Controller) attachView(v *fluidwin.View) {
	c.mu.Lock()
	c.view = v
	c.mu.Unlock()

	// Bind dynamic bitmaps and header icon glyph via custom FluidUI targets.
	_, _ = fluidui.Bind(v.UI, previewBitmapID, c.previewImgProp, fluidui.Target[*fluidui.Bitmap]{
		Name:   "bitmap",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, bmp *fluidui.Bitmap) error {
			w.Image = bmp
			return nil
		},
	})
	_, _ = fluidui.Bind(v.UI, previewHeaderBmpID, c.previewHdrBmpProp, fluidui.Target[*fluidui.Bitmap]{
		Name:   "bitmap",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, bmp *fluidui.Bitmap) error {
			w.Image = bmp
			return nil
		},
	})
	_, _ = fluidui.Bind(v.UI, previewHeaderIconID, c.previewHdrIconProp, fluidui.Target[lucide.Icon]{
		Name:   "glyph",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, glyph lucide.Icon) error {
			w.Glyph = glyph
			return nil
		},
	})
	_, _ = fluidui.Bind(v.UI, "launcher-footer-status", c.footerToneProp, fluidui.Target[color.NRGBA]{
		Name:   "accent-color",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, col color.NRGBA) error {
			w.AccentColor = col
			return nil
		},
	})

	prevEvent := v.UI.OnEvent
	v.UI.OnEvent = func(ev fluidui.Event) {
		if prevEvent != nil {
			prevEvent(ev)
		}
		if ev.ID == searchInputID && ev.Type == fluidui.CompositionChange {
			if comp, ok := ev.Value.(fluidui.TextComposition); ok {
				c.mu.Lock()
				c.isComposing = comp.Text != ""
				c.mu.Unlock()
			}
		}
	}

	v.UI.OnKey = func(key fluidui.Key, mods fluidui.Modifiers) bool {
		return c.handleKey(key, mods)
	}
}

func (c *Controller) OnShow(reset bool) {
	if c.deps.ToggleHotkey != nil {
		if h := strings.TrimSpace(c.deps.ToggleHotkey()); h != "" {
			c.hotkeyProp.Set(strings.ReplaceAll(h, "+", " "))
		}
	}
	if reset {
		c.Reset()
	} else {
		c.ClearTransientState()
	}

	c.mu.Lock()
	expanded := c.expanded
	v := c.view
	c.mu.Unlock()

	c.applyWindowSize(expanded)
	if v != nil && v.UI != nil {
		v.UI.Post(func() {
			_ = v.UI.Focus(searchInputID)
			q := c.queryProp.Get()
			if n := utf8.RuneCountInString(q); n > 0 {
				_ = v.UI.SetSelection(searchInputID, 0, n)
			}
		})
		v.Invalidate()
	}
}

func (c *Controller) OnHide() {
	c.ClearTransientState()
	c.previewImgProp.Set(nil)
	if c.previewBitmaps != nil {
		c.previewBitmaps.Clear()
	}
}

func (c *Controller) buildTree() fluidui.Element {
	searchRow := fluidui.FlexRow(
		fluidui.NewIcon(lucide.Search, fluidui.IconOptions{Color: colorMutedText, StrokeWidth: 2}).
			Width(fluidui.Px(19)).Height(fluidui.Px(19)).NoShrink(),
		fluidui.Input().
			ID(searchInputID).
			Placeholder("搜索，或输入命令：jsondiff / hosts / clip token / wf ...").
			FontSize(16).
			BindValue(c.queryProp).
			Grow(1),
		fluidui.NewKbd("").BindText(c.hotkeyProp).NoShrink(),
	).
		Height(fluidui.Px(70)).
		Padding(12, 18).
		Gap(12).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(colorSurfaceBg)).
		NoShrink()

	resultsHeader := fluidui.FlexRow(
		fluidui.Text("搜索结果").FontSize(12).Weight(600).Color(colorForeground).Grow(1),
		fluidui.NewBadge("0", fluidui.Secondary).BindText(c.countLabelProp).NoShrink(),
	).Align(fluidui.AlignCenter).Padding(2, 6, 8, 6).NoShrink()

	resultsList := fluidui.List(c.resultsProp, c.renderResultRow).
		Key(func(r contracts.SearchResult) string { return r.ID }).
		Select(c.selectedProp).
		OnRow(func(r contracts.SearchResult) error {
			c.runPrimaryOrCommand(&r)
			return nil
		}).
		Grow(1)

	emptyResults := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Search, fluidui.IconOptions{Color: colorMutedText}).Width(fluidui.Px(22)).Height(fluidui.Px(22)),
		fluidui.Text("没有找到匹配线索").BindText(c.emptyMessageProp).FontSize(13).Muted(),
	).Center().Gap(8).Grow(1).BindVisible(c.showEmptyProp)

	leftPane := fluidui.FlexColumn(
		resultsHeader,
		resultsList,
		emptyResults,
	).
		Width(fluidui.Percent(52)).
		Padding(14, 14, 14, 18).
		Gap(4).
		Background(fluidui.Solid(colorShellBg)).
		ClipContent(true)

	// Right Preview Pane
	headerIconBox := fluidui.FlexRow(
		fluidui.Image(nil).ID(previewHeaderBmpID).Fit(fluidui.ImageContain).Width(fluidui.Px(28)).Height(fluidui.Px(28)).BindVisible(c.showHdrBmpProp),
		fluidui.NewIcon(lucide.FileText, fluidui.IconOptions{Color: colorPrimary}).ID(previewHeaderIconID).Width(fluidui.Px(24)).Height(fluidui.Px(24)).BindVisible(c.showHdrIconProp),
	).
		Width(fluidui.Px(42)).Height(fluidui.Px(42)).
		Center().
		Radius(10).
		Background(fluidui.Solid(colorSubtleSurface)).
		NoShrink()

	previewHeader := fluidui.FlexRow(
		headerIconBox,
		fluidui.FlexColumn(
			fluidui.Text("").BindText(c.previewTitleProp).FontSize(15).Weight(600).Color(colorForeground).Truncate(true),
			fluidui.Text("").BindText(c.previewSubProp).FontSize(12).Muted().Truncate(true).BindVisible(c.showPreviewSubProp),
		).Gap(2).Grow(1).MinWidth(fluidui.Px(0)),
	).Gap(12).Align(fluidui.AlignCenter).NoShrink()

	imageBox := fluidui.FlexColumn(
		fluidui.Image(nil).ID(previewBitmapID).Fit(fluidui.ImageContain).Height(fluidui.Px(124)).Width(fluidui.Percent(100)).Radius(8),
	).
		Padding(8).
		Radius(10).
		Background(fluidui.Solid(colorShellBg)).
		Border(1, fluidui.Solid(colorBorder)).
		BindVisible(c.showPreviewImgProp).
		NoShrink()

	imageHintBox := fluidui.FlexRow(
		fluidui.NewIcon(lucide.Image, fluidui.IconOptions{Color: colorMutedText}).Width(fluidui.Px(16)).Height(fluidui.Px(16)).NoShrink(),
		fluidui.Text("").BindText(c.previewImgHintProp).FontSize(12).Muted(),
	).
		Padding(12).
		Gap(8).
		Center().
		Radius(10).
		Background(fluidui.Solid(colorShellBg)).
		Border(1, fluidui.Solid(colorBorder)).
		BindVisible(c.showImgHintProp).
		NoShrink()

	textPreviewBox := fluidui.FlexColumn(
		fluidui.Text("").BindText(c.previewTextProp).FontSize(12.5).Color(colorForeground).WithFontFamily(fluidui.MonospaceFont),
	).
		Padding(12).
		Radius(10).
		Background(fluidui.Solid(colorShellBg)).
		Border(1, fluidui.Solid(colorBorder)).
		BindVisible(c.showPreviewTxtProp).
		NoShrink()

	exampleButtons := make([]fluidui.Element, 0, maxExampleSlots)
	for i := 0; i < maxExampleSlots; i++ {
		idx := i
		exampleButtons = append(exampleButtons,
			fluidui.Button("").
				Variant(fluidui.Outline).
				Small().
				BindText(c.exampleProps[idx]).
				BindVisible(c.exampleVisProps[idx]).
				OnClick(func() {
					if ex := c.exampleProps[idx].Get(); ex != "" {
						c.applyCommandSuggestion(ex)
					}
				}),
		)
	}

	commandBox := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Terminal, fluidui.IconOptions{Color: colorPrimary}).Width(fluidui.Px(14)).Height(fluidui.Px(14)).NoShrink(),
			fluidui.Text("").BindText(c.cmdUsageProp).FontSize(12).Weight(600).WithFontFamily(fluidui.MonospaceFont).Grow(1).Truncate(true),
		).Gap(6).Align(fluidui.AlignCenter),
		fluidui.FlexRow(exampleButtons...).Gap(6).Wrap(),
	).
		Padding(10, 12).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(colorPrimarySoft)).
		Border(1, fluidui.Solid(colorBorder)).
		BindVisible(c.showCmdProp).
		NoShrink()

	metaRows := make([]fluidui.Element, 0, maxMetaSlots)
	for i := 0; i < maxMetaSlots; i++ {
		idx := i
		metaRows = append(metaRows,
			fluidui.FlexRow(
				fluidui.Text("").BindText(c.metaLabelProps[idx]).FontSize(11.5).Muted().Width(fluidui.Px(84)).NoShrink().Truncate(true),
				fluidui.Text("").BindText(c.metaValueProps[idx]).FontSize(12).Weight(500).Color(colorForeground).Grow(1).Truncate(true),
			).
				Padding(6, 10).
				Gap(8).
				Align(fluidui.AlignCenter).
				Radius(8).
				Background(fluidui.Solid(colorShellBg)).
				BindVisible(c.metaVisProps[idx]).
				NoShrink(),
		)
	}
	metaBox := fluidui.FlexColumn(metaRows...).Gap(6).BindVisible(c.showMetaProp).NoShrink()

	previewBody := fluidui.ScrollArea(
		fluidui.FlexColumn(
			imageBox,
			imageHintBox,
			textPreviewBox,
			commandBox,
			metaBox,
		).Gap(10).Padding(0, 2, 4, 0).Fluid(),
	).Grow(1)

	previewSelected := fluidui.FlexColumn(
		previewHeader,
		fluidui.FlexRow().Height(fluidui.Px(1)).Background(fluidui.Solid(colorBorder)).NoShrink(),
		previewBody,
	).Gap(12).Grow(1).BindVisible(c.hasSelectedProp)

	previewEmpty := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Search, fluidui.IconOptions{Color: colorMutedText}).Width(fluidui.Px(24)).Height(fluidui.Px(24)),
		fluidui.Text("").BindText(c.emptyPreviewProp).FontSize(13).Weight(500).Color(colorForeground),
		fluidui.Text("支持文件、应用、剪贴板、截图、工作流与内置命令").FontSize(12).Muted(),
	).Center().Gap(8).Grow(1).BindVisible(c.noSelectedProp)

	rightPane := fluidui.FlexColumn(
		previewSelected,
		previewEmpty,
	).
		Grow(1).
		Padding(16, 18).
		Background(fluidui.Solid(colorSurfaceBg)).
		ClipContent(true)

	dividerV := fluidui.FlexColumn().Width(fluidui.Px(1)).Background(fluidui.Solid(colorBorder)).NoShrink()
	dividerH1 := fluidui.FlexRow().Height(fluidui.Px(1)).Background(fluidui.Solid(colorBorder)).BindVisible(c.expandedProp).NoShrink()
	dividerH2 := fluidui.FlexRow().Height(fluidui.Px(1)).Background(fluidui.Solid(colorBorder)).BindVisible(c.showFooterProp).NoShrink()

	bodyRow := fluidui.FlexRow(
		leftPane,
		dividerV,
		rightPane,
	).Grow(1).BindVisible(c.expandedProp).ClipContent(true)

	// Footer Status & Action Buttons
	actionButtons := make([]fluidui.Element, 0, maxActionSlots)
	for i := maxActionSlots - 1; i >= 0; i-- {
		idx := i
		variant := fluidui.Outline
		if idx == 0 {
			variant = fluidui.Default
		}
		actionButtons = append(actionButtons,
			fluidui.Button("").
				Variant(variant).
				Small().
				BindText(c.actionLabels[idx]).
				BindVisible(c.actionVis[idx]).
				OnClick(func() {
					c.triggerActionSlot(idx)
				}),
		)
	}

	footerRow := fluidui.FlexRow(
		fluidui.Text("").ID("launcher-footer-status").BindText(c.footerStatusProp).FontSize(12).Grow(1).Truncate(true),
		fluidui.FlexRow(actionButtons...).Gap(6).Align(fluidui.AlignCenter).NoShrink(),
	).
		Height(fluidui.Px(46)).
		Padding(0, 18).
		Gap(12).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(colorShellBg)).
		BindVisible(c.showFooterProp).
		NoShrink()

	// Outer floating card with clean rounded corners and calm border
	shell := fluidui.FlexColumn(
		searchRow,
		dividerH1,
		bodyRow,
		dividerH2,
		footerRow,
	).
		Fill().
		Radius(14).
		Background(fluidui.Solid(colorSurfaceBg)).
		Border(1, fluidui.Solid(colorBorderStrong)).
		ClipContent(true)

	// Outer padding gives subtle breathing room inside transparent window
	return fluidui.FlexColumn(shell).Fill().Padding(6)
}

func (c *Controller) renderResultRow(r contracts.SearchResult) fluidui.Element {
	var iconElem fluidui.Element
	if bmp := c.resolveIconBitmap(r); bmp != nil {
		iconElem = fluidui.Image(bmp).Fit(fluidui.ImageContain).Width(fluidui.Px(22)).Height(fluidui.Px(22)).NoShrink()
	} else {
		iconElem = fluidui.NewIcon(resultGlyph(r.Type, r.Icon), fluidui.IconOptions{
			Color:       sourceTint(r.Type),
			StrokeWidth: 1.9,
		}).Width(fluidui.Px(18)).Height(fluidui.Px(18)).NoShrink()
	}

	iconWrap := fluidui.FlexRow(iconElem).
		Width(fluidui.Px(32)).Height(fluidui.Px(32)).
		Center().
		Radius(8).
		Background(fluidui.Solid(colorSurfaceBg)).
		Border(1, fluidui.Solid(colorBorder)).
		NoShrink()

	subtitle := strings.TrimSpace(r.Subtitle)
	var textCol fluidui.Element
	if subtitle != "" {
		textCol = fluidui.FlexColumn(
			fluidui.Text(r.Title).FontSize(13.5).Weight(600).Color(colorForeground).Truncate(true),
			fluidui.Text(subtitle).FontSize(11.5).Muted().Truncate(true),
		).Gap(2).Grow(1).MinWidth(fluidui.Px(0))
	} else {
		textCol = fluidui.FlexColumn(
			fluidui.Text(r.Title).FontSize(13.5).Weight(600).Color(colorForeground).Truncate(true),
		).Grow(1).MinWidth(fluidui.Px(0))
	}

	return fluidui.FlexRow(iconWrap, textCol).
		Padding(6, 8).
		Gap(10).
		Align(fluidui.AlignCenter).
		Fluid()
}

func (c *Controller) resolveIconBitmap(r contracts.SearchResult) *fluidui.Bitmap {
	if r.IconAsset == nil || r.IconAsset.Kind != "windows-shell" || r.IconAsset.CacheKey == "" || c.deps.FileSearch == nil {
		return nil
	}
	if bmp, ok := c.iconBitmaps.Get(r.IconAsset.CacheKey); ok {
		return bmp
	}
	pngBytes, ok := c.deps.FileSearch.ResolveFileIconPNG(r.IconAsset.CacheKey)
	if !ok || len(pngBytes) == 0 {
		return nil
	}
	bmp, err := fluidui.DecodeBitmap(bytes.NewReader(pngBytes))
	if err != nil {
		return nil
	}
	c.iconBitmaps.Set(r.IconAsset.CacheKey, bmp)
	return bmp
}

func (c *Controller) handleKey(key fluidui.Key, mods fluidui.Modifiers) bool {
	c.mu.Lock()
	composing := c.isComposing
	c.mu.Unlock()
	if composing {
		return false
	}

	switch key {
	case fluidui.KeyEscape:
		c.ClearTransientState()
		c.requestHide()
		return true
	case fluidui.KeyDown:
		if !mods.Control && !mods.Alt && !mods.Meta {
			c.MoveSelection(1)
			return true
		}
	case fluidui.KeyUp:
		if !mods.Control && !mods.Alt && !mods.Meta {
			c.MoveSelection(-1)
			return true
		}
	case fluidui.KeyEnter, fluidui.KeyNumpadEnter:
		if !mods.Control && !mods.Alt && !mods.Meta {
			c.mu.Lock()
			sel := c.selected
			c.mu.Unlock()
			c.runPrimaryOrCommand(sel)
			return true
		}
	}
	return false
}

func (c *Controller) runPrimaryOrCommand(result *contracts.SearchResult) {
	if result == nil {
		return
	}
	if result.Type == contracts.ResultPluginTrigger {
		if kw := extractTriggerKeyword(result); kw != "" {
			c.applyCommandSuggestion(kw + " ")
			return
		}
	}
	if len(result.Actions) > 0 {
		go c.triggerAction(result.Actions[0])
	}
}

func (c *Controller) triggerActionSlot(index int) {
	if index < 0 || index >= maxActionSlots {
		return
	}
	c.mu.Lock()
	act := c.actionItems[index]
	c.mu.Unlock()
	if act.ID == "" {
		return
	}
	go c.triggerAction(act)
}

func (c *Controller) MoveSelection(delta int) {
	c.mu.Lock()
	if len(c.results) == 0 {
		c.selected = nil
		c.selectedID = ""
		c.mu.Unlock()
		c.selectedProp.Set(contracts.SearchResult{})
		return
	}
	idx := 0
	for i, r := range c.results {
		if r.ID == c.selectedID {
			idx = i
			break
		}
	}
	nextIdx := (idx + delta + len(c.results)) % len(c.results)
	next := c.results[nextIdx]
	c.selected = &next
	c.selectedID = next.ID
	c.mu.Unlock()

	c.selectedProp.Set(next)
	c.syncPreview(next)
}

func (c *Controller) handleQueryChanged(query string) {
	c.mu.Lock()
	if c.debounceTimer != nil {
		c.debounceTimer.Stop()
		c.debounceTimer = nil
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		if c.searchCancel != nil {
			c.searchCancel()
			c.searchCancel = nil
		}
		c.searchSeq++
		c.results = nil
		c.selected = nil
		c.selectedID = ""
		c.isSearching = false
		c.elapsedMs = 0
		c.mu.Unlock()

		c.clearPendingConfirmation()
		c.resultsProp.Set(nil)
		c.selectedProp.Set(contracts.SearchResult{})
		c.countLabelProp.Set("0")
		c.showEmptyProp.Set(false)
		c.syncPreview(contracts.SearchResult{})
		c.updateExpandedAndFooter()
		return
	}

	c.isSearching = true
	c.countLabelProp.Set("搜索中...")
	c.emptyMessageProp.Set("正在搜索线索...")
	c.emptyPreviewProp.Set("正在检索结果...")
	c.debounceTimer = time.AfterFunc(searchDebounceDelay, func() {
		c.runSearch(query)
	})
	c.mu.Unlock()

	c.updateExpandedAndFooter()
}

func (c *Controller) refreshCurrentQuery() {
	q := c.queryProp.Get()
	if strings.TrimSpace(q) != "" {
		c.runSearch(q)
	}
}

func (c *Controller) runSearch(query string) {
	c.mu.Lock()
	if c.searchCancel != nil {
		c.searchCancel()
		c.searchCancel = nil
	}
	c.searchSeq++
	seq := c.searchSeq
	ctx, cancel := context.WithCancel(context.Background())
	c.searchCancel = cancel
	c.isSearching = true
	svc := c.deps.Search
	c.mu.Unlock()

	c.clearPendingConfirmation()

	if svc == nil {
		cancel()
		c.applySearchResponse(seq, query, contracts.SearchResponse{Query: query}, true)
		return
	}

	go func() {
		defer cancel()
		finalResp := svc.SearchWithProgress(ctx, query, func(partial contracts.SearchResponse) {
			c.applySearchResponse(seq, query, partial, false)
		})
		if ctx.Err() != nil {
			return
		}
		c.applySearchResponse(seq, query, finalResp, true)
	}()
}

func (c *Controller) applySearchResponse(seq uint64, query string, resp contracts.SearchResponse, final bool) {
	c.mu.Lock()
	if seq != c.searchSeq {
		c.mu.Unlock()
		return
	}
	c.results = resp.Results
	c.elapsedMs = resp.Elapsed
	if final {
		c.isSearching = false
	}

	var chosen contracts.SearchResult
	hasChosen := false
	if c.selectedID != "" {
		for _, r := range resp.Results {
			if r.ID == c.selectedID {
				chosen = r
				hasChosen = true
				break
			}
		}
	}
	if !hasChosen && len(resp.Results) > 0 {
		chosen = resp.Results[0]
		hasChosen = true
	}
	if hasChosen {
		copied := chosen
		c.selected = &copied
		c.selectedID = chosen.ID
	} else {
		c.selected = nil
		c.selectedID = ""
	}
	searching := c.isSearching
	c.mu.Unlock()

	c.resultsProp.Set(resp.Results)
	c.selectedProp.Set(chosen)

	if searching && len(resp.Results) == 0 {
		c.countLabelProp.Set("搜索中...")
		c.showEmptyProp.Set(true)
		c.emptyMessageProp.Set("正在搜索线索...")
		c.emptyPreviewProp.Set("正在检索结果...")
	} else {
		c.countLabelProp.Set(fmt.Sprintf("%d", len(resp.Results)))
		c.showEmptyProp.Set(len(resp.Results) == 0)
		c.emptyMessageProp.Set("没有找到匹配线索")
		c.emptyPreviewProp.Set("输入关键词或选择左侧结果查看预览")
	}

	c.syncPreview(chosen)
	c.updateExpandedAndFooter()
}

func (c *Controller) handleSelectionChanged(sel contracts.SearchResult) {
	c.mu.Lock()
	if sel.ID == "" {
		c.selected = nil
		c.selectedID = ""
	} else {
		copied := sel
		c.selected = &copied
		c.selectedID = sel.ID
	}
	c.mu.Unlock()

	c.syncPreview(sel)
	c.updateExpandedAndFooter()
}

func (c *Controller) syncPreview(sel contracts.SearchResult) {
	if sel.ID == "" {
		c.hasSelectedProp.Set(false)
		c.noSelectedProp.Set(true)
		c.showPreviewImgProp.Set(false)
		c.showImgHintProp.Set(false)
		c.showPreviewTxtProp.Set(false)
		c.showCmdProp.Set(false)
		c.showMetaProp.Set(false)
		for i := 0; i < maxActionSlots; i++ {
			c.actionVis[i].Set(false)
		}
		return
	}

	c.hasSelectedProp.Set(true)
	c.noSelectedProp.Set(false)

	title := sel.Preview.Title
	if title == "" {
		title = sel.Title
	}
	c.previewTitleProp.Set(title)

	sub := ""
	if sel.Type == contracts.ResultFile && sel.Preview.Text != "" {
		sub = sel.Preview.Text
	} else if sel.Preview.Subtitle != "" {
		sub = sel.Preview.Subtitle
	} else {
		sub = sel.Subtitle
	}
	c.previewSubProp.Set(sub)
	c.showPreviewSubProp.Set(sub != "")

	if bmp := c.resolveIconBitmap(sel); bmp != nil {
		c.previewHdrBmpProp.Set(bmp)
		c.showHdrBmpProp.Set(true)
		c.showHdrIconProp.Set(false)
	} else {
		c.previewHdrIconProp.Set(resultGlyph(sel.Type, sel.Icon))
		c.showHdrBmpProp.Set(false)
		c.showHdrIconProp.Set(true)
	}

	// Text preview (non-file, non-image)
	showTxt := sel.Type != contracts.ResultFile && sel.Preview.Kind != contracts.PreviewImage && strings.TrimSpace(sel.Preview.Text) != ""
	if showTxt {
		txt := sel.Preview.Text
		if runes := []rune(txt); len(runes) > 900 {
			txt = string(runes[:900]) + "\n..."
		}
		c.previewTextProp.Set(txt)
	} else {
		c.previewTextProp.Set("")
	}
	c.showPreviewTxtProp.Set(showTxt)

	// Image / QR preview
	c.loadPreviewImageAsync(sel)

	// Plugin trigger usage + examples
	usage, examples := extractCommandExamples(sel)
	if usage != "" {
		c.cmdUsageProp.Set(usage)
		c.showCmdProp.Set(true)
		for i := 0; i < maxExampleSlots; i++ {
			if i < len(examples) {
				c.exampleProps[i].Set(examples[i])
				c.exampleVisProps[i].Set(true)
			} else {
				c.exampleProps[i].Set("")
				c.exampleVisProps[i].Set(false)
			}
		}
	} else {
		c.showCmdProp.Set(false)
		for i := 0; i < maxExampleSlots; i++ {
			c.exampleVisProps[i].Set(false)
		}
	}

	// Metadata + Evidence (combined up to 4 clean rows)
	metaRows := make([]contracts.LabelValue, 0, len(sel.Preview.Meta)+len(sel.Preview.Evidence))
	metaRows = append(metaRows, sel.Preview.Meta...)
	metaRows = append(metaRows, sel.Preview.Evidence...)
	c.showMetaProp.Set(len(metaRows) > 0)
	for i := 0; i < maxMetaSlots; i++ {
		if i < len(metaRows) {
			c.metaLabelProps[i].Set(metaRows[i].Label)
			c.metaValueProps[i].Set(metaRows[i].Value)
			c.metaVisProps[i].Set(true)
		} else {
			c.metaVisProps[i].Set(false)
		}
	}

	// Footer action buttons (up to 4)
	c.mu.Lock()
	for i := 0; i < maxActionSlots; i++ {
		if i < len(sel.Actions) {
			c.actionItems[i] = sel.Actions[i]
		} else {
			c.actionItems[i] = contracts.PreviewAction{}
		}
	}
	c.mu.Unlock()

	for i := 0; i < maxActionSlots; i++ {
		if i < len(sel.Actions) {
			c.actionLabels[i].Set(sel.Actions[i].Label)
			c.actionVis[i].Set(true)
		} else {
			c.actionVis[i].Set(false)
		}
	}
}

func (c *Controller) loadPreviewImageAsync(sel contracts.SearchResult) {
	c.mu.Lock()
	c.previewSeq++
	seq := c.previewSeq
	c.mu.Unlock()

	if sel.Preview.Kind != contracts.PreviewImage {
		c.previewImgProp.Set(nil)
		c.showPreviewImgProp.Set(false)
		c.showImgHintProp.Set(false)
		return
	}

	hint := sel.Preview.ImageHint
	if hint == "" {
		hint = "正在加载预览图..."
	}
	c.previewImgHintProp.Set(hint)
	c.showImgHintProp.Set(true)
	c.showPreviewImgProp.Set(false)

	qrText := payloadString(sel.Payload, "qrText")
	captureID := payloadString(sel.Payload, "captureId")
	if captureID == "" && payloadString(sel.Payload, "source") == "capture_history" {
		captureID = payloadString(sel.Payload, "sourceId")
	}
	clipboardID := payloadString(sel.Payload, "clipboardId")
	if clipboardID == "" && payloadString(sel.Payload, "source") == "clipboard_history" {
		clipboardID = payloadString(sel.Payload, "sourceId")
	}

	go func() {
		var bmp *fluidui.Bitmap
		cacheKey := ""
		switch {
		case qrText != "":
			cacheKey = "qr:" + qrText
			if cached, ok := c.previewBitmaps.Get(cacheKey); ok {
				bmp = cached
			} else if decoded := encodeQRBitmap(qrText); decoded != nil {
				c.previewBitmaps.Set(cacheKey, decoded)
				bmp = decoded
			}
		case captureID != "" && c.deps.Capture != nil:
			cacheKey = "cap:" + captureID
			if cached, ok := c.previewBitmaps.Get(cacheKey); ok {
				bmp = cached
			} else if decoded := decodeDataURLBitmap(c.deps.Capture.ThumbnailDataURL(captureID)); decoded != nil {
				c.previewBitmaps.Set(cacheKey, decoded)
				bmp = decoded
			}
		case clipboardID != "" && c.deps.Clipboard != nil:
			cacheKey = "clip:" + clipboardID
			if cached, ok := c.previewBitmaps.Get(cacheKey); ok {
				bmp = cached
			} else if decoded := decodeDataURLBitmap(c.deps.Clipboard.ThumbnailDataURL(clipboardID)); decoded != nil {
				c.previewBitmaps.Set(cacheKey, decoded)
				bmp = decoded
			}
		}

		c.mu.Lock()
		stale := seq != c.previewSeq
		c.mu.Unlock()
		if stale {
			return
		}
		if bmp != nil {
			c.previewImgProp.Set(bmp)
			c.showPreviewImgProp.Set(true)
			c.showImgHintProp.Set(false)
		} else {
			fallback := sel.Preview.ImageHint
			if fallback == "" {
				fallback = "图片预览不可用"
			}
			c.previewImgHintProp.Set(fallback)
			c.showPreviewImgProp.Set(false)
			c.showImgHintProp.Set(true)
		}
	}()
}

func (c *Controller) updateExpandedAndFooter() {
	c.mu.Lock()
	qTrim := strings.TrimSpace(c.queryProp.Get())
	nextExpanded := qTrim != "" || len(c.results) > 0 || c.lastAction != nil
	changedExpanded := nextExpanded != c.expanded
	c.expanded = nextExpanded
	elapsed := c.elapsedMs
	sel := c.selected
	last := c.lastAction
	c.mu.Unlock()

	c.expandedProp.Set(nextExpanded)
	c.showFooterProp.Set(nextExpanded)

	if last != nil {
		c.footerStatusProp.Set(last.Message)
		switch {
		case last.RequiresConfirmation:
			c.footerToneProp.Set(colorWarning)
		case !last.OK:
			c.footerToneProp.Set(colorDanger)
		default:
			c.footerToneProp.Set(colorPrimary)
		}
	} else {
		status := fmt.Sprintf("搜索耗时 %d 毫秒", elapsed)
		if sel != nil && len(sel.Actions) > 0 {
			status += "  ·  按 Enter " + sel.Actions[0].Label
		}
		c.footerStatusProp.Set(status)
		c.footerToneProp.Set(colorMutedText)
	}

	if changedExpanded {
		c.applyWindowSize(nextExpanded)
	}
}

func (c *Controller) applyWindowSize(expanded bool) {
	c.mu.Lock()
	win := c.window
	app := c.app
	c.mu.Unlock()
	if win == nil {
		return
	}
	w, h := launcherwindow.Size(expanded)
	if c.deps.OnDidResize != nil {
		c.deps.OnDidResize()
	}
	win.SetSize(w, h)
	if app != nil && app.Screen != nil {
		launcherwindow.ApplyPlacement(win, app.Screen.GetPrimary())
	}
}

func (c *Controller) applyCommandSuggestion(value string) {
	c.clearLastAction()
	c.clearPendingConfirmation()
	c.queryProp.Set(value)
	c.runSearch(value)
	c.mu.Lock()
	v := c.view
	c.mu.Unlock()
	if v != nil && v.UI != nil {
		v.UI.Post(func() {
			_ = v.UI.Focus(searchInputID)
			n := utf8.RuneCountInString(value)
			_ = v.UI.SetSelection(searchInputID, n, n)
		})
		v.Invalidate()
	}
}

func (c *Controller) setLastAction(result contracts.ActionResult, duration time.Duration) {
	effective := duration
	if result.RequiresConfirmation || !result.OK {
		if effective < 5*time.Second {
			effective = 5 * time.Second
		}
	}
	if effective <= 0 {
		effective = 1400 * time.Millisecond
	}

	c.mu.Lock()
	if c.lastActionTimer != nil {
		c.lastActionTimer.Stop()
	}
	copied := result
	c.lastAction = &copied
	c.lastActionTimer = time.AfterFunc(effective, func() {
		c.mu.Lock()
		if c.lastAction == &copied {
			c.lastAction = nil
			c.lastActionTimer = nil
		}
		c.mu.Unlock()
		c.updateExpandedAndFooter()
	})
	c.mu.Unlock()

	c.updateExpandedAndFooter()
}

func (c *Controller) clearLastAction() {
	c.mu.Lock()
	if c.lastActionTimer != nil {
		c.lastActionTimer.Stop()
		c.lastActionTimer = nil
	}
	c.lastAction = nil
	c.mu.Unlock()
}

func (c *Controller) setPendingConfirmation(key string, timeout time.Duration) {
	c.mu.Lock()
	if c.confirmTimer != nil {
		c.confirmTimer.Stop()
	}
	c.pendingConfirmKey = key
	c.confirmTimer = time.AfterFunc(timeout, func() {
		c.mu.Lock()
		if c.pendingConfirmKey == key {
			c.pendingConfirmKey = ""
			c.confirmTimer = nil
		}
		c.mu.Unlock()
	})
	c.mu.Unlock()
}

func (c *Controller) clearPendingConfirmation() {
	c.mu.Lock()
	c.pendingConfirmKey = ""
	if c.confirmTimer != nil {
		c.confirmTimer.Stop()
		c.confirmTimer = nil
	}
	c.mu.Unlock()
}

func (c *Controller) ClearTransientState() {
	c.clearPendingConfirmation()
	c.clearLastAction()
	c.updateExpandedAndFooter()
}

func (c *Controller) Reset() {
	c.mu.Lock()
	if c.debounceTimer != nil {
		c.debounceTimer.Stop()
		c.debounceTimer = nil
	}
	if c.searchCancel != nil {
		c.searchCancel()
		c.searchCancel = nil
	}
	c.searchSeq++
	c.results = nil
	c.selected = nil
	c.selectedID = ""
	c.isSearching = false
	c.elapsedMs = 0
	c.mu.Unlock()

	c.clearPendingConfirmation()
	c.clearLastAction()
	c.queryProp.Set("")
	c.resultsProp.Set(nil)
	c.selectedProp.Set(contracts.SearchResult{})
	c.countLabelProp.Set("0")
	c.showEmptyProp.Set(false)
	c.syncPreview(contracts.SearchResult{})
	c.updateExpandedAndFooter()
}

func (c *Controller) writeClipboardText(text string) bool {
	if c.deps.WriteClipboardText != nil {
		return c.deps.WriteClipboardText(text)
	}
	c.mu.Lock()
	app := c.app
	c.mu.Unlock()
	if app != nil && app.Clipboard != nil {
		return app.Clipboard.SetText(text)
	}
	return false
}

func (c *Controller) recordUse(resultID string) {
	if resultID != "" && c.deps.RecordResultUse != nil {
		go c.deps.RecordResultUse(resultID)
	}
}

func (c *Controller) requestHide() {
	if c.deps.OnRequestHide != nil {
		c.deps.OnRequestHide()
	}
}

func extractTriggerKeyword(result *contracts.SearchResult) string {
	if result == nil || result.Payload == nil {
		return ""
	}
	if kw := strings.TrimSpace(payloadString(result.Payload, "keyword")); kw != "" {
		return kw
	}
	usage, _ := extractCommandExamples(*result)
	fields := strings.Fields(usage)
	if len(fields) == 0 {
		return ""
	}
	return strings.Trim(fields[0], "<>[]")
}

func extractCommandExamples(result contracts.SearchResult) (string, []string) {
	if result.Type != contracts.ResultPluginTrigger || result.Payload == nil {
		return "", nil
	}
	raw, ok := result.Payload["commandSchema"]
	if !ok || raw == nil {
		return "", nil
	}
	schemaMap, ok := raw.(map[string]interface{})
	if !ok {
		return "", nil
	}
	usage := strings.TrimSpace(payloadString(schemaMap, "usage"))
	var examples []string
	if exRaw, ok := schemaMap["examples"]; ok && exRaw != nil {
		switch list := exRaw.(type) {
		case []string:
			for _, item := range list {
				if t := strings.TrimSpace(item); t != "" {
					examples = append(examples, t)
				}
			}
		case []interface{}:
			for _, item := range list {
				if s, ok := item.(string); ok {
					if t := strings.TrimSpace(s); t != "" {
						examples = append(examples, t)
					}
				}
			}
		}
	}
	return usage, examples
}

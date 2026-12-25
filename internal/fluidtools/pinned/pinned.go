package pinned

import (
	"fmt"
	"image/color"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
	// shadowPaddingDIP is chosen so multiplying by standard Windows DPI scales
	// (100%, 125%, 150%, 175%, 200%, 225%, 250%) always yields an exact integer
	// physical pixel padding, eliminating sub-pixel shift when toggling shadow.
	shadowPaddingDIP = 12

	minZoom          = 0.20
	maxZoom          = 4.00
	wheelZoomFactor  = 1.12
	minOpacity       = 0.20
	maxOpacity       = 1.00
	opacityStep      = 0.10
	minPinPixels     = 16
	ocrDrawerHeight  = 168
	feedbackDuration = 1600 * time.Millisecond

	pinRootID      = "pinned-root"
	pinFrameID     = "pinned-frame"
	pinScrollImgID = "pinned-scroll-img"
)

type physRect struct {
	X      int
	Y      int
	Width  int
	Height int
}

type monitorMetrics struct {
	Scale   float64
	Monitor physRect
	Work    physRect
}

type nativeHost interface {
	Detach()
	PlacePhysical(contentX, contentY, contentW, contentH, padPhys int, alwaysOnTop bool)
	CurrentWindowRect() (physRect, bool)
	CurrentScale() float64
	SyncAlwaysOnTop(onTop bool)
}

// Deps holds backend services and callbacks for a floating PinnedImageWindow.
type Deps struct {
	Pinned   *pinnedimage.Service
	OCR      *ocr.Service
	CopyText func(string) bool
}

// OpenWindow creates (or focuses) a frameless always-on-top FluidUI floating pin window.
func OpenWindow(app *application.App, deps Deps, pin pinnedimage.PinnedImage) application.Window {
	if app == nil {
		return nil
	}
	name := windowName(pin.ID)
	if existing, ok := app.Window.Get(name); ok {
		existing.Show().SetAlwaysOnTop(true)
		existing.Focus()
		return existing
	}

	metrics := detectMonitorMetrics(pin)
	ctrl := newControllerWithMetrics(deps, pin, metrics)
	content := fluidwin.Content(
		ctrl.buildTree,
		fluidwin.WithView(func(v *fluidwin.View) {
			v.ShowTheme(fluiduiapp.TransparentTheme())
			// Disable Wails' default 6px frameless resize border and HTCAPTION
			// override so 100% of the pinned image is clean client area.
			v.WindowChrome = &fluidwin.WindowChrome{
				Frameless: func() bool { return false },
				Drag:      func(x, y float64) bool { return false },
			}
			ctrl.attachView(v)
		}),
	)

	opts := windowOptionsWithMetrics(name, pin, metrics, ctrl.shadowEnabled, content)
	win := app.Window.NewFluidUIWindow(opts)
	ctrl.attachWindow(win)
	return win
}

func windowName(pinID string) string {
	id := strings.TrimSpace(pinID)
	if id == "" {
		return "pinned-image"
	}
	return "pinned-image-" + id
}

func initialDimensions(pin pinnedimage.PinnedImage) (int, int) {
	w := pin.Width
	if w <= 0 {
		w = pin.WindowW
	}
	if w <= 0 {
		w = 360
	}
	h := pin.Height
	if h <= 0 {
		h = pin.WindowH
	}
	if h <= 0 {
		h = 260
	}
	return w, h
}

func computeInitialViewport(basePhysW, basePhysH int, work physRect) (viewW, viewH int, scrollable bool) {
	if work.Width <= 0 || work.Height <= 0 {
		return max(1, basePhysW), max(1, basePhysH), false
	}
	maxW := max(minPinPixels, int(math.Round(float64(work.Width)*0.85)))
	maxH := max(minPinPixels, int(math.Round(float64(work.Height)*0.85)))
	scrollable = basePhysW > maxW || basePhysH > maxH
	if !scrollable {
		return max(1, basePhysW), max(1, basePhysH), false
	}
	return min(basePhysW, maxW), min(basePhysH, maxH), true
}

func windowOptions(name string, pin pinnedimage.PinnedImage, content application.Content) application.FluidUIWindowOptions {
	metrics := monitorMetrics{
		Scale:   1.0,
		Monitor: physRect{Width: 1920, Height: 1080},
		Work:    physRect{Width: 1920, Height: 1080},
	}
	return windowOptionsWithMetrics(name, pin, metrics, true, content)
}

func windowOptionsWithMetrics(name string, pin pinnedimage.PinnedImage, metrics monitorMetrics, shadowEnabled bool, content application.Content) application.FluidUIWindowOptions {
	scale := metrics.Scale
	if scale <= 0 {
		scale = 1.0
	}
	basePhysW, basePhysH := initialDimensions(pin)
	viewPhysW, viewPhysH, _ := computeInitialViewport(basePhysW, basePhysH, metrics.Work)
	contentDipW := max(1, int(math.Round(float64(viewPhysW)/scale)))
	contentDipH := max(1, int(math.Round(float64(viewPhysH)/scale)))

	padDIP := 0
	if shadowEnabled {
		padDIP = shadowPaddingDIP
	}
	winDipW := contentDipW + padDIP*2
	winDipH := contentDipH + padDIP*2

	title := strings.TrimSpace(pin.Title)
	if title == "" {
		title = "Fancun 贴图"
	}
	opts := application.FluidUIWindowOptions{
		Name:             name,
		Title:            title,
		Content:          content,
		Width:            winDipW,
		Height:           winDipH,
		MinWidth:         minPinPixels,
		MinHeight:        minPinPixels,
		AlwaysOnTop:      true,
		Frameless:        true,
		DisableResize:    true,
		BackgroundType:   application.BackgroundTypeTransparent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		InitialPosition:  application.WindowCentered,
		Windows: application.WindowsWindow{
			Theme:                             application.Light,
			DisableIcon:                       true,
			DisableFramelessWindowDecorations: true,
			HiddenOnTaskbar:                   true,
		},
	}
	if pin.Positioned {
		opts.X = pin.WindowX - padDIP
		opts.Y = pin.WindowY - padDIP
		opts.InitialPosition = application.WindowXY
	}
	return opts
}

type controller struct {
	deps      Deps
	pin       pinnedimage.PinnedImage
	bitmap    *fluidui.Bitmap
	closeOnce sync.Once
	closed    atomic.Bool

	// Initial physical pixel dimensions & monitor metrics
	basePhysW   int
	basePhysH   int
	viewPhysW   int
	viewPhysH   int
	scrollable  bool
	metrics     monitorMetrics
	canOCR      bool
	isTextPin   bool

	mu             sync.Mutex
	win            application.Window
	view           *fluidwin.View
	host           nativeHost
	scale          float64
	zoom           float64
	opacity        float64
	shadowEnabled  bool
	alwaysOnTop    bool
	ocrRunning     bool
	ocrDrawerOpen  bool
	contentPhysX   int
	contentPhysY   int
	contentPhysW   int
	contentPhysH   int
	contentTracked bool
	feedbackSeq    uint64
	feedbackTimer  *time.Timer

	// Reactive UI properties
	shadowEnabledProp *fluidui.Property[bool]
	opacityProp       *fluidui.Property[float64]
	scrollImgWProp    *fluidui.Property[float64]
	scrollImgHProp    *fluidui.Property[float64]
	feedbackProp      *fluidui.Property[string]
	showFeedbackProp  *fluidui.Property[bool]
	showOCRDrawerProp *fluidui.Property[bool]
	ocrStatusProp     *fluidui.Property[string]
	ocrTextProp       *fluidui.Property[string]
	hasOCRTextProp    *fluidui.Property[bool]
}

func newController(deps Deps, pin pinnedimage.PinnedImage) *controller {
	return newControllerWithMetrics(deps, pin, monitorMetrics{
		Scale:   1.0,
		Monitor: physRect{Width: 1920, Height: 1080},
		Work:    physRect{Width: 1920, Height: 1080},
	})
}

func newControllerWithMetrics(deps Deps, pin pinnedimage.PinnedImage, metrics monitorMetrics) *controller {
	scale := metrics.Scale
	if scale <= 0 {
		scale = 1.0
	}
	basePhysW, basePhysH := initialDimensions(pin)
	viewPhysW, viewPhysH, scrollable := computeInitialViewport(basePhysW, basePhysH, metrics.Work)
	bmp := decodePinnedBitmap(pin)
	canOCR := canRunOCR(deps.OCR, pin)
	isTextPin := bmp == nil && strings.TrimSpace(pin.Text) != ""

	contentX, contentY, tracked := resolveInitialContentOrigin(pin, viewPhysW, viewPhysH, scale, metrics.Work)
	scrollDipW := math.Max(1, float64(basePhysW)/scale)
	scrollDipH := math.Max(1, float64(basePhysH)/scale)

	return &controller{
		deps:              deps,
		pin:               pin,
		bitmap:            bmp,
		basePhysW:         basePhysW,
		basePhysH:         basePhysH,
		viewPhysW:         viewPhysW,
		viewPhysH:         viewPhysH,
		scrollable:        scrollable,
		metrics:           metrics,
		canOCR:            canOCR,
		isTextPin:         isTextPin,
		scale:             scale,
		zoom:              1.0,
		opacity:           1.0,
		shadowEnabled:     true,
		alwaysOnTop:       true,
		contentPhysX:      contentX,
		contentPhysY:      contentY,
		contentPhysW:      viewPhysW,
		contentPhysH:      viewPhysH,
		contentTracked:    tracked,
		shadowEnabledProp: fluidui.NewProperty(true),
		opacityProp:       fluidui.NewProperty(1.0),
		scrollImgWProp:    fluidui.NewProperty(scrollDipW),
		scrollImgHProp:    fluidui.NewProperty(scrollDipH),
		feedbackProp:      fluidui.NewProperty(""),
		showFeedbackProp:  fluidui.NewProperty(false),
		showOCRDrawerProp: fluidui.NewProperty(false),
		ocrStatusProp:     fluidui.NewProperty(""),
		ocrTextProp:       fluidui.NewProperty(""),
		hasOCRTextProp:    fluidui.NewProperty(false),
	}
}

func resolveInitialContentOrigin(pin pinnedimage.PinnedImage, viewPhysW, viewPhysH int, scale float64, work physRect) (int, int, bool) {
	if pin.PhysicalPositioned {
		return pin.PhysicalX, pin.PhysicalY, true
	}
	if pin.Positioned {
		return int(math.Round(float64(pin.WindowX) * scale)), int(math.Round(float64(pin.WindowY) * scale)), true
	}
	if work.Width > 0 && work.Height > 0 {
		return work.X + (work.Width-viewPhysW)/2, work.Y + (work.Height-viewPhysH)/2, true
	}
	return 0, 0, false
}

func decodePinnedBitmap(pin pinnedimage.PinnedImage) *fluidui.Bitmap {
	if bmp := fluiduiapp.DecodeDataURLBitmap(pin.DataURL); bmp != nil {
		return bmp
	}
	if path := strings.TrimSpace(pin.ImagePath); path != "" {
		if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
			return fluiduiapp.DecodePNGBytes(raw)
		}
	}
	return nil
}

func canRunOCR(svc *ocr.Service, pin pinnedimage.PinnedImage) bool {
	if svc == nil || !pin.CanOCR {
		return false
	}
	if strings.TrimSpace(pin.ImagePath) != "" {
		return true
	}
	return (pin.Source == "capture" || pin.Source == "clipboard") && strings.TrimSpace(pin.SourceID) != ""
}

func copyActionLabel(pin pinnedimage.PinnedImage) string {
	if strings.TrimSpace(pin.Text) != "" {
		return "复制文本"
	}
	return "复制图片"
}

func pinShadows() []fluidui.BoxShadow {
	return []fluidui.BoxShadow{
		{X: 0, Y: 3, Blur: 10, Spread: 0, Color: color.NRGBA{R: 0, G: 0, B: 0, A: 72}},
		{X: 0, Y: 1, Blur: 3, Spread: 0, Color: color.NRGBA{R: 0, G: 0, B: 0, A: 36}},
	}
}

func (c *controller) currentShadowPadDIP() int {
	c.mu.Lock()
	enabled := c.shadowEnabled
	c.mu.Unlock()
	if enabled {
		return shadowPaddingDIP
	}
	return 0
}

func (c *controller) currentShadowPadPhys() int {
	c.mu.Lock()
	enabled := c.shadowEnabled
	scale := c.scale
	c.mu.Unlock()
	if !enabled {
		return 0
	}
	if scale <= 0 {
		scale = 1.0
	}
	return int(math.Round(float64(shadowPaddingDIP) * scale))
}

func (c *controller) attachView(v *fluidwin.View) {
	c.mu.Lock()
	c.view = v
	c.mu.Unlock()

	bindShadowPadding(v.UI, pinRootID, c.shadowEnabledProp)
	bindShadowStyle(v.UI, pinFrameID, c.shadowEnabledProp)
	bindOpacity(v.UI, pinFrameID, c.opacityProp)
	if c.scrollable {
		bindScrollImageSize(v.UI, pinScrollImgID, c.scrollImgWProp, c.scrollImgHProp)
	}

	prevKey := v.UI.OnKey
	v.UI.OnKey = func(key fluidui.Key, mods fluidui.Modifiers) bool {
		if c.handleKey(key, mods) {
			return true
		}
		if prevKey != nil {
			return prevKey(key, mods)
		}
		return false
	}

	prevClose := v.Close
	v.Close = func() {
		c.teardown(false)
		if prevClose != nil {
			prevClose()
		}
	}
}

func (c *controller) attachWindow(win application.Window) {
	if win == nil {
		return
	}
	c.mu.Lock()
	c.win = win
	c.mu.Unlock()

	if host := attachNativeHost(win, c); host != nil {
		c.mu.Lock()
		c.host = host
		if s := host.CurrentScale(); s > 0 {
			c.scale = s
		}
		c.mu.Unlock()
		c.placeInitialNativeWindow()
	}

	if c.scrollable {
		c.showFeedback("滚轮浏览长图 · Ctrl+滚轮缩放 · 右键菜单 · 双击关闭")
	}
}

func (c *controller) placeInitialNativeWindow() {
	c.mu.Lock()
	host := c.host
	tracked := c.contentTracked
	x, y, w, h := c.contentPhysX, c.contentPhysY, c.contentPhysW, c.contentPhysH
	onTop := c.alwaysOnTop
	c.mu.Unlock()
	if host == nil || !tracked {
		return
	}
	padPhys := c.currentShadowPadPhys()
	host.PlacePhysical(x, y, w, h, padPhys, onTop)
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
	var body fluidui.Element
	switch {
	case c.bitmap != nil && c.scrollable:
		img := fluidui.Image(c.bitmap).
			ID(pinScrollImgID).
			Fit(fluidui.ImageFill).
			Radius(0).
			Width(fluidui.Px(c.scrollImgWProp.Get())).
			Height(fluidui.Px(c.scrollImgHProp.Get()))
		body = fluidui.ScrollArea(img).Fill()
	case c.bitmap != nil:
		body = fluidui.Image(c.bitmap).
			Fit(fluidui.ImageFill).
			Radius(0).
			Fill()
	case c.isTextPin:
		body = fluidui.ScrollArea(
			fluidui.FlexColumn(
				fluidui.Text(c.pin.Text).
					FontSize(13).
					Color(fluidui.RGB(0xF1F5F9)).
					Wrap(),
			).Fluid().Padding(14),
		).Fill().Background(fluidui.Solid(color.NRGBA{R: 36, G: 38, B: 48, A: 235}))
	default:
		body = fluidui.FlexColumn(
			fluidui.Text("图片加载失败").
				FontSize(12).
				Color(fluidui.RGB(0xF8FAFC)),
		).
			Fill().
			Align(fluidui.AlignCenter).
			Justify(fluidui.JustifyCenter).
			Background(fluidui.Solid(fluiduiapp.ColorDarkSurface))
	}

	ocrDrawer := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.Text("OCR 识别结果").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground),
			fluidui.Text("").BindText(c.ocrStatusProp).FontSize(11).Color(fluiduiapp.ColorMuted),
			fluidui.FlexRow().Grow(1),
			fluidui.Button("复制全文").
				Variant(fluidui.Default).
				Height(fluidui.Px(26)).
				BindEnabled(c.hasOCRTextProp).
				OnClick(func() { c.copyOCRText() }),
			fluidui.NewButton("关闭 OCR 面板", fluidui.ButtonProps{
				Variant:  fluidui.Ghost,
				Icons:    fluidui.IconSlots{Leading: lucide.X},
				IconOnly: true,
				OnClick:  func() { c.setOCRDrawerOpen(false) },
			}).Small().NoShrink(),
		).Align(fluidui.AlignCenter).Gap(6),
		readOnlyTextarea(c.ocrTextProp, "识别文本将显示在这里", ocrDrawerHeight-52),
	).
		Gap(6).
		Padding(8, 10).
		Height(fluidui.Px(ocrDrawerHeight)).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorderStrong)).
		BindVisible(c.showOCRDrawerProp)

	// Pure borderless frame: only carries an external drop shadow when shadowEnabled is true.
	// When shadow is disabled, Shadows becomes nil and outer padding becomes 0,
	// leaving literally zero chrome around the pinned image pixels.
	frame := fluidui.FlexColumn(
		fluidui.FlexColumn(body).Fill().Grow(1).MinHeight(fluidui.Px(0)),
		ocrDrawer,
	).
		ID(pinFrameID).
		Fill().
		Grow(1).
		MinHeight(fluidui.Px(0)).
		Radius(0).
		Shadow(pinShadows()...).
		WithOpacity(1.0)

	// Non-layout-shifting dark pill toast for transient feedback (copy, zoom%, opacity%, OCR).
	feedbackToast := fluidui.FlexRow(
		fluidui.Text("").
			BindText(c.feedbackProp).
			FontSize(11).
			Color(fluidui.RGB(0xF8FAFC)),
	).
		Padding(5, 10).
		Radius(6).
		Background(fluidui.Solid(color.NRGBA{R: 15, G: 23, B: 42, A: 218})).
		Absolute(fluidui.Length{}, fluidui.Px(14), fluidui.Px(14), fluidui.Length{}).
		BindVisible(c.showFeedbackProp)

	root := fluidui.FlexColumn(
		frame,
		feedbackToast,
	).
		ID(pinRootID).
		Fill().
		Padding(shadowPaddingDIP)

	return root
}

func (c *controller) handleKey(key fluidui.Key, mods fluidui.Modifiers) bool {
	if key == fluidui.KeyEscape {
		c.closePin()
		return true
	}
	if mods.Control || mods.Meta {
		switch key {
		case fluidui.KeyC:
			c.copySource()
			return true
		case fluidui.Key0:
			c.resetZoom()
			return true
		case fluidui.KeyEqual:
			c.zoomByFactor(wheelZoomFactor, nil)
			return true
		case fluidui.KeyMinus:
			c.zoomByFactor(1.0/wheelZoomFactor, nil)
			return true
		}
	}
	return false
}

func (c *controller) currentContentRectLocked() (int, int, int, int) {
	padPhys := 0
	if c.shadowEnabled {
		scale := c.scale
		if scale <= 0 {
			scale = 1.0
		}
		padPhys = int(math.Round(float64(shadowPaddingDIP) * scale))
	}
	drawerPhys := 0
	if c.ocrDrawerOpen {
		scale := c.scale
		if scale <= 0 {
			scale = 1.0
		}
		drawerPhys = int(math.Round(float64(ocrDrawerHeight) * scale))
	}
	if c.host != nil {
		if rect, ok := c.host.CurrentWindowRect(); ok && rect.Width > 0 && rect.Height > 0 {
			cx := rect.X + padPhys
			cy := rect.Y + padPhys
			cw := max(minPinPixels, rect.Width-padPhys*2)
			ch := max(minPinPixels, rect.Height-padPhys*2-drawerPhys)
			c.contentPhysX, c.contentPhysY = cx, cy
			c.contentPhysW, c.contentPhysH = cw, ch
			c.contentTracked = true
			return cx, cy, cw, ch
		}
	}
	return c.contentPhysX, c.contentPhysY, max(minPinPixels, c.contentPhysW), max(minPinPixels, c.contentPhysH)
}

func (c *controller) applyGeometryLocked(contentX, contentY, contentW, contentH int) {
	c.contentPhysX = contentX
	c.contentPhysY = contentY
	c.contentPhysW = max(minPinPixels, contentW)
	c.contentPhysH = max(minPinPixels, contentH)
	c.contentTracked = true

	scale := c.scale
	if c.host != nil {
		if s := c.host.CurrentScale(); s > 0 {
			scale = s
			c.scale = s
		}
	}
	if scale <= 0 {
		scale = 1.0
	}
	padPhys := 0
	if c.shadowEnabled {
		padPhys = int(math.Round(float64(shadowPaddingDIP) * scale))
	}
	drawerPhys := 0
	if c.ocrDrawerOpen {
		drawerPhys = int(math.Round(float64(ocrDrawerHeight) * scale))
	}

	host := c.host
	win := c.win
	onTop := c.alwaysOnTop
	totalContentH := c.contentPhysH + drawerPhys

	if host != nil {
		host.PlacePhysical(contentX, contentY, c.contentPhysW, totalContentH, padPhys, onTop)
	} else if win != nil {
		dipW := max(minPinPixels, int(math.Round(float64(c.contentPhysW+padPhys*2)/scale)))
		dipH := max(minPinPixels, int(math.Round(float64(totalContentH+padPhys*2)/scale)))
		win.SetSize(dipW, dipH)
	}

	if c.deps.Pinned != nil && strings.TrimSpace(c.pin.ID) != "" {
		dipX := int(math.Round(float64(contentX) / scale))
		dipY := int(math.Round(float64(contentY) / scale))
		c.deps.Pinned.SetPinnedPosition(c.pin.ID, dipX, dipY)
	}
}

func (c *controller) syncMovedPosition(winRect physRect) {
	c.mu.Lock()
	scale := c.scale
	if c.host != nil {
		if s := c.host.CurrentScale(); s > 0 {
			scale = s
			c.scale = s
		}
	}
	if scale <= 0 {
		scale = 1.0
	}
	padPhys := 0
	if c.shadowEnabled {
		padPhys = int(math.Round(float64(shadowPaddingDIP) * scale))
	}
	c.contentPhysX = winRect.X + padPhys
	c.contentPhysY = winRect.Y + padPhys
	c.contentTracked = true
	dipX := int(math.Round(float64(c.contentPhysX) / scale))
	dipY := int(math.Round(float64(c.contentPhysY) / scale))
	pinnedSvc := c.deps.Pinned
	pinID := strings.TrimSpace(c.pin.ID)
	c.mu.Unlock()

	if pinnedSvc != nil && pinID != "" {
		pinnedSvc.SetPinnedPosition(pinID, dipX, dipY)
	}
}

// toggleShadow switches the drop shadow ON/OFF while keeping the image pixels
// locked at the exact same screen coordinates (0px visual jump).
func (c *controller) toggleShadow() {
	c.mu.Lock()
	cx, cy, cw, ch := c.currentContentRectLocked()
	c.shadowEnabled = !c.shadowEnabled
	next := c.shadowEnabled
	c.mu.Unlock()

	c.shadowEnabledProp.Set(next)

	c.mu.Lock()
	c.applyGeometryLocked(cx, cy, cw, ch)
	c.mu.Unlock()

	c.invalidate()
}

func (c *controller) setOpacity(value float64) {
	clamped := clampOpacity(value)
	c.mu.Lock()
	c.opacity = clamped
	c.mu.Unlock()
	c.opacityProp.Set(clamped)
	c.showFeedback(fmt.Sprintf("透明度 %d%%", int(math.Round(clamped*100))))
	c.invalidate()
}

func (c *controller) adjustOpacity(delta float64) {
	c.mu.Lock()
	next := clampOpacity(c.opacity + delta)
	changed := math.Abs(next-c.opacity) >= 0.005
	c.opacity = next
	c.mu.Unlock()
	if !changed {
		return
	}
	c.opacityProp.Set(next)
	c.showFeedback(fmt.Sprintf("透明度 %d%%", int(math.Round(next*100))))
	c.invalidate()
}

func (c *controller) zoomByFactor(factor float64, anchorScreen *[2]int) {
	c.mu.Lock()
	target := clampZoom(c.zoom * factor)
	c.mu.Unlock()
	c.setZoom(target, anchorScreen)
}

func (c *controller) resetZoom() {
	c.setZoom(1.0, nil)
}

func (c *controller) fitScrollableWidth() {
	if !c.scrollable || c.basePhysW <= 0 {
		return
	}
	c.mu.Lock()
	_, _, cw, _ := c.currentContentRectLocked()
	c.mu.Unlock()
	target := clampZoom(float64(cw) / float64(c.basePhysW))
	c.setZoom(target, nil)
}

func (c *controller) setZoom(target float64, anchorScreen *[2]int) {
	target = clampZoom(target)
	c.mu.Lock()
	if math.Abs(target-c.zoom) < 0.001 {
		c.mu.Unlock()
		return
	}

	if c.scrollable {
		c.zoom = target
		scale := c.scale
		if scale <= 0 {
			scale = 1.0
		}
		imgW := math.Max(1, float64(c.basePhysW)*target/scale)
		imgH := math.Max(1, float64(c.basePhysH)*target/scale)
		c.mu.Unlock()

		c.scrollImgWProp.Set(imgW)
		c.scrollImgHProp.Set(imgH)
		c.showFeedback(formatZoomPercent(target))
		c.invalidate()
		return
	}

	oldX, oldY, oldW, oldH := c.currentContentRectLocked()
	maxW := max(c.viewPhysW, c.metrics.Monitor.Width*2)
	maxH := max(c.viewPhysH, c.metrics.Monitor.Height*2)
	if maxW <= 0 {
		maxW = c.viewPhysW * 4
	}
	if maxH <= 0 {
		maxH = c.viewPhysH * 4
	}

	newW := clampIntRange(int(math.Round(float64(c.viewPhysW)*target)), minPinPixels, maxW)
	newH := clampIntRange(int(math.Round(float64(c.viewPhysH)*target)), minPinPixels, maxH)

	// Preserve exact aspect ratio if either side hits clamp bounds.
	effective := math.Min(float64(newW)/float64(max(1, c.viewPhysW)), float64(newH)/float64(max(1, c.viewPhysH)))
	newW = max(minPinPixels, int(math.Round(float64(c.viewPhysW)*effective)))
	newH = max(minPinPixels, int(math.Round(float64(c.viewPhysH)*effective)))
	c.zoom = clampZoom(effective)

	var newX, newY int
	if anchorScreen != nil && oldW > 0 && oldH > 0 {
		relX := clampFloat(float64(anchorScreen[0]-oldX)/float64(oldW), 0.0, 1.0)
		relY := clampFloat(float64(anchorScreen[1]-oldY)/float64(oldH), 0.0, 1.0)
		newX = int(math.Round(float64(anchorScreen[0]) - relX*float64(newW)))
		newY = int(math.Round(float64(anchorScreen[1]) - relY*float64(newH)))
	} else {
		newX = oldX + (oldW-newW)/2
		newY = oldY + (oldH-newH)/2
	}

	finalZoom := c.zoom
	c.applyGeometryLocked(newX, newY, newW, newH)
	c.mu.Unlock()

	c.showFeedback(formatZoomPercent(finalZoom))
	c.invalidate()
}

func (c *controller) computeTargetWindowSize() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	scale := c.scale
	if scale <= 0 {
		scale = 1.0
	}
	padPhys := 0
	if c.shadowEnabled {
		padPhys = int(math.Round(float64(shadowPaddingDIP) * scale))
	}
	drawerPhys := 0
	if c.ocrDrawerOpen {
		drawerPhys = int(math.Round(float64(ocrDrawerHeight) * scale))
	}
	return c.contentPhysW + padPhys*2, c.contentPhysH + drawerPhys + padPhys*2
}

func (c *controller) toggleAlwaysOnTop() {
	c.mu.Lock()
	c.alwaysOnTop = !c.alwaysOnTop
	onTop := c.alwaysOnTop
	win := c.win
	host := c.host
	c.mu.Unlock()

	if win != nil {
		win.SetAlwaysOnTop(onTop)
	}
	if host != nil {
		host.SyncAlwaysOnTop(onTop)
	}
	if onTop {
		c.showFeedback("已保持置顶")
	} else {
		c.showFeedback("已取消置顶")
	}
}

func (c *controller) copySource() {
	if text := strings.TrimSpace(c.pin.Text); text != "" {
		if c.copyText(text) {
			c.showFeedback("文本已复制")
		} else {
			c.showFeedback("复制失败")
		}
		return
	}
	if path := strings.TrimSpace(c.pin.ImagePath); path != "" {
		go func() {
			if err := clipboardhistory.WriteImageToSystemClipboard(path); err != nil {
				if c.copyText(path) {
					c.showFeedback("已复制图片路径")
				} else {
					c.showFeedback("复制失败")
				}
				return
			}
			c.showFeedback("图片已复制")
		}()
		return
	}
	c.showFeedback("没有可复制的内容")
}

func (c *controller) runOCR() {
	if !c.canOCR {
		c.showFeedback("当前贴图不支持 OCR")
		return
	}
	c.mu.Lock()
	if c.ocrRunning {
		c.mu.Unlock()
		return
	}
	c.ocrRunning = true
	c.mu.Unlock()
	c.showFeedback("OCR 识别中...")

	go func() {
		defer func() {
			c.mu.Lock()
			c.ocrRunning = false
			c.mu.Unlock()
		}()

		var res ocr.Result
		switch {
		case c.pin.Source == "capture" && c.pin.SourceID != "":
			res = c.deps.OCR.RecognizePinnedCapture(c.pin.SourceID)
		case c.pin.Source == "clipboard" && c.pin.SourceID != "":
			res = c.deps.OCR.RecognizePinnedClipboardImage(c.pin.SourceID)
		default:
			res = c.deps.OCR.RecognizeImagePath(c.pin.ImagePath)
		}
		if c.closed.Load() {
			return
		}

		if res.OK {
			text := strings.TrimSpace(res.Text)
			status := fmt.Sprintf("%s · %dms", nonEmpty(res.Provider, "OCR"), res.ElapsedMs)
			if len(res.Lines) > 0 {
				status += fmt.Sprintf(" · %d 行", len(res.Lines))
			}
			c.ocrStatusProp.Set(status)
			if text == "" {
				c.ocrTextProp.Set("")
				c.hasOCRTextProp.Set(false)
				c.showFeedback("未识别到文字")
				return
			}
			c.ocrTextProp.Set(text)
			c.hasOCRTextProp.Set(true)
			if c.copyText(text) {
				c.showFeedback("OCR 文本已复制")
			} else {
				c.showFeedback("OCR 识别完成")
			}
		} else {
			errMsg := nonEmpty(res.Error, "OCR 识别失败")
			c.showFeedback("OCR 失败：" + errMsg)
		}
	}()
}

func (c *controller) setOCRDrawerOpen(open bool) {
	c.mu.Lock()
	if c.ocrDrawerOpen == open {
		c.mu.Unlock()
		return
	}
	cx, cy, cw, ch := c.currentContentRectLocked()
	c.ocrDrawerOpen = open
	c.mu.Unlock()

	c.showOCRDrawerProp.Set(open)

	c.mu.Lock()
	c.applyGeometryLocked(cx, cy, cw, ch)
	c.mu.Unlock()

	c.invalidate()
}

func (c *controller) copyOCRText() {
	text := strings.TrimSpace(c.ocrTextProp.Get())
	if text == "" || !c.hasOCRTextProp.Get() {
		c.showFeedback("没有可复制的 OCR 文本")
		return
	}
	if c.copyText(text) {
		c.showFeedback("OCR 文本已复制")
	} else {
		c.showFeedback("复制失败")
	}
}

func (c *controller) isInsideOCRDrawer(clientY, clientH int) bool {
	c.mu.Lock()
	open := c.ocrDrawerOpen
	scale := c.scale
	padPhys := 0
	if c.shadowEnabled {
		if scale <= 0 {
			scale = 1.0
		}
		padPhys = int(math.Round(float64(shadowPaddingDIP) * scale))
	}
	c.mu.Unlock()
	if !open {
		return false
	}
	if scale <= 0 {
		scale = 1.0
	}
	drawerPhys := int(math.Round(float64(ocrDrawerHeight) * scale))
	return clientY >= clientH-padPhys-drawerPhys
}

func (c *controller) isInsideScrollbar(clientX, clientW int) bool {
	if !c.scrollable {
		return false
	}
	c.mu.Lock()
	scale := c.scale
	padPhys := 0
	if c.shadowEnabled {
		if scale <= 0 {
			scale = 1.0
		}
		padPhys = int(math.Round(float64(shadowPaddingDIP) * scale))
	}
	c.mu.Unlock()
	if scale <= 0 {
		scale = 1.0
	}
	barWidth := int(math.Round(18 * scale))
	return clientX >= clientW-padPhys-barWidth
}

type menuSnapshot struct {
	CopyLabel     string
	CanOCR        bool
	OCRRunning    bool
	HasOCRText    bool
	OCRDrawerOpen bool
	Zoom          float64
	Scrollable    bool
	Opacity       float64
	ShadowEnabled bool
	AlwaysOnTop   bool
}

func (c *controller) menuState() menuSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return menuSnapshot{
		CopyLabel:     copyActionLabel(c.pin),
		CanOCR:        c.canOCR,
		OCRRunning:    c.ocrRunning,
		HasOCRText:    c.hasOCRTextProp.Get(),
		OCRDrawerOpen: c.ocrDrawerOpen,
		Zoom:          c.zoom,
		Scrollable:    c.scrollable,
		Opacity:       c.opacity,
		ShadowEnabled: c.shadowEnabled,
		AlwaysOnTop:   c.alwaysOnTop,
	}
}

func (c *controller) closePin() {
	c.teardown(true)
}

func (c *controller) teardown(closeWin bool) {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		c.mu.Lock()
		if c.feedbackTimer != nil {
			c.feedbackTimer.Stop()
			c.feedbackTimer = nil
		}
		host := c.host
		c.host = nil
		win := c.win
		c.win = nil
		c.view = nil
		c.bitmap = nil
		c.mu.Unlock()

		if host != nil {
			host.Detach()
		}
		if c.deps.Pinned != nil && strings.TrimSpace(c.pin.ID) != "" {
			c.deps.Pinned.ClosePinned(c.pin.ID)
		}
		if closeWin && win != nil {
			win.Close()
		}
	})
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
			c.showFeedbackProp.Set(false)
			c.invalidate()
		}
	})
	c.mu.Unlock()

	c.feedbackProp.Set(message)
	c.showFeedbackProp.Set(strings.TrimSpace(message) != "")
	c.invalidate()
}

func clampZoom(v float64) float64 {
	rounded := math.Round(v*1000) / 1000
	if rounded < minZoom {
		return minZoom
	}
	if rounded > maxZoom {
		return maxZoom
	}
	return rounded
}

func clampOpacity(v float64) float64 {
	rounded := math.Round(v*100) / 100
	if rounded < minOpacity {
		return minOpacity
	}
	if rounded > maxOpacity {
		return maxOpacity
	}
	return rounded
}

func clampIntRange(v, low, high int) int {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}

func clampFloat(v, low, high float64) float64 {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}

func formatZoomPercent(v float64) string {
	return fmt.Sprintf("%d%%", int(math.Round(v*100)))
}

func nonEmpty(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}

func readOnlyTextarea(prop *fluidui.Property[string], placeholder string, height float64) fluidui.Element {
	el := fluidui.Textarea().
		Placeholder(placeholder).
		BindValue(prop).
		WithFontFamily(fluidui.MonospaceFont).
		FontSize(12).
		Height(fluidui.Px(height)).
		Width(fluidui.Percent(100))
	if el.Widget != nil {
		el.Widget.ReadOnly = true
	}
	return el
}

func bindShadowPadding(ui *fluidui.UI, id string, prop *fluidui.Property[bool]) {
	if ui == nil || prop == nil || id == "" {
		return
	}
	_, _ = fluidui.Bind(ui, id, prop, fluidui.Target[bool]{
		Name:   "pin-shadow-padding",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, enabled bool) error {
			pad := 0.0
			if enabled {
				pad = shadowPaddingDIP
			}
			w.Flex.Padding = fluidui.Edges{Top: pad, Right: pad, Bottom: pad, Left: pad}
			return nil
		},
	})
}

func bindShadowStyle(ui *fluidui.UI, id string, prop *fluidui.Property[bool]) {
	if ui == nil || prop == nil || id == "" {
		return
	}
	_, _ = fluidui.Bind(ui, id, prop, fluidui.Target[bool]{
		Name:   "pin-shadow-style",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, enabled bool) error {
			if enabled {
				w.Surface = &fluidui.SurfaceStyle{
					Radius:  0,
					Shadows: pinShadows(),
				}
				w.SurfaceParts = fluidui.SurfaceShadow
			} else {
				w.Surface = nil
				w.SurfaceParts = 0
			}
			return nil
		},
	})
}

func bindOpacity(ui *fluidui.UI, id string, prop *fluidui.Property[float64]) {
	if ui == nil || prop == nil || id == "" {
		return
	}
	_, _ = fluidui.Bind(ui, id, prop, fluidui.Target[float64]{
		Name:   "pin-opacity",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, v float64) error {
			val := clampOpacity(v)
			w.Opacity = &val
			return nil
		},
	})
}

func bindScrollImageSize(ui *fluidui.UI, id string, wProp, hProp *fluidui.Property[float64]) {
	if ui == nil || id == "" {
		return
	}
	if wProp != nil {
		_, _ = fluidui.Bind(ui, id, wProp, fluidui.Target[float64]{
			Name:   "pin-scroll-width",
			OneWay: true,
			Apply: func(_ *fluidui.UI, w *fluidui.Widget, v float64) error {
				w.Flex.Width = fluidui.Px(math.Max(1, v))
				return nil
			},
		})
	}
	if hProp != nil {
		_, _ = fluidui.Bind(ui, id, hProp, fluidui.Target[float64]{
			Name:   "pin-scroll-height",
			OneWay: true,
			Apply: func(_ *fluidui.UI, w *fluidui.Widget, v float64) error {
				w.Flex.Height = fluidui.Px(math.Max(1, v))
				return nil
			},
		})
	}
}

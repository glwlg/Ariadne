package pinned

import (
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fancun/internal/clipboardhistory"
	"fancun/internal/mygoui"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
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
)

var (
	openWindowsMu sync.Mutex
	openWindows   = make(map[string]*mygo.Window)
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

// OpenWindow creates (or focuses) a frameless always-on-top MyGo floating pin window.
func OpenWindow(deps Deps, pin pinnedimage.PinnedImage) *mygo.Window {
	name := windowName(pin.ID)

	openWindowsMu.Lock()
	if existing, ok := openWindows[name]; ok {
		if existing != nil && !existing.IsDestroyed() {
			openWindowsMu.Unlock()
			existing.Show()
			existing.SetAlwaysOnTop(true)
			existing.Focus()
			return existing
		}
		delete(openWindows, name)
	}
	openWindowsMu.Unlock()

	metrics := detectMonitorMetrics(pin)
	ctrl := newControllerWithMetrics(deps, pin, metrics)
	opts := windowOptionsWithMetrics(pin, metrics, ctrl.shadowEnabled, ui.View(ctrl.render))
	win := mygo.NewWindow(opts)
	if win == nil {
		return nil
	}

	openWindowsMu.Lock()
	openWindows[name] = win
	openWindowsMu.Unlock()

	win.OnClosed(func() {
		ctrl.teardown(false)
	})
	ctrl.attachWindow(win)
	return win
}

func unregisterWindow(name string, win *mygo.Window) {
	openWindowsMu.Lock()
	if cur, ok := openWindows[name]; ok && (win == nil || cur == win) {
		delete(openWindows, name)
	}
	openWindowsMu.Unlock()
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

func windowOptionsWithMetrics(pin pinnedimage.PinnedImage, metrics monitorMetrics, shadowEnabled bool, content mygo.Content) mygo.WindowOptions {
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
	opts := mygo.WindowOptions{
		Title:         title,
		Content:       content,
		Width:         winDipW,
		Height:        winDipH,
		MinWidth:      minPinPixels,
		MinHeight:     minPinPixels,
		Hidden:        true,
		Frameless:     true,
		Transparent:   true,
		DisableShadow: true,
		AlwaysOnTop:   true,
		SkipTaskbar:   true,
		Panel:         true,
		DisableResize: true,
		CornerRadius:  0,
	}
	if pin.Positioned {
		opts.Position = &mygo.Point{
			X: pin.WindowX - padDIP,
			Y: pin.WindowY - padDIP,
		}
	}
	return opts
}

type controller struct {
	deps   Deps
	pin    pinnedimage.PinnedImage
	winKey string
	bitmap *ui.Bitmap
	closed atomic.Bool

	// Initial physical pixel dimensions & monitor metrics
	basePhysW  int
	basePhysH  int
	viewPhysW  int
	viewPhysH  int
	scrollable bool
	metrics    monitorMetrics
	canOCR     bool
	isTextPin  bool

	mu             sync.Mutex
	win            *mygo.Window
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
	scrollImgW     float64
	scrollImgH     float64
	feedback       string
	showFeedback   bool
	ocrStatus        string
	ocrText          string
	hasOCRText       bool
	ocrLines         []ocrLineLayout
	ocrOverlayActive bool
	ocrHoverLine     int
	ocrSel           ocrSelection
	feedbackSeq      uint64
	feedbackTimer    *time.Timer

	// UI-thread only read-only buffer for OCR textarea.
	ocrTextRender string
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
		deps:           deps,
		pin:            pin,
		winKey:         windowName(pin.ID),
		bitmap:         bmp,
		basePhysW:      basePhysW,
		basePhysH:      basePhysH,
		viewPhysW:      viewPhysW,
		viewPhysH:      viewPhysH,
		scrollable:     scrollable,
		metrics:        metrics,
		canOCR:         canOCR,
		isTextPin:      isTextPin,
		scale:          scale,
		zoom:           1.0,
		opacity:        1.0,
		shadowEnabled:  true,
		alwaysOnTop:    true,
		contentPhysX:   contentX,
		contentPhysY:   contentY,
		contentPhysW:   viewPhysW,
		contentPhysH:   viewPhysH,
		contentTracked: tracked,
		scrollImgW:     scrollDipW,
		scrollImgH:     scrollDipH,
		ocrHoverLine:   -1,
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

func decodePinnedBitmap(pin pinnedimage.PinnedImage) *ui.Bitmap {
	if bmp := mygoui.DecodeDataURLBitmap(pin.DataURL); bmp != nil {
		return bmp
	}
	if path := strings.TrimSpace(pin.ImagePath); path != "" {
		if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
			return mygoui.DecodeImageBytes(raw)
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

func (c *controller) attachWindow(win *mygo.Window) {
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

	// Reveal the placed floating pin without stealing foreground focus from
	// the user's active window or disturbing desktop Z-order.
	if !win.IsDestroyed() {
		win.ShowInactive()
	}

	if c.scrollable {
		c.setFeedback("滚轮浏览长图 · Ctrl+滚轮缩放 · 右键菜单 · 双击关闭")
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
	win := c.win
	c.mu.Unlock()
	mygoui.Invalidate(win)
}

type renderState struct {
	shadowEnabled    bool
	opacity          float64
	scrollImgW       float64
	scrollImgH       float64
	feedback         string
	showFeedback     bool
	ocrDrawerOpen    bool
	ocrStatus        string
	ocrText          string
	hasOCRText       bool
	ocrLines         []ocrLineLayout
	ocrOverlayActive bool
	ocrHoverLine     int
	ocrSel           ocrSelection
	hasOCRSelection  bool
	bitmap           *ui.Bitmap
}

func (c *controller) snapshotRender() renderState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return renderState{
		shadowEnabled:    c.shadowEnabled,
		opacity:          c.opacity,
		scrollImgW:       c.scrollImgW,
		scrollImgH:       c.scrollImgH,
		feedback:         c.feedback,
		showFeedback:     c.showFeedback,
		ocrDrawerOpen:    c.ocrDrawerOpen,
		ocrStatus:        c.ocrStatus,
		ocrText:          c.ocrText,
		hasOCRText:       c.hasOCRText,
		ocrLines:         c.ocrLines,
		ocrOverlayActive: c.ocrOverlayActive,
		ocrHoverLine:     c.ocrHoverLine,
		ocrSel:           c.ocrSel,
		hasOCRSelection:  !c.ocrSel.isEmpty(),
		bitmap:           c.bitmap,
	}
}

func (c *controller) render(ctx *ui.Context) {
	mygoui.Apply(ctx)
	// Keep the root surface fully transparent so the shadow padding never
	// paints an opaque theme-colored border around the pinned image.
	ctx.Root().Background(ui.Transparent)
	tk := mygoui.Tokens(ctx)
	st := c.snapshotRender()

	ctx.OnWindowShortcut(0, ui.KeyEscape, func() {
		if !c.handleEscapeShortcut() {
			c.deferAction(c.closePin)
		}
	})
	if !st.ocrDrawerOpen || st.hasOCRSelection {
		ctx.OnWindowShortcut(ui.Ctrl, ui.KeyC, func() {
			c.handleCopyShortcut()
		})
		if st.ocrOverlayActive && len(st.ocrLines) > 0 {
			ctx.OnWindowShortcut(ui.Ctrl, ui.KeyA, func() {
				c.selectAllOCR()
			})
		}
	}
	ctx.OnWindowShortcut(ui.Ctrl, ui.Key0, func() {
		c.deferAction(c.resetZoom)
	})
	ctx.OnWindowShortcut(ui.Ctrl, ui.KeyEqual, func() {
		c.deferAction(func() { c.zoomByFactor(wheelZoomFactor, nil) })
	})
	ctx.OnWindowShortcut(ui.Ctrl, ui.KeyMinus, func() {
		c.deferAction(func() { c.zoomByFactor(1.0/wheelZoomFactor, nil) })
	})

	root := ui.Column(ctx).Fill()
	if st.shadowEnabled {
		root.Padding(shadowPaddingDIP)
	}

	root.Children(func() {
		// Pure borderless frame: only carries an external drop shadow when shadowEnabled is true.
		// When shadow is disabled, padding is 0 and no shadow/border/fill is applied,
		// leaving literally zero chrome around the pinned image pixels.
		frame := ui.Column(ctx).
			Fill().
			Grow(1).
			MinHeight(0).
			Radius(0).
			Opacity(float32(clampOpacity(st.opacity)))

		if st.shadowEnabled {
			frame.
				Shadow(0, 3, 10, 0, ui.RGBA(0, 0, 0, 72.0/255.0)).
				Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 36.0/255.0))
		}

		frame.Children(func() {
			ui.Column(ctx).Fill().Grow(1).MinHeight(0).Children(func() {
				switch {
				case st.bitmap != nil && c.scrollable:
					ui.ScrollBoth(ctx).Fill().Children(func() {
						ui.Image(ctx, st.bitmap).
							Fit(ui.FillBox).
							Radius(0).
							Width(float32(math.Max(1, st.scrollImgW))).
							Height(float32(math.Max(1, st.scrollImgH)))
					})
				case st.bitmap != nil:
					ui.Image(ctx, st.bitmap).
						Fit(ui.FillBox).
						Radius(0).
						Fill()
					if st.ocrOverlayActive && len(st.ocrLines) > 0 {
						c.renderOCROverlay(ctx, st)
					}
				case c.isTextPin:
					ui.Scroll(ctx).
						Fill().
						Background(ui.RGBA(36, 38, 48, 235.0/255.0)).
						Children(func() {
							ui.Column(ctx).Padding(14).AlignSelf(ui.Stretch).Children(func() {
								ui.Text(ctx, c.pin.Text).
									FontSize(13).
									TextColor(ui.RGB(0xF1, 0xF5, 0xF9))
							})
						})
				default:
					ui.Column(ctx).
						Fill().
						AlignItems(ui.Center).
						Justify(ui.Center).
						Background(ui.RGB(0x1E, 0x29, 0x3B)).
						Children(func() {
							ui.Text(ctx, "图片加载失败").
								FontSize(12).
								TextColor(ui.RGB(0xF8, 0xFA, 0xFC)).
								SingleLine()
						})
				}
			})

			if st.ocrDrawerOpen {
				c.ocrTextRender = st.ocrText
				ui.Column(ctx).
					Gap(6).
					Padding(8, 10).
					Height(ocrDrawerHeight).
					Background(tk.BgContainer).
					Border(1, tk.Border).
					Shrink(0).
					Children(func() {
						ui.Row(ctx).AlignItems(ui.Center).Gap(6).Shrink(0).Children(func() {
							ui.Text(ctx, "OCR 识别结果").FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
							if st.ocrStatus != "" {
								ui.Text(ctx, mygoui.SingleLineText(st.ocrStatus)).FontSize(11).TextColor(tk.TextSecondary).SingleLine()
							}
							ui.Box(ctx).Grow(1)
							copyBtn := action.Button(ctx, "复制全文", action.ButtonProps{
								Variant: action.Primary,
								Size:    theme.Small,
							}).Disabled(!st.hasOCRText)
							if copyBtn.Clicked() {
								c.copyOCRText()
							}
							closeBtn := ui.ButtonBase(ctx).
								Size(24, 24).
								Radius(tk.BorderRadiusSM).
								Cursor(ui.CursorPointer).
								Label("关闭 OCR 面板").
								AlignItems(ui.Center).
								Justify(ui.Center)
							if closeBtn.Hovered() {
								closeBtn.Background(tk.FillSecondary)
							}
							closeBtn.Children(func() {
								ui.Icon(ctx, lucide.X()).Size(14, 14).TextColor(tk.TextSecondary)
							})
							if closeBtn.Clicked() {
								c.deferAction(func() { c.setOCRDrawerOpen(false) })
							}
						})

						ui.TextArea(ctx, &c.ocrTextRender).
							ReadOnly(true).
							Placeholder("识别文本将显示在这里").
							Font("monospace").
							FontSize(12).
							Grow(1).
							MinHeight(0).
							WidthPercent(100)
					})
			}
		})

		// Non-layout-shifting dark pill toast for transient feedback (copy, zoom%, opacity%, OCR).
		if st.showFeedback && strings.TrimSpace(st.feedback) != "" {
			ui.Row(ctx).
				Absolute().
				Right(14).
				Bottom(14).
				Padding(5, 10).
				Radius(6).
				Background(ui.RGBA(15, 23, 42, 218.0/255.0)).
				PassThrough().
				Children(func() {
					ui.Text(ctx, mygoui.SingleLineText(st.feedback)).
						FontSize(11).
						TextColor(ui.RGB(0xF8, 0xFA, 0xFC)).
						SingleLine()
				})
		}
	})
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

type geometryPlan struct {
	host          nativeHost
	win           *mygo.Window
	contentX      int
	contentY      int
	contentW      int
	totalContentH int
	padPhys       int
	scale         float64
	alwaysOnTop   bool
	pinnedSvc     *pinnedimage.Service
	pinID         string
}

func (c *controller) deferAction(fn func()) {
	if fn == nil || c.closed.Load() {
		return
	}
	c.mu.Lock()
	win := c.win
	c.mu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.Update(fn)
		return
	}
	fn()
}

func (c *controller) prepareGeometryLocked(contentX, contentY, contentW, contentH int) geometryPlan {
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

	return geometryPlan{
		host:          c.host,
		win:           c.win,
		contentX:      contentX,
		contentY:      contentY,
		contentW:      c.contentPhysW,
		totalContentH: c.contentPhysH + drawerPhys,
		padPhys:       padPhys,
		scale:         scale,
		alwaysOnTop:   c.alwaysOnTop,
		pinnedSvc:     c.deps.Pinned,
		pinID:         strings.TrimSpace(c.pin.ID),
	}
}

// commitGeometry applies window position/size outside c.mu because Win32
// SetWindowPos synchronously delivers WM_SIZE -> drawNow() -> WM_PAINT ->
// controller.render() on the UI thread, which acquires c.mu via snapshotRender().
func (c *controller) commitGeometry(plan geometryPlan) {
	if plan.host != nil {
		plan.host.PlacePhysical(plan.contentX, plan.contentY, plan.contentW, plan.totalContentH, plan.padPhys, plan.alwaysOnTop)
	} else if plan.win != nil && !plan.win.IsDestroyed() {
		dipW := max(minPinPixels, int(math.Round(float64(plan.contentW+plan.padPhys*2)/plan.scale)))
		dipH := max(minPinPixels, int(math.Round(float64(plan.totalContentH+plan.padPhys*2)/plan.scale)))
		plan.win.SetSize(dipW, dipH)
	}

	if plan.pinnedSvc != nil && plan.pinID != "" {
		dipX := int(math.Round(float64(plan.contentX) / plan.scale))
		dipY := int(math.Round(float64(plan.contentY) / plan.scale))
		plan.pinnedSvc.SetPinnedPosition(plan.pinID, dipX, dipY)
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
	plan := c.prepareGeometryLocked(cx, cy, cw, ch)
	c.mu.Unlock()

	c.commitGeometry(plan)
	c.invalidate()
}

func (c *controller) setOpacity(value float64) {
	clamped := clampOpacity(value)
	c.mu.Lock()
	c.opacity = clamped
	c.mu.Unlock()
	c.setFeedback(fmt.Sprintf("透明度 %d%%", int(math.Round(clamped*100))))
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
	c.setFeedback(fmt.Sprintf("透明度 %d%%", int(math.Round(next*100))))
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
		c.scrollImgW = math.Max(1, float64(c.basePhysW)*target/scale)
		c.scrollImgH = math.Max(1, float64(c.basePhysH)*target/scale)
		c.mu.Unlock()

		c.setFeedback(formatZoomPercent(target))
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
	plan := c.prepareGeometryLocked(newX, newY, newW, newH)
	c.mu.Unlock()

	c.commitGeometry(plan)
	c.setFeedback(formatZoomPercent(finalZoom))
}

func (c *controller) toggleAlwaysOnTop() {
	c.mu.Lock()
	c.alwaysOnTop = !c.alwaysOnTop
	onTop := c.alwaysOnTop
	win := c.win
	host := c.host
	c.mu.Unlock()

	if win != nil && !win.IsDestroyed() {
		win.SetAlwaysOnTop(onTop)
	}
	if host != nil {
		host.SyncAlwaysOnTop(onTop)
	}
	if onTop {
		c.setFeedback("已保持置顶")
	} else {
		c.setFeedback("已取消置顶")
	}
}

func (c *controller) copySource() {
	if text := strings.TrimSpace(c.pin.Text); text != "" {
		if c.copyText(text) {
			c.setFeedback("文本已复制")
		} else {
			c.setFeedback("复制失败")
		}
		return
	}
	if path := strings.TrimSpace(c.pin.ImagePath); path != "" {
		go func() {
			if err := clipboardhistory.WriteImageToSystemClipboard(path); err != nil {
				if c.copyText(path) {
					c.setFeedback("已复制图片路径")
				} else {
					c.setFeedback("复制失败")
				}
				return
			}
			c.setFeedback("图片已复制")
		}()
		return
	}
	c.setFeedback("没有可复制的内容")
}

func (c *controller) runOCR() {
	if !c.canOCR {
		c.setFeedback("当前贴图不支持 OCR")
		return
	}
	c.mu.Lock()
	if c.ocrRunning {
		c.mu.Unlock()
		return
	}
	c.ocrRunning = true
	c.mu.Unlock()
	c.setFeedback("OCR 识别中...")

	go func() {
		defer func() {
			c.mu.Lock()
			c.ocrRunning = false
			c.mu.Unlock()
			c.invalidate()
		}()

		var res ocr.Result
		switch {
		case c.pin.Source == "capture" && c.pin.SourceID != "":
			res = c.deps.OCR.RecognizePinnedCapture(c.pin.SourceID)
		case c.pin.Source == "clipboard" && c.pin.SourceID != "":
			res = c.deps.OCR.RecognizePinnedClipboardImage(c.pin.SourceID)
		default:
			res = c.deps.OCR.RecognizePinnedImagePath(c.pin.ImagePath)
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
			imgW, imgH := res.Width, res.Height
			if imgW <= 0 || imgH <= 0 {
				imgW, imgH = c.basePhysW, c.basePhysH
			}
			layouts := buildOCRLineLayouts(res.Lines, imgW, imgH)
			enableOverlay := !c.scrollable && len(layouts) > 0

			c.mu.Lock()
			c.ocrStatus = status
			if text == "" {
				c.ocrText = ""
				c.hasOCRText = false
				c.ocrLines = nil
				c.ocrOverlayActive = false
				c.ocrHoverLine = -1
				c.ocrSel = ocrSelection{}
				c.mu.Unlock()
				c.setFeedback("未识别到文字")
				return
			}
			c.ocrText = text
			c.hasOCRText = true
			c.ocrLines = layouts
			c.ocrOverlayActive = enableOverlay
			c.ocrHoverLine = -1
			c.ocrSel = ocrSelection{}
			c.mu.Unlock()

			c.copyText(text)
			if enableOverlay {
				c.setFeedback(fmt.Sprintf("已识别 %d 行 · 可划选文字", len(layouts)))
			} else {
				c.deferAction(func() { c.setOCRDrawerOpen(true) })
				c.setFeedback("OCR 完成 · 可在下方划选文字")
			}
		} else {
			errMsg := nonEmpty(res.Error, "OCR 识别失败")
			c.setFeedback("OCR 失败：" + errMsg)
		}
	}()
}

func (c *controller) renderOCROverlay(ctx *ui.Context, st renderState) {
	for i, line := range st.ocrLines {
		box := ui.Box(ctx).
			Absolute().
			LeftPercent(float32(line.Rect.X * 100)).
			TopPercent(float32(line.Rect.Y * 100)).
			WidthPercent(float32(line.Rect.W * 100)).
			HeightPercent(float32(line.Rect.H * 100)).
			Radius(2).
			PassThrough()
		if i == st.ocrHoverLine {
			box.Background(ui.RGBA(59, 130, 246, 0.14)).
				BorderWidth(0, 0, 1.5, 0).
				BorderColor(ui.RGBA(37, 99, 235, 0.72))
		} else {
			box.Background(ui.RGBA(59, 130, 246, 0.04)).
				BorderWidth(0, 0, 1, 0).
				BorderColor(ui.RGBA(59, 130, 246, 0.30))
		}
	}
	for _, hr := range st.ocrSel.highlightRects(st.ocrLines) {
		ui.Box(ctx).
			Absolute().
			LeftPercent(float32(hr.X * 100)).
			TopPercent(float32(hr.Y * 100)).
			WidthPercent(float32(hr.W * 100)).
			HeightPercent(float32(hr.H * 100)).
			Radius(2).
			Background(ui.RGBA(37, 99, 235, 0.36)).
			PassThrough()
	}
}

func (c *controller) imageClientBoxLocked(clientW, clientH int) (left, top, width, height int, ok bool) {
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
	left = padPhys
	top = padPhys
	width = clientW - padPhys*2
	height = clientH - padPhys*2 - drawerPhys
	return left, top, width, height, width > 0 && height > 0
}

func (c *controller) isPointOnOCRLine(cx, cy, clientW, clientH int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 || c.scrollable {
		return false
	}
	left, top, width, height, ok := c.imageClientBoxLocked(clientW, clientH)
	if !ok {
		return false
	}
	if cx < left-4 || cx > left+width+4 || cy < top-4 || cy > top+height+4 {
		return false
	}
	nx := float64(cx-left) / float64(width)
	ny := float64(cy-top) / float64(height)
	_, _, hit := hitTestOCRLine(c.ocrLines, nx, ny, 4.0/float64(width), 4.0/float64(height))
	return hit
}

func (c *controller) clearOCRHover() {
	c.mu.Lock()
	changed := c.ocrHoverLine != -1
	c.ocrHoverLine = -1
	c.mu.Unlock()
	if changed {
		c.invalidate()
	}
}

func (c *controller) isHoveringOCRLine() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ocrOverlayActive && c.ocrHoverLine >= 0 && c.ocrHoverLine < len(c.ocrLines)
}

func (c *controller) ocrHoverAt(cx, cy, clientW, clientH int) bool {
	c.mu.Lock()
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 || c.scrollable {
		changed := c.ocrHoverLine != -1
		c.ocrHoverLine = -1
		c.mu.Unlock()
		if changed {
			c.invalidate()
		}
		return false
	}
	left, top, width, height, ok := c.imageClientBoxLocked(clientW, clientH)
	nextHover := -1
	if ok && cx >= left-4 && cx <= left+width+4 && cy >= top-4 && cy <= top+height+4 {
		nx := float64(cx-left) / float64(width)
		ny := float64(cy-top) / float64(height)
		if lineIdx, _, hit := hitTestOCRLine(c.ocrLines, nx, ny, 4.0/float64(width), 4.0/float64(height)); hit {
			nextHover = lineIdx
		}
	}
	changed := nextHover != c.ocrHoverLine
	c.ocrHoverLine = nextHover
	c.mu.Unlock()

	if changed {
		c.invalidate()
	}
	return nextHover >= 0
}

func (c *controller) beginOCRSelect(cx, cy, clientW, clientH int) bool {
	c.mu.Lock()
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 || c.scrollable {
		c.mu.Unlock()
		return false
	}
	left, top, width, height, ok := c.imageClientBoxLocked(clientW, clientH)
	if !ok || cx < left-4 || cx > left+width+4 || cy < top-4 || cy > top+height+4 {
		c.mu.Unlock()
		return false
	}
	nx := float64(cx-left) / float64(width)
	ny := float64(cy-top) / float64(height)
	lineIdx, charIdx, hit := hitTestOCRLine(c.ocrLines, nx, ny, 4.0/float64(width), 4.0/float64(height))
	if !hit {
		c.mu.Unlock()
		return false
	}
	c.ocrHoverLine = lineIdx
	c.ocrSel = ocrSelection{
		Active:     true,
		AnchorLine: lineIdx,
		AnchorChar: charIdx,
		FocusLine:  lineIdx,
		FocusChar:  charIdx,
	}
	c.mu.Unlock()
	c.invalidate()
	return true
}

func (c *controller) updateOCRSelect(cx, cy, clientW, clientH int) bool {
	c.mu.Lock()
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 || !c.ocrSel.Active {
		c.mu.Unlock()
		return false
	}
	left, top, width, height, ok := c.imageClientBoxLocked(clientW, clientH)
	if !ok {
		c.mu.Unlock()
		return false
	}
	nx := float64(cx-left) / float64(width)
	ny := float64(cy-top) / float64(height)
	lineIdx, charIdx := nearestOCRCaret(c.ocrLines, nx, ny)
	if lineIdx < 0 {
		c.mu.Unlock()
		return false
	}
	changed := c.ocrSel.FocusLine != lineIdx || c.ocrSel.FocusChar != charIdx
	c.ocrSel.FocusLine = lineIdx
	c.ocrSel.FocusChar = charIdx
	c.ocrHoverLine = lineIdx
	c.mu.Unlock()

	if changed {
		c.invalidate()
	}
	return changed
}

func (c *controller) selectOCRLineAt(cx, cy, clientW, clientH int) bool {
	c.mu.Lock()
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 || c.scrollable {
		c.mu.Unlock()
		return false
	}
	left, top, width, height, ok := c.imageClientBoxLocked(clientW, clientH)
	if !ok {
		c.mu.Unlock()
		return false
	}
	nx := float64(cx-left) / float64(width)
	ny := float64(cy-top) / float64(height)
	lineIdx, _, hit := hitTestOCRLine(c.ocrLines, nx, ny, 4.0/float64(width), 4.0/float64(height))
	if !hit {
		c.mu.Unlock()
		return false
	}
	c.ocrHoverLine = lineIdx
	c.ocrSel = ocrSelection{
		Active:     true,
		AnchorLine: lineIdx,
		AnchorChar: 0,
		FocusLine:  lineIdx,
		FocusChar:  len(c.ocrLines[lineIdx].Runes),
	}
	c.mu.Unlock()
	c.invalidate()
	return true
}

func (c *controller) selectAllOCR() bool {
	c.mu.Lock()
	if len(c.ocrLines) == 0 || c.scrollable {
		c.mu.Unlock()
		return false
	}
	c.ocrOverlayActive = true
	last := len(c.ocrLines) - 1
	c.ocrSel = ocrSelection{
		Active:     true,
		AnchorLine: 0,
		AnchorChar: 0,
		FocusLine:  last,
		FocusChar:  len(c.ocrLines[last].Runes),
	}
	c.mu.Unlock()
	c.invalidate()
	return true
}

func (c *controller) clearOCRSelection() bool {
	c.mu.Lock()
	had := !c.ocrSel.isEmpty() || c.ocrSel.Active
	c.ocrSel = ocrSelection{}
	c.mu.Unlock()
	if had {
		c.invalidate()
	}
	return had
}

func (c *controller) hasOCRSelection() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ocrOverlayActive && !c.ocrSel.isEmpty() && len(c.ocrLines) > 0
}

func (c *controller) selectedOCRText() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 {
		return ""
	}
	return c.ocrSel.selectedText(c.ocrLines)
}

func (c *controller) copySelectedOCRText() bool {
	selected := c.selectedOCRText()
	if selected == "" {
		return false
	}
	if c.copyText(selected) {
		c.setFeedback("已复制选中文字")
	} else {
		c.setFeedback("复制失败")
	}
	return true
}

func (c *controller) toggleOCROverlay() {
	c.mu.Lock()
	if len(c.ocrLines) == 0 || c.scrollable {
		c.mu.Unlock()
		return
	}
	c.ocrOverlayActive = !c.ocrOverlayActive
	active := c.ocrOverlayActive
	if !active {
		c.ocrHoverLine = -1
		c.ocrSel = ocrSelection{}
	}
	c.mu.Unlock()
	if active {
		c.setFeedback("已开启图上划选文字")
	} else {
		c.setFeedback("已关闭图上划选文字")
	}
}

func (c *controller) isOCRDrawerOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ocrDrawerOpen
}

func (c *controller) handleCopyShortcut() {
	if c.copySelectedOCRText() {
		return
	}
	c.mu.Lock()
	copyFullOCR := c.ocrOverlayActive && c.hasOCRText
	c.mu.Unlock()
	if copyFullOCR {
		c.copyOCRText()
		return
	}
	c.copySource()
}

func (c *controller) handleEscapeShortcut() bool {
	c.mu.Lock()
	hadSel := c.ocrOverlayActive && !c.ocrSel.isEmpty()
	if hadSel {
		c.ocrSel = ocrSelection{}
	}
	c.mu.Unlock()
	if hadSel {
		c.invalidate()
		return true
	}
	return false
}

func (c *controller) setOCRDrawerOpen(open bool) {
	c.mu.Lock()
	if c.ocrDrawerOpen == open {
		c.mu.Unlock()
		return
	}
	cx, cy, cw, ch := c.currentContentRectLocked()
	c.ocrDrawerOpen = open
	plan := c.prepareGeometryLocked(cx, cy, cw, ch)
	c.mu.Unlock()

	c.commitGeometry(plan)
	c.invalidate()
}

func (c *controller) copyOCRText() {
	c.mu.Lock()
	text := strings.TrimSpace(c.ocrText)
	has := c.hasOCRText
	c.mu.Unlock()
	if text == "" || !has {
		c.setFeedback("没有可复制的 OCR 文本")
		return
	}
	if c.copyText(text) {
		c.setFeedback("OCR 文本已复制")
	} else {
		c.setFeedback("复制失败")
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
	CopyLabel        string
	CanOCR           bool
	OCRRunning       bool
	HasOCRText       bool
	HasOCRLines      bool
	OCROverlayActive bool
	HasOCRSelection  bool
	OCRDrawerOpen    bool
	Zoom             float64
	Scrollable       bool
	Opacity          float64
	ShadowEnabled    bool
	AlwaysOnTop      bool
}

func (c *controller) menuState() menuSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return menuSnapshot{
		CopyLabel:        copyActionLabel(c.pin),
		CanOCR:           c.canOCR,
		OCRRunning:       c.ocrRunning,
		HasOCRText:       c.hasOCRText,
		HasOCRLines:      len(c.ocrLines) > 0 && !c.scrollable,
		OCROverlayActive: c.ocrOverlayActive,
		HasOCRSelection:  c.ocrOverlayActive && !c.ocrSel.isEmpty() && len(c.ocrLines) > 0,
		OCRDrawerOpen:    c.ocrDrawerOpen,
		Zoom:             c.zoom,
		Scrollable:       c.scrollable,
		Opacity:          c.opacity,
		ShadowEnabled:    c.shadowEnabled,
		AlwaysOnTop:      c.alwaysOnTop,
	}
}

func (c *controller) closePin() {
	c.teardown(true)
}

func (c *controller) teardown(closeWin bool) {
	// Use lock-free CompareAndSwap instead of sync.Once because win.Close()
	// synchronously fires win.OnClosed -> teardown(false) on the Win32 UI thread;
	// sync.Once.Do would self-deadlock on its internal mutex.
	if !c.closed.CompareAndSwap(false, true) {
		return
	}
	c.mu.Lock()
	if c.feedbackTimer != nil {
		c.feedbackTimer.Stop()
		c.feedbackTimer = nil
	}
	host := c.host
	c.host = nil
	win := c.win
	c.win = nil
	c.bitmap = nil
	c.mu.Unlock()

	unregisterWindow(c.winKey, win)
	if host != nil {
		host.Detach()
	}
	if c.deps.Pinned != nil && strings.TrimSpace(c.pin.ID) != "" {
		c.deps.Pinned.ClosePinned(c.pin.ID)
	}
	if closeWin && win != nil && !win.IsDestroyed() {
		win.Close()
	}
}

func (c *controller) copyText(text string) bool {
	if c.deps.CopyText != nil {
		return c.deps.CopyText(text)
	}
	return clipboardhistory.WriteTextToSystemClipboard(text) == nil
}

func (c *controller) setFeedback(message string) {
	if c.closed.Load() {
		return
	}
	c.mu.Lock()
	c.feedbackSeq++
	seq := c.feedbackSeq
	if c.feedbackTimer != nil {
		c.feedbackTimer.Stop()
	}
	c.feedback = message
	c.showFeedback = strings.TrimSpace(message) != ""
	c.feedbackTimer = time.AfterFunc(feedbackDuration, func() {
		c.mu.Lock()
		stillSame := c.feedbackSeq == seq
		if stillSame && !c.closed.Load() {
			c.showFeedback = false
		}
		c.mu.Unlock()
		if stillSame && !c.closed.Load() {
			c.invalidate()
		}
	})
	c.mu.Unlock()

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

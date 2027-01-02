package pinned

import (
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fancun/internal/clipboardhistory"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	// shadowPaddingDIP is chosen so multiplying by standard DPI scales
	// (100%, 125%, 150%, 175%, 200%, 225%, 250%) yields an exact integer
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

	unlockBadgeWidthDIP  = 112
	unlockBadgeHeightDIP = 24
	unlockBadgeInsetDIP  = 6
)

var (
	openWindowsMu sync.Mutex
	openWindows   = make(map[string]*mygo.Window)

	writePNGToClipboard   = clipboardhistory.WritePNGToSystemClipboard
	writeImageToClipboard = clipboardhistory.WriteImageToSystemClipboard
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

// CloseWindowByID closes an open pin window by its pinnedimage ID (if open).
func CloseWindowByID(pinID string) {
	name := windowName(pinID)
	openWindowsMu.Lock()
	win := openWindows[name]
	openWindowsMu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.Close()
	}
}

// CloseAllWindows closes all currently open floating pin windows.
func CloseAllWindows() {
	openWindowsMu.Lock()
	wins := make([]*mygo.Window, 0, len(openWindows))
	for _, w := range openWindows {
		if w != nil && !w.IsDestroyed() {
			wins = append(wins, w)
		}
	}
	openWindowsMu.Unlock()
	for _, w := range wins {
		w.Close()
	}
}

// OpenWindow creates (or focuses) a frameless always-on-top MyGo floating pin window.
func OpenWindow(deps Deps, pin pinnedimage.PinnedImage) *mygo.Window {
	if deps.Pinned != nil {
		deps.Pinned.SetWindowCloser(CloseWindowByID)
	}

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
	opts := windowOptionsWithMetrics(pin, metrics, ctrl.shadowEnabled, ui.View(ctrl.buildView))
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
	win.OnMove(func() {
		ctrl.onWindowMoved()
	})
	win.OnResize(func() {
		ctrl.syncClickThroughInputRegion()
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

func detectMonitorMetricsFromDisplays(pin pinnedimage.PinnedImage) (monitorMetrics, bool) {
	if !mygo.App.IsReady() {
		return monitorMetrics{}, false
	}
	displays := mygo.Screen.Displays()
	if len(displays) == 0 {
		return monitorMetrics{}, false
	}
	chosen := displays[0]
	for _, d := range displays {
		if d.Primary {
			chosen = d
			break
		}
	}
	if pin.Positioned {
		for _, d := range displays {
			if pin.WindowX >= d.Bounds.X && pin.WindowX < d.Bounds.X+d.Bounds.Width &&
				pin.WindowY >= d.Bounds.Y && pin.WindowY < d.Bounds.Y+d.Bounds.Height {
				chosen = d
				break
			}
		}
	}
	scale := chosen.ScaleFactor
	if scale <= 0 {
		scale = 1.0
	}
	work := chosen.WorkArea
	if work.Width <= 0 || work.Height <= 0 {
		work = chosen.Bounds
	}
	return monitorMetrics{
		Scale: scale,
		Monitor: physRect{
			X:      int(math.Round(float64(chosen.Bounds.X) * scale)),
			Y:      int(math.Round(float64(chosen.Bounds.Y) * scale)),
			Width:  int(math.Round(float64(chosen.Bounds.Width) * scale)),
			Height: int(math.Round(float64(chosen.Bounds.Height) * scale)),
		},
		Work: physRect{
			X:      int(math.Round(float64(work.X) * scale)),
			Y:      int(math.Round(float64(work.Y) * scale)),
			Width:  int(math.Round(float64(work.Width) * scale)),
			Height: int(math.Round(float64(work.Height) * scale)),
		},
	}, true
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
	deps          Deps
	pin           pinnedimage.PinnedImage
	winKey        string
	bitmap        *ui.Bitmap
	rawImageBytes []byte // retained ONLY for memory-backed pins (e.g. QR) with no disk ImagePath
	closed        atomic.Bool

	// Initial physical pixel dimensions & monitor metrics
	basePhysW  int
	basePhysH  int
	viewPhysW  int
	viewPhysH  int
	scrollable bool
	metrics    monitorMetrics
	canOCR     bool
	isTextPin  bool

	mu               sync.Mutex
	sigMu            sync.Mutex
	uiCtx            *ui.Context
	win              *mygo.Window
	host             nativeHost
	scale            float64
	zoom             float64
	opacity          float64
	shadowEnabled    bool
	alwaysOnTop      bool
	clickThrough     bool
	ocrRunning       bool
	ocrDrawerOpen    bool
	contentPhysX     int
	contentPhysY     int
	contentPhysW     int
	contentPhysH     int
	contentTracked   bool
	scrollImgW       float64
	scrollImgH       float64
	feedback         string
	showFeedback     bool
	ocrStatus        string
	ocrText          string
	hasOCRText       bool
	ocrLines         []ocrLineLayout
	ocrOverlayActive bool
	ocrHoverLine     int
	ocrSel           ocrSelection
	ocrDragging      bool
	feedbackSeq      uint64
	feedbackTimer    *time.Timer

	// Retained reactive signals
	shadowEnabledSig    *ui.Signal[bool]
	opacitySig          *ui.Signal[float32]
	clickThroughSig     *ui.Signal[bool]
	scrollImgWSig       *ui.Signal[float32]
	scrollImgHSig       *ui.Signal[float32]
	feedbackSig         *ui.Signal[string]
	showFeedbackSig     *ui.Signal[bool]
	ocrDrawerOpenSig    *ui.Signal[bool]
	ocrStatusSig        *ui.Signal[string]
	ocrTextSig          *ui.Signal[string]
	hasOCRTextSig       *ui.Signal[bool]
	ocrLinesSig         *ui.Signal[[]ocrLineLayout]
	ocrOverlayActiveSig *ui.Signal[bool]
	ocrHoverLineSig     *ui.Signal[int]
	ocrHighlightSig     *ui.Signal[[]normRect]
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
	bmp, memBytes := decodePinnedBitmapAndMemoryBytes(pin)
	// Never retain multi-MB base64 DataURL strings in memory after decoding.
	pin.DataURL = ""
	canOCR := canRunOCR(deps.OCR, pin)
	isTextPin := bmp == nil && strings.TrimSpace(pin.Text) != ""

	contentX, contentY, tracked := resolveInitialContentOrigin(pin, viewPhysW, viewPhysH, scale, metrics.Work)
	scrollDipW := math.Max(1, float64(basePhysW)/scale)
	scrollDipH := math.Max(1, float64(basePhysH)/scale)

	return &controller{
		deps:                deps,
		pin:                 pin,
		winKey:              windowName(pin.ID),
		bitmap:              bmp,
		rawImageBytes:       memBytes,
		basePhysW:           basePhysW,
		basePhysH:           basePhysH,
		viewPhysW:           viewPhysW,
		viewPhysH:           viewPhysH,
		scrollable:          scrollable,
		metrics:             metrics,
		canOCR:              canOCR,
		isTextPin:           isTextPin,
		scale:               scale,
		zoom:                1.0,
		opacity:             1.0,
		shadowEnabled:       true,
		alwaysOnTop:         true,
		contentPhysX:        contentX,
		contentPhysY:        contentY,
		contentPhysW:        viewPhysW,
		contentPhysH:        viewPhysH,
		contentTracked:      tracked,
		scrollImgW:          scrollDipW,
		scrollImgH:          scrollDipH,
		ocrHoverLine:        -1,
		shadowEnabledSig:    ui.NewSignal(true),
		opacitySig:          ui.NewSignal(float32(1.0)),
		clickThroughSig:     ui.NewSignal(false),
		scrollImgWSig:       ui.NewSignal(float32(scrollDipW)),
		scrollImgHSig:       ui.NewSignal(float32(scrollDipH)),
		feedbackSig:         ui.NewSignal(""),
		showFeedbackSig:     ui.NewSignal(false),
		ocrDrawerOpenSig:    ui.NewSignal(false),
		ocrStatusSig:        ui.NewSignal(""),
		ocrTextSig:          ui.NewSignal(""),
		hasOCRTextSig:       ui.NewSignal(false),
		ocrLinesSig:         ui.NewSignalFunc([]ocrLineLayout(nil), nil),
		ocrOverlayActiveSig: ui.NewSignal(false),
		ocrHoverLineSig:     ui.NewSignal(-1),
		ocrHighlightSig:     ui.NewSignalFunc([]normRect(nil), nil),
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

func decodePinnedBitmapAndMemoryBytes(pin pinnedimage.PinnedImage) (*ui.Bitmap, []byte) {
	if path := strings.TrimSpace(pin.ImagePath); path != "" {
		if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
			if bmp := mygoui.DecodeImageBytes(raw); bmp != nil {
				return bmp, nil
			}
		}
	}
	if raw := decodeDataURLPNGBytes(pin.DataURL); len(raw) > 0 {
		if bmp := mygoui.DecodeImageBytes(raw); bmp != nil {
			// Retain raw bytes only when no disk file backs this pin (e.g., QR pins).
			if strings.TrimSpace(pin.ImagePath) == "" {
				return bmp, raw
			}
			return bmp, nil
		}
	}
	return nil, nil
}

func decodeDataURLPNGBytes(dataURL string) []byte {
	trimmed := strings.TrimSpace(dataURL)
	if !strings.HasPrefix(trimmed, "data:image/") {
		return nil
	}
	comma := strings.IndexByte(trimmed, ',')
	if comma <= 0 || comma >= len(trimmed)-1 {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed[comma+1:])
	if err != nil || len(raw) == 0 {
		return nil
	}
	return raw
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
		if sc := host.CurrentScale(); sc > 0 {
			c.scale = sc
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
		c.setFeedback("滚轮浏览长图 · Ctrl/Cmd+滚轮缩放 · 右键菜单 · 双击关闭")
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

func (c *controller) onWindowMoved() {
	c.mu.Lock()
	host := c.host
	win := c.win
	scale := c.scale
	if scale <= 0 {
		scale = 1.0
	}
	c.mu.Unlock()

	if host != nil {
		if rect, ok := host.CurrentWindowRect(); ok {
			c.syncMovedPosition(rect)
			return
		}
	}
	if win != nil && !win.IsDestroyed() {
		x, y := win.Position()
		w, h := win.Size()
		c.syncMovedPosition(physRect{
			X:      int(math.Round(float64(x) * scale)),
			Y:      int(math.Round(float64(y) * scale)),
			Width:  int(math.Round(float64(w) * scale)),
			Height: int(math.Round(float64(h) * scale)),
		})
	}
}

// buildView mounts the retained cross-platform mygo 1.0 floating pin view (runs once).
func (c *controller) buildView() {
	mygoui.ApplyPreset(mygoui.PresetDefault)
	ctx := ui.Current()
	// Keep the root surface fully transparent so shadow padding never paints an opaque border.
	ctx.Root().Style(s.Background(s.Transparent))

	c.sigMu.Lock()
	c.uiCtx = ctx
	c.sigMu.Unlock()
	ui.OnCleanup(func() {
		c.sigMu.Lock()
		if c.uiCtx == ctx {
			c.uiCtx = nil
		}
		c.sigMu.Unlock()
	})

	// Follow live display DPI scale changes cross-platform via Context.Scale().
	ui.Watch(func() float32 { return ctx.Scale().Get() }, func(sc, _ float32) {
		if sc <= 0 {
			return
		}
		c.mu.Lock()
		// Keep explicit host scale on Windows if host reports a more specific scale;
		// otherwise sync from MyGo's reactive Scale reader.
		if c.host == nil {
			c.scale = float64(sc)
			if c.scrollable {
				w := math.Max(1, float64(c.basePhysW)*c.zoom/c.scale)
				h := math.Max(1, float64(c.basePhysH)*c.zoom/c.scale)
				c.scrollImgW = w
				c.scrollImgH = h
				c.mu.Unlock()
				c.scrollImgWSig.Set(float32(w))
				c.scrollImgHSig.Set(float32(h))
				return
			}
		}
		c.mu.Unlock()
	})

	// Cross-platform keyboard shortcuts via ui.Shortcut + ui.Cmd.
	ui.Shortcut(0, ui.KeyEscape, func() {
		if c.menuState().ClickThrough {
			c.setClickThrough(false)
			return
		}
		if !c.handleEscapeShortcut() {
			c.deferAction(c.closePin)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyC, func() {
		ms := c.menuState()
		if !ms.OCRDrawerOpen || ms.HasOCRSelection {
			c.handleCopyShortcut()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyA, func() {
		ms := c.menuState()
		if (!ms.OCRDrawerOpen || ms.HasOCRSelection) && ms.OCROverlayActive && ms.HasOCRLines {
			c.selectAllOCR()
		}
	})
	ui.Shortcut(ui.Cmd, ui.Key0, func() {
		c.deferAction(c.resetZoom)
	})
	ui.Shortcut(ui.Cmd, ui.KeyEqual, func() {
		c.deferAction(func() { c.zoomByFactor(wheelZoomFactor, nil) })
	})
	ui.Shortcut(ui.Cmd, ui.KeyMinus, func() {
		c.deferAction(func() { c.zoomByFactor(1.0/wheelZoomFactor, nil) })
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyX, func() {
		c.toggleClickThrough()
	})

	ui.ZStack().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Transparent),
	).Children(func() {
		// Main pin frame (outer shadow padding dynamically toggles 12 <-> 0 DIPs).
		ui.Column().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Dynamic(func() s.Attr {
				if c.shadowEnabledSig.Get() {
					return s.Padding(shadowPaddingDIP)
				}
				return s.Padding(0)
			}),
		).Children(func() {
			// Pure borderless frame: only carries an external drop shadow when shadowEnabled is true.
			// Opacity is applied ONLY to the image container via ui.LiveOpacity so the OCR drawer
			// stays at 100% readability opacity!
			ui.Column().Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
				s.Radius(0),
				s.Dynamic(func() s.Attr {
					if c.shadowEnabledSig.Get() {
						return s.Shadow(
							s.BoxShadow{Y: 3, Blur: 10, Color: s.RGBA(0, 0, 0, 72.0/255.0)},
							s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(0, 0, 0, 36.0/255.0)},
						)
					}
					return s.Attr{}
				}),
			).Children(func() {
				// Image / text viewport container with independent LiveOpacity.
				imgContainer := ui.Column().Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(0),
					ui.LiveOpacity(c.opacitySig),
				).
					DragWindow().
					OnWindowDoubleClick(func() {
						c.deferAction(c.closePin)
					}).
					ContextMenu(c.buildContextMenu).
					OnScroll(c.handleScrollEvent).
					OnPinch(c.handlePinchEvent)

				imgContainer.Children(func() {
					switch {
					case c.bitmap != nil && c.scrollable:
						// Scrollable long pin: image + OCR overlay live inside the same ZStack
						// so on-image OCR selection works seamlessly even while scrolled or zoomed!
						ui.Box().Style(
							s.Width(s.Fill),
							s.Height(s.Fill),
							s.Overflow(s.ScrollBoth),
						).Children(func() {
							var imgBox ui.Element
							imgBox = ui.ZStack().Style(
								s.Dynamic(func() s.Attr {
									return s.Of(
										s.Width(max(float32(1), c.scrollImgWSig.Get())),
										s.Height(max(float32(1), c.scrollImgHSig.Get())),
									)
								}),
							)
							imgBox.Children(func() {
								ui.Image(c.bitmap).
									Fit(ui.FillBox).
									Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(0))
								c.buildOCROverlay(&imgBox)
							})
						})

					case c.bitmap != nil:
						var imgBox ui.Element
						imgBox = ui.ZStack().Style(s.Width(s.Fill), s.Height(s.Fill))
						imgBox.Children(func() {
							ui.Image(c.bitmap).
								Fit(ui.FillBox).
								Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(0))
							c.buildOCROverlay(&imgBox)
						})

					case c.isTextPin:
						ui.ScrollView().Style(
							s.Width(s.Fill),
							s.Height(s.Fill),
							s.Background(s.RGBA(36, 38, 48, 235.0/255.0)),
						).Children(func() {
							ui.Column().Style(s.Padding(14), s.AlignSelf(s.Stretch)).Children(func() {
								ui.Text(c.pin.Text).Style(
									s.FontSize(13),
									s.TextColor(s.RGB(0xF1, 0xF5, 0xF9)),
								)
							})
						})

					default:
						ui.Column().Style(
							s.Width(s.Fill),
							s.Height(s.Fill),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Background(s.RGB(0x1E, 0x29, 0x3B)),
						).Children(func() {
							ui.Text("图片加载失败").Style(
								s.FontSize(12),
								s.TextColor(s.RGB(0xF8, 0xFA, 0xFC)),
								s.NoWrap(true),
							)
						})
					}
				})

				// OCR text drawer (always 100% opacity, completely independent of image opacity!)
				ui.Show(c.ocrDrawerOpenSig, func() {
					ui.Column().Style(
						s.Gap(6),
						s.Padding(8, 10),
						s.Height(ocrDrawerHeight),
						s.Background(s.Palette.Surface),
						s.BorderWidth(1),
						s.BorderColor(s.Palette.Border),
						s.NoShrink(true),
					).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
							ui.Text("OCR 识别结果").Style(
								s.FontSize(12),
								s.FontWeight(s.Semibold),
								s.TextColor(s.Palette.Text),
								s.NoWrap(true),
							)
							ui.Text(c.ocrStatusSig).Style(
								s.FontSize(11),
								s.TextColor(s.Palette.TextMuted),
								s.NoWrap(true),
								s.Ellipsis("…"),
							)
							ui.Spacer()
							ui.Dynamic(func() {
								hasText := c.hasOCRTextSig.Get()
								mygoui.Button("复制全文", mygoui.ButtonProps{
									Variant:  mygoui.BtnPrimary,
									Size:     mygoui.SizeSmall,
									Disabled: !hasText,
									OnClick:  c.copyOCRText,
								})
							})
							mygoui.ActionIcon(lucide.X(), mygoui.ActionIconProps{
								Size:  mygoui.SizeSmall,
								Title: "关闭 OCR 面板",
								OnClick: func() {
									c.deferAction(func() { c.setOCRDrawerOpen(false) })
								},
							})
						})

						ui.TextArea(c.ocrTextSig).
							ReadOnly(true).
							Placeholder("识别文本将显示在这里").
							Style(
								s.Font(mygoui.MonoFont),
								s.FontSize(12),
								s.Grow(1),
								s.MinHeight(0),
								s.Width(s.Fill),
							)
					})
				})
			})
		})

		// Click-through unlock badge: stays clickable via win.SetInputRegion while all
		// other pixels pass mouse events straight through to underlying windows!
		ui.Show(c.clickThroughSig, func() {
			ui.Column().
				PassThrough(true).
				Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Align(s.End),
					s.Justify(s.Start),
					s.Dynamic(func() s.Attr {
						pad := float32(unlockBadgeInsetDIP)
						if c.shadowEnabledSig.Get() {
							pad += shadowPaddingDIP
						}
						return s.Padding(pad)
					}),
				).
				Children(func() {
					ui.ButtonBase().
						OnClick(func() {
							c.setClickThrough(false)
						}).
						Label("取消穿透").
						Tooltip("点击退出鼠标穿透模式 (Cmd/Ctrl+Shift+X)").
						Style(
							s.Width(unlockBadgeWidthDIP),
							s.Height(unlockBadgeHeightDIP),
							s.Padding(0, 8),
							s.Gap(5),
							s.Radius(12),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Background(s.RGBA(15, 23, 42, 0.88)),
							s.BorderWidth(1),
							s.BorderColor(s.RGBA(129, 140, 248, 0.75)),
							s.TextColor(s.RGB(0xF8, 0xFA, 0xFC)),
							s.Cursor(s.CursorPointer),
							s.Hover(s.Background(s.RGB(0x4F, 0x46, 0xE5))),
						).
						Children(func() {
							ui.Icon(lucide.EyeOff()).Style(s.Width(12), s.Height(12), s.NoShrink(true))
							ui.Text("取消穿透").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.NoWrap(true))
						})
				})
		})

		// Non-layout-shifting floating feedback pill (copy, zoom%, opacity%, OCR, click-through).
		ui.Show(c.showFeedbackSig, func() {
			ui.Column().
				PassThrough(true).
				Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Align(s.End),
					s.Justify(s.End),
					s.Padding(14),
				).
				Children(func() {
					ui.Row().
						PassThrough(true).
						Style(
							s.Padding(5, 10),
							s.Radius(6),
							s.Background(s.RGBA(15, 23, 42, 218.0/255.0)),
						).
						Children(func() {
							ui.Text(c.feedbackSig).Style(
								s.FontSize(11),
								s.TextColor(s.RGB(0xF8, 0xFA, 0xFC)),
								s.NoWrap(true),
							)
						})
				})
		})
	})
}

func (c *controller) buildOCROverlay(imgBox *ui.Element) {
	ui.Show(c.ocrOverlayActiveSig, func() {
		// PassThrough container so empty space still reaches DragWindow(),
		// while individual OCR line hit-boxes capture pointer drag/double-click/triple-click!
		ui.ZStack().
			PassThrough(true).
			Style(s.Width(s.Fill), s.Height(s.Fill)).
			Children(func() {
				// Interactive OCR line boxes
				ui.Dynamic(func() {
					lines := c.ocrLinesSig.Get()
					for i, line := range lines {
						idx := i
						ln := line
						ui.Box().
							Style(
								s.Position(s.Absolute),
								s.Left(s.Percent(float32(ln.Rect.X*100))),
								s.Top(s.Percent(float32(ln.Rect.Y*100))),
								s.Width(s.Percent(float32(ln.Rect.W*100))),
								s.Height(s.Percent(float32(ln.Rect.H*100))),
								s.Radius(2),
								s.Cursor(s.CursorText),
								s.Dynamic(func() s.Attr {
									if c.ocrHoverLineSig.Get() == idx {
										return s.Of(
											s.Background(s.RGBA(59, 130, 246, 0.14)),
											s.BorderWidth(0, 0, 1.5, 0),
											s.BorderColor(s.RGBA(37, 99, 235, 0.72)),
										)
									}
									return s.Of(
										s.Background(s.RGBA(59, 130, 246, 0.04)),
										s.BorderWidth(0, 0, 1, 0),
										s.BorderColor(s.RGBA(59, 130, 246, 0.30)),
									)
								}),
							).
							OnHover(func(over bool) {
								if over {
									c.setOCRHoverLine(idx)
								} else {
									c.clearOCRHoverIf(idx)
								}
							}).
							OnPointer(func(ev ui.PointerEvent) {
								c.handleOCRLinePointer(imgBox, idx, ev)
							})
					}
				})

				// Selection highlight rectangles (pass-through so dragging stays smooth)
				ui.Dynamic(func() {
					rects := c.ocrHighlightSig.Get()
					for _, hr := range rects {
						ui.Box().
							PassThrough(true).
							Style(
								s.Position(s.Absolute),
								s.Left(s.Percent(float32(hr.X*100))),
								s.Top(s.Percent(float32(hr.Y*100))),
								s.Width(s.Percent(float32(hr.W*100))),
								s.Height(s.Percent(float32(hr.H*100))),
								s.Radius(2),
								s.Background(s.RGBA(37, 99, 235, 0.36)),
							)
					}
				})
			})
	})
}

func (c *controller) handleOCRLinePointer(imgBox *ui.Element, lineIdx int, ev ui.PointerEvent) {
	if ev.Button != 0 && ev.Kind == ui.PointerPress {
		return
	}
	b := imgBox.Bounds()
	if b.W <= 0 || b.H <= 0 {
		return
	}
	nx := clampFloat(float64(ev.Window.X-b.X)/float64(b.W), 0, 1)
	ny := clampFloat(float64(ev.Window.Y-b.Y)/float64(b.H), 0, 1)

	switch ev.Kind {
	case ui.PointerPress:
		switch {
		case ev.Clicks >= 3:
			c.mu.Lock()
			c.ocrDragging = false
			c.mu.Unlock()
			c.selectAllOCR()
		case ev.Clicks == 2:
			c.mu.Lock()
			c.ocrDragging = false
			c.mu.Unlock()
			c.selectOCRLineIndex(lineIdx)
		default:
			c.beginOCRSelectNorm(nx, ny, lineIdx)
		}
	case ui.PointerMove:
		c.mu.Lock()
		dragging := c.ocrDragging
		c.mu.Unlock()
		if dragging {
			c.updateOCRSelectNorm(nx, ny)
		}
	case ui.PointerRelease, ui.PointerCancel:
		c.mu.Lock()
		c.ocrDragging = false
		c.mu.Unlock()
	}
}

func (c *controller) handleScrollEvent(ev ui.ScrollEvent) bool {
	cmdOrCtrl := (ev.Mods&(ui.Ctrl|ui.Cmd)) != 0
	if c.scrollable && !cmdOrCtrl {
		// Let ScrollBoth handle natural scrolling for long pins.
		return false
	}
	dy := ev.DY
	if math.Abs(float64(dy)) < 1e-4 {
		return false
	}
	if !c.scrollable && cmdOrCtrl {
		if dy > 0 {
			c.adjustOpacity(opacityStep)
		} else {
			c.adjustOpacity(-opacityStep)
		}
		return true
	}

	var factor float64
	if ev.Precise {
		factor = math.Exp(float64(dy) * 0.0025)
	} else if dy > 0 {
		factor = wheelZoomFactor
	} else {
		factor = 1.0 / wheelZoomFactor
	}
	anchor := c.anchorFromLocalDIP(ev.X, ev.Y)
	c.zoomByFactor(factor, anchor)
	return true
}

func (c *controller) handlePinchEvent(ev ui.Pinch) {
	if ev.Scale <= 0 || math.Abs(float64(ev.Scale-1)) < 1e-4 {
		return
	}
	anchor := c.anchorFromLocalDIP(ev.X, ev.Y)
	c.zoomByFactor(float64(ev.Scale), anchor)
}

func (c *controller) anchorFromLocalDIP(localX, localY float32) *[2]int {
	c.mu.Lock()
	scale := c.scale
	if scale <= 0 {
		scale = 1.0
	}
	cx, cy, _, _ := c.currentContentRectLocked()
	c.mu.Unlock()
	anchor := [2]int{
		cx + int(math.Round(float64(localX)*scale)),
		cy + int(math.Round(float64(localY)*scale)),
	}
	return &anchor
}

func (c *controller) buildContextMenu(m *ui.Menu) {
	st := c.menuState()
	if st.HasOCRSelection {
		m.Item("复制选中文字").Shortcut(ui.Cmd, ui.KeyC).OnClick(func() {
			c.copySelectedOCRText()
		})
	}
	m.Item(st.CopyLabel).Shortcut(ui.Cmd, ui.KeyC).OnClick(func() {
		c.copySource()
	})

	if st.CanOCR {
		m.Separator()
		ocrLabel := "识别文字 (OCR)"
		if st.OCRRunning {
			ocrLabel = "OCR 识别中..."
		}
		m.Item(ocrLabel).Disabled(st.OCRRunning).OnClick(func() {
			c.runOCR()
		})
		if st.HasOCRLines {
			m.Item("图上划选文字").Checked(st.OCROverlayActive).OnClick(func() {
				c.toggleOCROverlay()
			})
			m.Item("全选 OCR 文字").Shortcut(ui.Cmd, ui.KeyA).OnClick(func() {
				c.selectAllOCR()
			})
		}
		if st.HasOCRText {
			m.Item("复制全部 OCR 文本").OnClick(func() {
				c.copyOCRText()
			})
			drawerLabel := "展开 OCR 面板"
			if st.OCRDrawerOpen {
				drawerLabel = "收起 OCR 面板"
			}
			m.Item(drawerLabel).OnClick(func() {
				c.deferAction(func() { c.setOCRDrawerOpen(!st.OCRDrawerOpen) })
			})
		}
	}

	m.Separator()
	m.Submenu(fmt.Sprintf("缩放 (%s)", formatZoomPercent(st.Zoom)), func(sub *ui.Menu) {
		sub.Item("放大").Shortcut(ui.Cmd, ui.KeyEqual).OnClick(func() {
			c.deferAction(func() { c.zoomByFactor(wheelZoomFactor, nil) })
		})
		sub.Item("缩小").Shortcut(ui.Cmd, ui.KeyMinus).OnClick(func() {
			c.deferAction(func() { c.zoomByFactor(1.0/wheelZoomFactor, nil) })
		})
		sub.Item("原始大小 (100%)").Shortcut(ui.Cmd, ui.Key0).OnClick(func() {
			c.deferAction(c.resetZoom)
		})
		if st.Scrollable {
			sub.Item("适应宽度").OnClick(func() {
				c.deferAction(c.fitScrollableWidth)
			})
		}
	})

	m.Submenu(fmt.Sprintf("透明度 (%d%%)", int(math.Round(st.Opacity*100))), func(sub *ui.Menu) {
		for _, pct := range []int{100, 85, 70, 50, 30} {
			val := float64(pct) / 100.0
			curPct := int(math.Round(st.Opacity * 100))
			sub.Item(fmt.Sprintf("%d%%", pct)).Radio(absInt(curPct-pct) <= 2).OnClick(func() {
				c.setOpacity(val)
			})
		}
	})

	m.Separator()
	m.Item("窗口阴影").Checked(st.ShadowEnabled).OnClick(func() {
		c.deferAction(c.toggleShadow)
	})
	m.Item("保持置顶").Checked(st.AlwaysOnTop).OnClick(func() {
		c.toggleAlwaysOnTop()
	})
	m.Item("鼠标穿透模式").Checked(st.ClickThrough).Shortcut(ui.Cmd|ui.Shift, ui.KeyX).OnClick(func() {
		c.toggleClickThrough()
	})

	m.Separator()
	m.Item("关闭贴图").Shortcut(0, ui.KeyEscape).Danger().OnClick(func() {
		c.deferAction(c.closePin)
	})
}

func (c *controller) toggleClickThrough() {
	c.mu.Lock()
	next := !c.clickThrough
	c.mu.Unlock()
	c.setClickThrough(next)
}

func (c *controller) setClickThrough(enabled bool) {
	c.mu.Lock()
	if c.clickThrough == enabled {
		c.mu.Unlock()
		return
	}
	c.clickThrough = enabled
	c.mu.Unlock()

	c.runOnUI(func() {
		c.clickThroughSig.Set(enabled)
	})
	c.syncClickThroughInputRegion()
	if enabled {
		c.setFeedback("已开启鼠标穿透 · 点击右上角解锁")
	} else {
		c.setFeedback("已退出鼠标穿透")
	}
}

func (c *controller) clickThroughBadgeRectDIP(winW int, shadowOn bool) mygo.Rectangle {
	pad := unlockBadgeInsetDIP
	if shadowOn {
		pad += shadowPaddingDIP
	}
	x := max(0, winW-pad-unlockBadgeWidthDIP)
	y := pad
	return mygo.Rectangle{
		X:      x,
		Y:      y,
		Width:  unlockBadgeWidthDIP,
		Height: unlockBadgeHeightDIP,
	}
}

func (c *controller) syncClickThroughInputRegion() {
	c.mu.Lock()
	enabled := c.clickThrough
	shadowOn := c.shadowEnabled
	win := c.win
	scale := c.scale
	if scale <= 0 {
		scale = 1.0
	}
	contentW := c.contentPhysW
	c.mu.Unlock()

	if win == nil || win.IsDestroyed() {
		return
	}
	if !enabled {
		win.SetInputRegion(nil)
		win.SetIgnoreMouseEvents(false)
		return
	}

	winW, _ := win.Size()
	if winW <= 0 {
		pad := 0
		if shadowOn {
			pad = shadowPaddingDIP
		}
		winW = int(math.Round(float64(contentW)/scale)) + pad*2
	}
	badge := c.clickThroughBadgeRectDIP(winW, shadowOn)
	win.SetIgnoreMouseEvents(false)
	win.SetInputRegion([]mygo.Rectangle{badge})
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
	} else if c.win != nil && !c.win.IsDestroyed() {
		scale := c.scale
		if scale <= 0 {
			scale = 1.0
		}
		wx, wy := c.win.Position()
		ww, wh := c.win.Size()
		if ww > 0 && wh > 0 {
			cx := int(math.Round(float64(wx)*scale)) + padPhys
			cy := int(math.Round(float64(wy)*scale)) + padPhys
			cw := max(minPinPixels, int(math.Round(float64(ww)*scale))-padPhys*2)
			ch := max(minPinPixels, int(math.Round(float64(wh)*scale))-padPhys*2-drawerPhys)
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
		if sc := c.host.CurrentScale(); sc > 0 {
			scale = sc
			c.scale = sc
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

// commitGeometry applies window position/size outside c.mu because native window
// placement can synchronously re-enter UI layout/paint on the UI thread.
func (c *controller) commitGeometry(plan geometryPlan) {
	if plan.host != nil {
		plan.host.PlacePhysical(plan.contentX, plan.contentY, plan.contentW, plan.totalContentH, plan.padPhys, plan.alwaysOnTop)
	} else if plan.win != nil && !plan.win.IsDestroyed() {
		dipX := int(math.Round(float64(plan.contentX-plan.padPhys) / plan.scale))
		dipY := int(math.Round(float64(plan.contentY-plan.padPhys) / plan.scale))
		dipW := max(minPinPixels, int(math.Round(float64(plan.contentW+plan.padPhys*2)/plan.scale)))
		dipH := max(minPinPixels, int(math.Round(float64(plan.totalContentH+plan.padPhys*2)/plan.scale)))
		plan.win.SetBounds(mygo.Rectangle{X: dipX, Y: dipY, Width: dipW, Height: dipH})
	}

	c.syncClickThroughInputRegion()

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
		if sc := c.host.CurrentScale(); sc > 0 {
			scale = sc
			c.scale = sc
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
	nextShadow := c.shadowEnabled
	plan := c.prepareGeometryLocked(cx, cy, cw, ch)
	c.mu.Unlock()

	c.runOnUI(func() { c.shadowEnabledSig.Set(nextShadow) })
	c.commitGeometry(plan)
}

func (c *controller) setOpacity(value float64) {
	clamped := clampOpacity(value)
	c.mu.Lock()
	c.opacity = clamped
	c.mu.Unlock()
	c.runOnUI(func() { c.opacitySig.Set(float32(clamped)) })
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
	c.runOnUI(func() { c.opacitySig.Set(float32(next)) })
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
		w := math.Max(1, float64(c.basePhysW)*target/scale)
		h := math.Max(1, float64(c.basePhysH)*target/scale)
		c.scrollImgW = w
		c.scrollImgH = h
		c.mu.Unlock()

		c.runOnUI(func() {
			c.scrollImgWSig.Set(float32(w))
			c.scrollImgHSig.Set(float32(h))
		})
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
			if err := writeImageToClipboard(path); err != nil {
				if len(c.rawImageBytes) > 0 && writePNGToClipboard(c.rawImageBytes) == nil {
					c.setFeedback("图片已复制")
					return
				}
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
	// Memory-backed image pin (e.g., QR code pin with DataURL decoded to rawImageBytes).
	if len(c.rawImageBytes) > 0 {
		raw := append([]byte(nil), c.rawImageBytes...)
		go func() {
			if err := writePNGToClipboard(raw); err != nil {
				c.setFeedback("复制失败")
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
			// Enabled for BOTH normal pins AND scrollable long pins!
			enableOverlay := len(layouts) > 0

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
				c.syncOCRSignalsOnUI()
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
			c.syncOCRSignalsOnUI()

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

func (c *controller) syncOCRSignalsOnUI() {
	c.mu.Lock()
	status := c.ocrStatus
	text := c.ocrText
	hasText := c.hasOCRText
	lines := append([]ocrLineLayout(nil), c.ocrLines...)
	active := c.ocrOverlayActive
	hover := c.ocrHoverLine
	var highlights []normRect
	if active && len(lines) > 0 {
		highlights = c.ocrSel.highlightRects(lines)
	}
	c.mu.Unlock()

	c.runOnUI(func() {
		c.ocrStatusSig.Set(status)
		c.ocrTextSig.Set(text)
		c.hasOCRTextSig.Set(hasText)
		c.ocrLinesSig.Set(lines)
		c.ocrOverlayActiveSig.Set(active)
		c.ocrHoverLineSig.Set(hover)
		c.ocrHighlightSig.Set(highlights)
	})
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
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 {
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

func (c *controller) setOCRHoverLine(idx int) {
	c.mu.Lock()
	if !c.ocrOverlayActive || idx < 0 || idx >= len(c.ocrLines) {
		idx = -1
	}
	changed := c.ocrHoverLine != idx
	c.ocrHoverLine = idx
	c.mu.Unlock()
	if changed {
		c.runOnUI(func() { c.ocrHoverLineSig.Set(idx) })
	}
}

func (c *controller) clearOCRHoverIf(idx int) {
	c.mu.Lock()
	if c.ocrHoverLine != idx {
		c.mu.Unlock()
		return
	}
	c.ocrHoverLine = -1
	c.mu.Unlock()
	c.runOnUI(func() { c.ocrHoverLineSig.Set(-1) })
}

func (c *controller) clearOCRHover() {
	c.mu.Lock()
	changed := c.ocrHoverLine != -1
	c.ocrHoverLine = -1
	c.mu.Unlock()
	if changed {
		c.runOnUI(func() { c.ocrHoverLineSig.Set(-1) })
	}
}

func (c *controller) isHoveringOCRLine() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ocrOverlayActive && c.ocrHoverLine >= 0 && c.ocrHoverLine < len(c.ocrLines)
}

func (c *controller) ocrHoverAt(cx, cy, clientW, clientH int) bool {
	c.mu.Lock()
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 {
		changed := c.ocrHoverLine != -1
		c.ocrHoverLine = -1
		c.mu.Unlock()
		if changed {
			c.runOnUI(func() { c.ocrHoverLineSig.Set(-1) })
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
		c.runOnUI(func() { c.ocrHoverLineSig.Set(nextHover) })
	}
	return nextHover >= 0
}

func (c *controller) beginOCRSelectNorm(nx, ny float64, fallbackLine int) bool {
	c.mu.Lock()
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 {
		c.mu.Unlock()
		return false
	}
	lineIdx, charIdx, hit := hitTestOCRLine(c.ocrLines, nx, ny, 0.015, 0.015)
	if !hit {
		if fallbackLine >= 0 && fallbackLine < len(c.ocrLines) {
			lineIdx = fallbackLine
			charIdx = charIndexInLine(c.ocrLines[lineIdx], nx)
		} else {
			c.mu.Unlock()
			return false
		}
	}
	c.ocrHoverLine = lineIdx
	c.ocrDragging = true
	c.ocrSel = ocrSelection{
		Active:     true,
		AnchorLine: lineIdx,
		AnchorChar: charIdx,
		FocusLine:  lineIdx,
		FocusChar:  charIdx,
	}
	c.mu.Unlock()
	c.syncOCRSignalsOnUI()
	return true
}

func (c *controller) updateOCRSelectNorm(nx, ny float64) bool {
	c.mu.Lock()
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 || !c.ocrSel.Active {
		c.mu.Unlock()
		return false
	}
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
		c.syncOCRSignalsOnUI()
	}
	return changed
}

func (c *controller) beginOCRSelect(cx, cy, clientW, clientH int) bool {
	c.mu.Lock()
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 {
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
	c.syncOCRSignalsOnUI()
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
		c.syncOCRSignalsOnUI()
	}
	return changed
}

func (c *controller) selectOCRLineIndex(lineIdx int) bool {
	c.mu.Lock()
	if !c.ocrOverlayActive || lineIdx < 0 || lineIdx >= len(c.ocrLines) {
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
	c.syncOCRSignalsOnUI()
	return true
}

func (c *controller) selectOCRLineAt(cx, cy, clientW, clientH int) bool {
	c.mu.Lock()
	if !c.ocrOverlayActive || len(c.ocrLines) == 0 {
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
	c.syncOCRSignalsOnUI()
	return true
}

func (c *controller) selectAllOCR() bool {
	c.mu.Lock()
	if len(c.ocrLines) == 0 {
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
	c.syncOCRSignalsOnUI()
	return true
}

func (c *controller) clearOCRSelection() bool {
	c.mu.Lock()
	had := !c.ocrSel.isEmpty() || c.ocrSel.Active
	c.ocrSel = ocrSelection{}
	c.mu.Unlock()
	if had {
		c.syncOCRSignalsOnUI()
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
	if len(c.ocrLines) == 0 {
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
	c.syncOCRSignalsOnUI()
	if active {
		c.setFeedback("已开启图上划选文字")
	} else {
		c.setFeedback("已关闭图上划选文字")
	}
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
		c.syncOCRSignalsOnUI()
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

	c.runOnUI(func() { c.ocrDrawerOpenSig.Set(open) })
	c.commitGeometry(plan)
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
	ClickThrough     bool
}

func (c *controller) menuState() menuSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return menuSnapshot{
		CopyLabel:        copyActionLabel(c.pin),
		CanOCR:           c.canOCR,
		OCRRunning:       c.ocrRunning,
		HasOCRText:       c.hasOCRText,
		HasOCRLines:      len(c.ocrLines) > 0,
		OCROverlayActive: c.ocrOverlayActive,
		HasOCRSelection:  c.ocrOverlayActive && !c.ocrSel.isEmpty() && len(c.ocrLines) > 0,
		OCRDrawerOpen:    c.ocrDrawerOpen,
		Zoom:             c.zoom,
		Scrollable:       c.scrollable,
		Opacity:          c.opacity,
		ShadowEnabled:    c.shadowEnabled,
		AlwaysOnTop:      c.alwaysOnTop,
		ClickThrough:     c.clickThrough,
	}
}

func (c *controller) closePin() {
	c.teardown(true)
}

func (c *controller) teardown(closeWin bool) {
	// Use lock-free CompareAndSwap instead of sync.Once because win.Close()
	// synchronously fires win.OnClosed -> teardown(false) on the UI thread.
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
	c.rawImageBytes = nil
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
	show := strings.TrimSpace(message) != ""
	c.showFeedback = show
	c.feedbackTimer = time.AfterFunc(feedbackDuration, func() {
		c.mu.Lock()
		stillSame := c.feedbackSeq == seq
		if stillSame && !c.closed.Load() {
			c.showFeedback = false
		}
		c.mu.Unlock()
		if stillSame && !c.closed.Load() {
			c.runOnUI(func() { c.showFeedbackSig.Set(false) })
		}
	})
	c.mu.Unlock()

	c.runOnUI(func() {
		c.feedbackSig.Set(mygoui.SingleLineText(message))
		c.showFeedbackSig.Set(show)
	})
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

func absInt(v int) int {
	if v < 0 {
		return -v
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
	if str := strings.TrimSpace(v); str != "" {
		return str
	}
	return fallback
}

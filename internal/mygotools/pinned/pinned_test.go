package pinned

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"

	"fancun/internal/pinnedimage"

	"github.com/egoist/mygo/ui"
)

func makeTestDataURL(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 37, G: 99, B: 235, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

type fakeNativeHost struct {
	rect        physRect
	scale       float64
	alwaysOnTop bool
	placeCalls  int
	detached    bool
	onPlace     func(physRect)
}

func (f *fakeNativeHost) Detach() { f.detached = true }

func (f *fakeNativeHost) PlacePhysical(contentX, contentY, contentW, contentH, padPhys int, alwaysOnTop bool) {
	f.placeCalls++
	f.rect = physRect{
		X:      contentX - padPhys,
		Y:      contentY - padPhys,
		Width:  contentW + padPhys*2,
		Height: contentH + padPhys*2,
	}
	f.alwaysOnTop = alwaysOnTop
	if f.onPlace != nil {
		f.onPlace(f.rect)
	}
}

func (f *fakeNativeHost) CurrentWindowRect() (physRect, bool) {
	if f.rect.Width <= 0 || f.rect.Height <= 0 {
		return physRect{}, false
	}
	return f.rect, true
}

func (f *fakeNativeHost) CurrentScale() float64 { return f.scale }

func (f *fakeNativeHost) SyncAlwaysOnTop(onTop bool) { f.alwaysOnTop = onTop }

func TestBorderlessInPlaceWindowOptionsAndHighDPISizing(t *testing.T) {
	pin := pinnedimage.PinnedImage{
		ID:                 "pin-42",
		Source:             "capture",
		SourceID:           "cap-1",
		Title:              "测试贴图",
		DataURL:            makeTestDataURL(t, 60, 40),
		Width:              60,
		Height:             40,
		WindowW:            60,
		WindowH:            40,
		WindowX:            200,
		WindowY:            100,
		Positioned:         true,
		PhysicalX:          300,
		PhysicalY:          150,
		PhysicalPositioned: true,
		CanOCR:             true,
	}

	metrics := monitorMetrics{
		Scale:   1.5,
		Monitor: physRect{Width: 2880, Height: 1800},
		Work:    physRect{Width: 2880, Height: 1740},
	}

	opts := windowOptionsWithMetrics(pin, metrics, true, nil)
	if !opts.Frameless || !opts.Transparent || !opts.DisableShadow || !opts.AlwaysOnTop || !opts.SkipTaskbar || !opts.Hidden || !opts.Panel {
		t.Fatalf("expected hidden panel frameless transparent shadowless always-on-top skip-taskbar window, got %+v", opts)
	}
	if !opts.DisableResize || opts.CornerRadius != 0 {
		t.Fatalf("expected DisableResize=true and CornerRadius=0, got DisableResize=%v CornerRadius=%d", opts.DisableResize, opts.CornerRadius)
	}
	if opts.MinWidth != minPinPixels || opts.MinHeight != minPinPixels {
		t.Fatalf("expected min size %dx%d, got %dx%d", minPinPixels, minPinPixels, opts.MinWidth, opts.MinHeight)
	}
	// 60x40 physical @ 1.5x = 40x27 DIP, plus shadowPaddingDIP*2 (24) = 64x51 DIP.
	wantW := int(math.Round(60.0/1.5)) + shadowPaddingDIP*2
	wantH := int(math.Round(40.0/1.5)) + shadowPaddingDIP*2
	if opts.Width != wantW || opts.Height != wantH {
		t.Fatalf("expected %dx%d DIP, got %dx%d", wantW, wantH, opts.Width, opts.Height)
	}
	// Positioned origin shifts by -shadowPaddingDIP so image pixels sit at exact (200, 100) DIP.
	if opts.Position == nil || opts.Position.X != 200-shadowPaddingDIP || opts.Position.Y != 100-shadowPaddingDIP {
		t.Fatalf("expected Position (%d,%d), got %+v", 200-shadowPaddingDIP, 100-shadowPaddingDIP, opts.Position)
	}
}

func TestShadowTogglePreservesExactScreenOriginAndRemovesAllChrome(t *testing.T) {
	pin := pinnedimage.PinnedImage{
		ID:                 "pin-seamless",
		Source:             "capture",
		SourceID:           "cap-seamless",
		DataURL:            makeTestDataURL(t, 300, 200),
		Width:              300,
		Height:             200,
		WindowW:            300,
		WindowH:            200,
		WindowX:            400,
		WindowY:            200,
		Positioned:         true,
		PhysicalX:          600,
		PhysicalY:          300,
		PhysicalPositioned: true,
		CanOCR:             true,
	}

	metrics := monitorMetrics{
		Scale:   1.5,
		Monitor: physRect{Width: 2880, Height: 1800},
		Work:    physRect{Width: 2880, Height: 1740},
	}

	pinnedSvc := pinnedimage.NewService(nil, nil)
	var copied string
	c := newControllerWithMetrics(Deps{
		Pinned: pinnedSvc,
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	}, pin, metrics)

	if c.bitmap == nil {
		t.Fatal("expected pin DataURL to decode into ui.Bitmap")
	}

	host := &fakeNativeHost{scale: 1.5}
	c.host = host
	c.placeInitialNativeWindow()

	// 12 DIP * 1.5 = 18 physical px exact padding.
	padPhys := 18
	if host.rect != (physRect{X: 600 - padPhys, Y: 300 - padPhys, Width: 300 + padPhys*2, Height: 200 + padPhys*2}) {
		t.Fatalf("unexpected initial shadow window rect: %+v", host.rect)
	}

	tt := ui.NewTester(c.render, 200+shadowPaddingDIP*2, 133+shadowPaddingDIP*2)
	tt.Frame()
	shadowRendered := tt.Image()
	shadowCorner := shadowRendered.RGBAAt(0, 0)
	if shadowCorner.A > 60 {
		t.Fatalf("expected transparent outer shadow margin at (0,0) instead of opaque border, got %+v", shadowCorner)
	}
	shadowInterior := shadowRendered.RGBAAt(shadowPaddingDIP+2, shadowPaddingDIP+2)
	if shadowInterior.R != 37 || shadowInterior.G != 99 || shadowInterior.B != 235 || shadowInterior.A != 255 {
		t.Fatalf("expected exact image pixel inside shadow frame, got %+v", shadowInterior)
	}

	// Disable shadow: window must shrink to exact image rect (600, 300, 300, 200)
	// with zero padding, zero shadows, and zero border!
	c.toggleShadow()
	if host.rect != (physRect{X: 600, Y: 300, Width: 300, Height: 200}) {
		t.Fatalf("expected seamless 1:1 rect (600,300,300,200) after disabling shadow, got %+v", host.rect)
	}
	tt.SetSize(200, 133)
	tt.Frame()
	rendered := tt.Image()
	corner := rendered.RGBAAt(0, 0)
	if corner.R != 37 || corner.G != 99 || corner.B != 235 || corner.A != 255 {
		t.Fatalf("expected exact seamless image pixel (37,99,235,255) at (0,0) with shadow OFF, got %+v", corner)
	}

	// Re-enable shadow: image origin stays locked at (600, 300).
	c.toggleShadow()
	if host.rect != (physRect{X: 600 - padPhys, Y: 300 - padPhys, Width: 300 + padPhys*2, Height: 200 + padPhys*2}) {
		t.Fatalf("expected restored shadow rect around (600,300), got %+v", host.rect)
	}
	tt.SetSize(200+shadowPaddingDIP*2, 133+shadowPaddingDIP*2)
	tt.Frame()

	// Opacity adjustment updates state and renders feedback pill.
	c.setOpacity(0.5)
	tt.Frame()
	if !tt.HasText("透明度 50%") {
		t.Fatalf("expected opacity feedback pill, got %q", tt.Texts())
	}
	c.adjustOpacity(-0.1)
	if math.Abs(c.menuState().Opacity-0.4) > 0.001 {
		t.Fatalf("expected opacity 0.4 after wheel step, got %v", c.menuState().Opacity)
	}

	// Zoom in around cursor anchor and reset keeps aspect ratio and returns to exact 300x200.
	anchor := [2]int{750, 400}
	c.zoomByFactor(wheelZoomFactor, &anchor)
	if c.contentPhysW <= 300 || c.contentPhysH <= 200 {
		t.Fatalf("expected zoomed content > 300x200, got %dx%d", c.contentPhysW, c.contentPhysH)
	}
	c.resetZoom()
	if c.contentPhysW != 300 || c.contentPhysH != 200 {
		t.Fatalf("expected reset content 300x200, got %dx%d", c.contentPhysW, c.contentPhysH)
	}

	// AlwaysOnTop toggle syncs native host.
	c.toggleAlwaysOnTop()
	if host.alwaysOnTop {
		t.Fatal("expected alwaysOnTop=false after toggle")
	}
	c.toggleAlwaysOnTop()
	if !host.alwaysOnTop {
		t.Fatal("expected alwaysOnTop=true after second toggle")
	}

	// OCR text copy and optional drawer toggle.
	c.mu.Lock()
	c.ocrText = "识别到的文本"
	c.hasOCRText = true
	c.ocrStatus = "WinRT · 42ms"
	c.mu.Unlock()
	c.copyOCRText()
	if copied != "识别到的文本" {
		t.Fatalf("expected OCR text copied, got %q", copied)
	}

	beforeH := host.rect.Height
	c.setOCRDrawerOpen(true)
	tt.SetSize(320, 360)
	tt.Frame()
	if !c.menuState().OCRDrawerOpen || host.rect.Height <= beforeH {
		t.Fatalf("expected OCR drawer open and height > %d, got %d", beforeH, host.rect.Height)
	}
	if !tt.HasText("OCR 识别结果") || !tt.HasText("复制全文") {
		t.Fatalf("expected OCR drawer UI rendered, got %q", tt.Texts())
	}

	c.setOCRDrawerOpen(false)
	tt.Frame()
	if c.menuState().OCRDrawerOpen || host.rect.Height != beforeH {
		t.Fatalf("expected OCR drawer closed and height restored to %d, got %d", beforeH, host.rect.Height)
	}

	// Escape via MyGo headless tester closes cleanly and detaches native host.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !c.closed.Load() || !host.detached {
		t.Fatal("expected controller closed and native host detached after Escape")
	}
}

func TestScrollableLongImageAndTextPin(t *testing.T) {
	// Long image taller than 85% of 1000px work area enters scrollable mode.
	longPin := pinnedimage.PinnedImage{
		ID:      "pin-long",
		DataURL: makeTestDataURL(t, 400, 1800),
		Width:   400,
		Height:  1800,
	}
	metrics := monitorMetrics{
		Scale:   1.0,
		Monitor: physRect{Width: 1920, Height: 1080},
		Work:    physRect{Width: 1920, Height: 1000},
	}
	c := newControllerWithMetrics(Deps{}, longPin, metrics)
	if !c.scrollable {
		t.Fatal("expected tall image > 85% of work area to enter scrollable mode")
	}
	if c.viewPhysH != 850 {
		t.Fatalf("expected viewport clamped to 850px, got %d", c.viewPhysH)
	}

	tt := ui.NewTester(c.render, 424, 874)
	tt.Frame()

	c.zoomByFactor(wheelZoomFactor, nil)
	tt.Frame()
	c.mu.Lock()
	zoomedW := c.scrollImgW
	c.mu.Unlock()
	if zoomedW <= 400 {
		t.Fatalf("expected zoomed scrollable image width > 400, got %v", zoomedW)
	}

	// Text-only pin renders text and copies on Ctrl+C.
	var copied string
	textPin := pinnedimage.PinnedImage{
		ID:     "pin-text",
		Text:   "Hello Pinned Text",
		Width:  260,
		Height: 140,
	}
	tc := newController(Deps{
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	}, textPin)
	if !tc.isTextPin {
		t.Fatal("expected text pin mode when bitmap is nil and text is non-empty")
	}
	ttt := ui.NewTester(tc.render, 300, 180)
	ttt.Frame()
	if !ttt.HasText("Hello Pinned Text") {
		t.Fatalf("expected text pin content rendered, got %q", ttt.Texts())
	}
	ttt.Key(ui.Ctrl, ui.KeyC)
	ttt.Frame()
	if copied != "Hello Pinned Text" {
		t.Fatalf("expected Ctrl+C to copy text pin content, got %q", copied)
	}
}

// Regression test: on Windows, SetWindowPos synchronously delivers WM_SIZE ->
// drawNow() -> WM_PAINT -> controller.render() on the UI thread, which calls
// snapshotRender() and acquires c.mu. Geometry mutations must never hold c.mu
// across PlacePhysical.
func TestGeometryMutationsNeverDeadlockOnReentrantRender(t *testing.T) {
	pin := pinnedimage.PinnedImage{
		ID:                 "pin-reentrant",
		Source:             "capture",
		SourceID:           "cap-reentrant",
		DataURL:            makeTestDataURL(t, 240, 160),
		Width:              240,
		Height:             160,
		WindowW:            240,
		WindowH:            160,
		WindowX:            200,
		WindowY:            150,
		Positioned:         true,
		PhysicalX:          200,
		PhysicalY:          150,
		PhysicalPositioned: true,
		CanOCR:             true,
	}
	metrics := monitorMetrics{
		Scale:   1.0,
		Monitor: physRect{Width: 1920, Height: 1080},
		Work:    physRect{Width: 1920, Height: 1040},
	}

	c := newControllerWithMetrics(Deps{Pinned: pinnedimage.NewService(nil, nil)}, pin, metrics)
	tt := ui.NewTester(c.render, 240+shadowPaddingDIP*2, 160+shadowPaddingDIP*2)
	reentrantFrames := 0
	host := &fakeNativeHost{
		scale: 1.0,
		onPlace: func(r physRect) {
			reentrantFrames++
			tt.SetSize(r.Width, r.Height)
			tt.Frame()
		},
	}
	c.host = host
	c.placeInitialNativeWindow()

	// Toggle shadow OFF and ON: previously deadlocked inside SetWindowPos -> WM_SIZE -> render().
	c.toggleShadow()
	if c.menuState().ShadowEnabled {
		t.Fatal("expected shadow disabled")
	}
	c.toggleShadow()
	if !c.menuState().ShadowEnabled {
		t.Fatal("expected shadow re-enabled")
	}

	// Zoom in/out/reset: also resizes synchronously via PlacePhysical.
	anchor := [2]int{320, 230}
	c.zoomByFactor(wheelZoomFactor, &anchor)
	c.resetZoom()

	// OCR drawer toggle: also resizes synchronously via PlacePhysical.
	c.setOCRDrawerOpen(true)
	c.setOCRDrawerOpen(false)

	if reentrantFrames < 7 {
		t.Fatalf("expected >=7 synchronous re-entrant render frames during geometry mutations, got %d", reentrantFrames)
	}

	// Re-entrant teardown (as happens when win.Close() synchronously invokes
	// win.OnClosed -> ctrl.teardown(false) on the Win32 UI thread) must never deadlock.
	reentrantHost := &reentrantCloseHost{
		onDetach: func() {
			c.teardown(false)
		},
	}
	c.mu.Lock()
	c.host = reentrantHost
	c.mu.Unlock()
	c.teardown(true)
	if !c.closed.Load() || !reentrantHost.detached {
		t.Fatal("expected re-entrant teardown to complete cleanly without deadlock")
	}
}

type reentrantCloseHost struct {
	fakeNativeHost
	onDetach func()
}

func (h *reentrantCloseHost) Detach() {
	h.detached = true
	if h.onDetach != nil {
		h.onDetach()
	}
}

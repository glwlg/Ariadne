package pinned

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"
	"testing"
	"time"

	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"

	"github.com/egoist/mygo/ui"
)

func assertZeroReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", got)
	}
	if got := tt.DisposedMemos(); len(got) > 0 {
		t.Fatalf("unexpected DisposedMemos: %v", got)
	}
}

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
	wantW := int(math.Round(60.0/1.5)) + shadowPaddingDIP*2
	wantH := int(math.Round(40.0/1.5)) + shadowPaddingDIP*2
	if opts.Width != wantW || opts.Height != wantH {
		t.Fatalf("expected %dx%d DIP, got %dx%d", wantW, wantH, opts.Width, opts.Height)
	}
	if opts.Position == nil || opts.Position.X != 200-shadowPaddingDIP || opts.Position.Y != 100-shadowPaddingDIP {
		t.Fatalf("expected Position (%d,%d), got %+v", 200-shadowPaddingDIP, 100-shadowPaddingDIP, opts.Position)
	}
}

func TestShadowToggleClickThroughIndependentDrawerOpacityAndShortcuts(t *testing.T) {
	ui.TakeTurn(t)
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
	if c.pin.DataURL != "" {
		t.Fatal("expected controller to release multi-MB DataURL string after bitmap decode")
	}

	host := &fakeNativeHost{scale: 1.5}
	c.host = host
	c.placeInitialNativeWindow()

	padPhys := 18
	if host.rect != (physRect{X: 600 - padPhys, Y: 300 - padPhys, Width: 300 + padPhys*2, Height: 200 + padPhys*2}) {
		t.Fatalf("unexpected initial shadow window rect: %+v", host.rect)
	}

	tt := ui.NewTester(c.buildView, 200+shadowPaddingDIP*2, 133+shadowPaddingDIP*2)
	defer tt.Close()
	tt.Frame()
	shadowRendered := tt.Image()
	shadowCorner := shadowRendered.RGBAAt(0, 0)
	if shadowCorner.A > 60 {
		t.Fatalf("expected transparent outer shadow margin at (0,0), got %+v", shadowCorner)
	}
	shadowInterior := shadowRendered.RGBAAt(shadowPaddingDIP+2, shadowPaddingDIP+2)
	if shadowInterior.R != 37 || shadowInterior.G != 99 || shadowInterior.B != 235 || shadowInterior.A != 255 {
		t.Fatalf("expected exact image pixel inside shadow frame, got %+v", shadowInterior)
	}

	// Disable shadow: window shrinks to exact image rect (600, 300, 300, 200).
	c.toggleShadow()
	if host.rect != (physRect{X: 600, Y: 300, Width: 300, Height: 200}) {
		t.Fatalf("expected seamless 1:1 rect (600,300,300,200) after disabling shadow, got %+v", host.rect)
	}
	tt.Resize(200, 133)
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
	tt.Resize(200+shadowPaddingDIP*2, 133+shadowPaddingDIP*2)
	tt.Frame()

	// Opacity adjustment updates LiveOpacity on image only and renders feedback pill.
	c.setOpacity(0.3)
	tt.Frame()
	if !tt.HasText("透明度 30%") {
		t.Fatalf("expected opacity feedback pill, got %q", tt.Texts())
	}
	c.adjustOpacity(0.1)
	if math.Abs(c.menuState().Opacity-0.4) > 0.001 {
		t.Fatalf("expected opacity 0.4 after wheel step, got %v", c.menuState().Opacity)
	}

	// Toggle Click-Through mode via shortcut and click unlock badge to exit!
	tt.Key(ui.Cmd|ui.Shift, ui.KeyX)
	tt.Frame()
	if !c.menuState().ClickThrough || !tt.HasText("取消穿透") {
		t.Fatalf("expected ClickThrough active with unlock badge, state=%+v texts=%q", c.menuState(), tt.Texts())
	}
	if err := tt.Click("取消穿透"); err != nil {
		t.Fatalf("click unlock badge: %v", err)
	}
	tt.Frame()
	if c.menuState().ClickThrough {
		t.Fatal("expected clicking unlock badge to exit ClickThrough mode")
	}

	// Zoom via Pinch + reset keeps aspect ratio and returns to exact 300x200.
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

	// OCR drawer stays at full 100% opacity even while image opacity is 0.4!
	c.mu.Lock()
	c.ocrText = "识别到的文本"
	c.hasOCRText = true
	c.ocrStatus = "WinRT · 42ms"
	c.mu.Unlock()
	c.syncOCRSignalsOnUI()
	c.copyOCRText()
	if copied != "识别到的文本" {
		t.Fatalf("expected OCR text copied, got %q", copied)
	}

	beforeH := host.rect.Height
	c.setOCRDrawerOpen(true)
	tt.Resize(320, 360)
	tt.Frame()
	if !c.menuState().OCRDrawerOpen || host.rect.Height <= beforeH {
		t.Fatalf("expected OCR drawer open and height > %d, got %d", beforeH, host.rect.Height)
	}
	if !tt.HasText("OCR 识别结果") || !tt.HasText("复制全文") {
		t.Fatalf("expected OCR drawer UI rendered, got %q", tt.Texts())
	}
	// Drawer surface pixel near bottom-middle must be opaque (Alpha=255), NOT faded by 0.4 image opacity!
	drawerImg := tt.Image()
	drawerPx := drawerImg.RGBAAt(160, 360-shadowPaddingDIP-20)
	if drawerPx.A != 255 {
		t.Fatalf("expected OCR drawer to remain 100%% opaque independent of image opacity, got alpha=%d (%+v)", drawerPx.A, drawerPx)
	}

	c.setOCRDrawerOpen(false)
	tt.Frame()
	if c.menuState().OCRDrawerOpen || host.rect.Height != beforeH {
		t.Fatalf("expected OCR drawer closed and height restored to %d, got %d", beforeH, host.rect.Height)
	}

	assertZeroReactiveIssues(t, tt)

	// Escape via MyGo headless tester closes cleanly and detaches native host.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !c.closed.Load() || !host.detached {
		t.Fatal("expected controller closed and native host detached after Escape")
	}
}

func TestQRPinCopyWritesDecodedPNGBytesToClipboard(t *testing.T) {
	ui.TakeTurn(t)
	var mu sync.Mutex
	var copiedPNG []byte
	orig := writePNGToClipboard
	writePNGToClipboard = func(data []byte) error {
		mu.Lock()
		copiedPNG = append([]byte(nil), data...)
		mu.Unlock()
		return nil
	}
	t.Cleanup(func() { writePNGToClipboard = orig })

	qrPin := pinnedimage.PinnedImage{
		ID:         "pin-qr-1",
		Source:     "qr",
		Title:      "二维码贴图",
		DataURL:    makeTestDataURL(t, 128, 128),
		Width:      128,
		Height:     128,
		CanCopy:    true,
		CopyAction: "copy_qr_image",
	}
	c := newController(Deps{}, qrPin)
	if len(c.rawImageBytes) == 0 {
		t.Fatal("expected memory-backed QR pin to retain decoded PNG bytes for copy")
	}

	c.copySource()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(copiedPNG)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	gotLen := len(copiedPNG)
	mu.Unlock()
	if gotLen == 0 {
		t.Fatal("expected QR pin copySource to write PNG bytes to clipboard")
	}
}

func TestScrollableLongImageSupportsOnImageOCRAndTextPin(t *testing.T) {
	ui.TakeTurn(t)
	longPin := pinnedimage.PinnedImage{
		ID:      "pin-long",
		DataURL: makeTestDataURL(t, 400, 1800),
		Width:   400,
		Height:  1800,
		CanOCR:  true,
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

	// Verify on-image OCR selection works inside scrollable long pins too!
	c.mu.Lock()
	c.ocrLines = buildOCRLineLayouts([]ocr.Line{
		{Text: "长图第一行", Rect: ocr.Rect{X: 20, Y: 40, Width: 200, Height: 40}},
		{Text: "长图底部行", Rect: ocr.Rect{X: 20, Y: 1700, Width: 200, Height: 40}},
	}, 400, 1800)
	c.ocrOverlayActive = true
	c.mu.Unlock()
	c.syncOCRSignalsOnUI()

	if !c.menuState().HasOCRLines {
		t.Fatal("expected scrollable long pin to support HasOCRLines=true")
	}
	if !c.selectAllOCR() || c.selectedOCRText() != "长图第一行\n长图底部行" {
		t.Fatalf("expected selectAllOCR to work on scrollable pin, got %q", c.selectedOCRText())
	}

	tt := ui.NewTester(c.buildView, 424, 874)
	defer tt.Close()
	tt.Frame()

	c.zoomByFactor(wheelZoomFactor, nil)
	tt.Frame()
	c.mu.Lock()
	zoomedW := c.scrollImgW
	c.mu.Unlock()
	if zoomedW <= 400 {
		t.Fatalf("expected zoomed scrollable image width > 400, got %v", zoomedW)
	}
	assertZeroReactiveIssues(t, tt)

	// Text-only pin renders text and copies on Cmd+C.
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
	ttt := ui.NewTester(tc.buildView, 300, 180)
	defer ttt.Close()
	ttt.Frame()
	if !ttt.HasText("Hello Pinned Text") {
		t.Fatalf("expected text pin content rendered, got %q", ttt.Texts())
	}
	ttt.Key(ui.Cmd, ui.KeyC)
	ttt.Frame()
	if copied != "Hello Pinned Text" {
		t.Fatalf("expected Cmd+C to copy text pin content, got %q", copied)
	}
	assertZeroReactiveIssues(t, ttt)
}

func TestGeometryMutationsNeverDeadlockOnReentrantRender(t *testing.T) {
	ui.TakeTurn(t)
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
	tt := ui.NewTester(c.buildView, 240+shadowPaddingDIP*2, 160+shadowPaddingDIP*2)
	defer tt.Close()
	reentrantFrames := 0
	host := &fakeNativeHost{
		scale: 1.0,
		onPlace: func(r physRect) {
			reentrantFrames++
			tt.Resize(float32(r.Width), float32(r.Height))
			tt.Frame()
		},
	}
	c.host = host
	c.placeInitialNativeWindow()

	c.toggleShadow()
	if c.menuState().ShadowEnabled {
		t.Fatal("expected shadow disabled")
	}
	c.toggleShadow()
	if !c.menuState().ShadowEnabled {
		t.Fatal("expected shadow re-enabled")
	}

	anchor := [2]int{320, 230}
	c.zoomByFactor(wheelZoomFactor, &anchor)
	c.resetZoom()

	c.setOCRDrawerOpen(true)
	c.setOCRDrawerOpen(false)

	if reentrantFrames < 7 {
		t.Fatalf("expected >=7 synchronous re-entrant render frames during geometry mutations, got %d", reentrantFrames)
	}
	assertZeroReactiveIssues(t, tt)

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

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

	"github.com/wailsapp/wails/v3/pkg/fluidui"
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
}

func (f *fakeNativeHost) CurrentWindowRect() (physRect, bool) {
	if f.rect.Width <= 0 || f.rect.Height <= 0 {
		return physRect{}, false
	}
	return f.rect, true
}

func (f *fakeNativeHost) CurrentScale() float64 { return f.scale }

func (f *fakeNativeHost) SyncAlwaysOnTop(onTop bool) { f.alwaysOnTop = onTop }

func TestOpenWindowNilAppReturnsNil(t *testing.T) {
	win := OpenWindow(nil, Deps{}, pinnedimage.PinnedImage{ID: "pin-1"})
	if win != nil {
		t.Fatal("expected nil window when app is nil")
	}
}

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

	opts := windowOptionsWithMetrics(windowName(pin.ID), pin, metrics, true, nil)
	if !opts.Frameless || !opts.AlwaysOnTop || !opts.Windows.HiddenOnTaskbar || !opts.Windows.DisableFramelessWindowDecorations {
		t.Fatalf("expected frameless borderless always-on-top hidden-on-taskbar window, got %+v", opts)
	}
	if !opts.DisableResize {
		t.Fatal("expected DisableResize=true to avoid frameless edge resize distortion")
	}
	if opts.MinWidth > 60 || opts.MinHeight > 40 {
		t.Fatalf("expected small pin not inflated by minimum size, got min=%dx%d", opts.MinWidth, opts.MinHeight)
	}
	// 60x40 physical @ 1.5x = 40x27 DIP, plus shadowPaddingDIP*2 (24) = 64x51 DIP.
	wantW := int(math.Round(60.0/1.5)) + shadowPaddingDIP*2
	wantH := int(math.Round(40.0/1.5)) + shadowPaddingDIP*2
	if opts.Width != wantW || opts.Height != wantH {
		t.Fatalf("expected %dx%d DIP, got %dx%d", wantW, wantH, opts.Width, opts.Height)
	}
	// Positioned origin shifts by -shadowPaddingDIP so image pixels sit at exact (200, 100) DIP.
	if opts.X != 200-shadowPaddingDIP || opts.Y != 100-shadowPaddingDIP {
		t.Fatalf("expected positioned at (%d,%d), got (%d,%d)", 200-shadowPaddingDIP, 100-shadowPaddingDIP, opts.X, opts.Y)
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
		t.Fatal("expected pin DataURL to decode into fluidui.Bitmap")
	}

	// Build UI and wire bindings.
	ui := fluidui.NewUI()
	root := c.buildTree()
	if err := ui.AddTree(root); err != nil {
		t.Fatalf("AddTree pinned UI: %v", err)
	}
	bindShadowPadding(ui, pinRootID, c.shadowEnabledProp)
	bindShadowStyle(ui, pinFrameID, c.shadowEnabledProp)
	bindOpacity(ui, pinFrameID, c.opacityProp)

	// Attach fake native host and place initial window.
	host := &fakeNativeHost{scale: 1.5}
	c.host = host
	c.placeInitialNativeWindow()

	// 12 DIP * 1.5 = 18 physical px exact padding.
	padPhys := 18
	if host.rect != (physRect{X: 600 - padPhys, Y: 300 - padPhys, Width: 300 + padPhys*2, Height: 200 + padPhys*2}) {
		t.Fatalf("unexpected initial shadow window rect: %+v", host.rect)
	}

	// Disable shadow: window must shrink to exact image rect (600, 300, 300, 200)
	// with zero padding, zero shadows, and zero border!
	c.toggleShadow()
	ui.Flush()
	if host.rect != (physRect{X: 600, Y: 300, Width: 300, Height: 200}) {
		t.Fatalf("expected seamless 1:1 rect (600,300,300,200) after disabling shadow, got %+v", host.rect)
	}
	rootW, okRoot := ui.Lookup(pinRootID)
	frameW, okFrame := ui.Lookup(pinFrameID)
	if !okRoot || !okFrame || rootW == nil || frameW == nil {
		t.Fatal("expected pinRootID and pinFrameID widgets")
	}
	if rootW.Flex.Padding != (fluidui.Edges{}) {
		t.Fatalf("expected zero root padding when shadow disabled, got %+v", rootW.Flex.Padding)
	}
	if frameW.Surface != nil {
		t.Fatalf("expected nil surface (no shadow/border/fill) when shadow disabled, got %+v", frameW.Surface)
	}

	// Re-enable shadow: image origin stays locked at (600, 300).
	c.toggleShadow()
	ui.Flush()
	if host.rect != (physRect{X: 600 - padPhys, Y: 300 - padPhys, Width: 300 + padPhys*2, Height: 200 + padPhys*2}) {
		t.Fatalf("expected restored shadow rect around (600,300), got %+v", host.rect)
	}
	if frameW.Surface == nil || len(frameW.Surface.Shadows) == 0 {
		t.Fatal("expected shadow style restored when shadow re-enabled")
	}

	// Opacity adjustment updates widget opacity smoothly.
	c.setOpacity(0.5)
	ui.Flush()
	if frameW.Opacity == nil || math.Abs(*frameW.Opacity-0.5) > 0.001 {
		t.Fatalf("expected frame opacity 0.5, got %v", frameW.Opacity)
	}
	c.adjustOpacity(-0.1)
	ui.Flush()
	if frameW.Opacity == nil || math.Abs(*frameW.Opacity-0.4) > 0.001 {
		t.Fatalf("expected frame opacity 0.4 after wheel step, got %v", frameW.Opacity)
	}

	// Zoom in and reset keeps aspect ratio and returns to exact 300x200.
	c.zoomByFactor(wheelZoomFactor, nil)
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
	c.ocrTextProp.Set("识别到的文本")
	c.hasOCRTextProp.Set(true)
	c.copyOCRText()
	if copied != "识别到的文本" {
		t.Fatalf("expected OCR text copied, got %q", copied)
	}
	beforeH := host.rect.Height
	c.setOCRDrawerOpen(true)
	if !c.showOCRDrawerProp.Get() || host.rect.Height <= beforeH {
		t.Fatalf("expected OCR drawer open and height > %d, got %d", beforeH, host.rect.Height)
	}
	c.setOCRDrawerOpen(false)
	if c.showOCRDrawerProp.Get() || host.rect.Height != beforeH {
		t.Fatalf("expected OCR drawer closed and height restored to %d, got %d", beforeH, host.rect.Height)
	}

	// Escape closes cleanly and detaches native host.
	if !c.handleKey(fluidui.KeyEscape, fluidui.Modifiers{}) {
		t.Fatal("expected Escape key to be handled")
	}
	if !c.closed.Load() || !host.detached {
		t.Fatal("expected controller closed and native host detached after Escape")
	}
}

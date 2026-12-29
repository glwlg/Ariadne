package imageviewerui

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fancun/internal/imageviewer"

	"github.com/egoist/mygo/ui"
)

func writeSolidPNG(t *testing.T, dir, name string, w, h int, c color.RGBA) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	return p
}

func writeAnimatedGIFFile(t *testing.T, dir, name string) string {
	t.Helper()
	pal := color.Palette{color.RGBA{255, 0, 0, 255}, color.RGBA{0, 200, 255, 255}}
	f0 := image.NewPaletted(image.Rect(0, 0, 64, 64), pal)
	f1 := image.NewPaletted(image.Rect(0, 0, 64, 64), pal)
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			f0.SetColorIndex(x, y, 0)
			f1.SetColorIndex(x, y, 1)
		}
	}
	g := &gif.GIF{
		Image:  []*image.Paletted{f0, f1},
		Delay:  []int{6, 6},
		Config: image.Config{ColorModel: pal, Width: 64, Height: 64},
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write gif: %v", err)
	}
	return p
}

func assertNoFrameworkLeaks(t *testing.T, texts []string) {
	t.Helper()
	joined := strings.ToLower(strings.Join(texts, " "))
	for _, forbidden := range []string{"wails", "mygo", "fluidui", "webview2"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("UI copy leaked framework name %q in: %s", forbidden, joined)
		}
	}
}

func TestViewerEmptyRenderAndNoFrameworkLeaks(t *testing.T) {
	ctrl := NewController(Deps{})
	defer ctrl.Cleanup()

	tt := ui.NewTester(ctrl.Render, 1120, 760)
	tt.Frame()

	if !tt.HasText("Fancun 看图") || !tt.HasText("拖放图片到此处，或点击打开") {
		t.Fatalf("expected empty viewer prompt, got %q", tt.Texts())
	}
	assertNoFrameworkLeaks(t, tt.Texts())

	// Open settings popover and verify no leaks there either
	ctrl.settingsOpen = true
	tt.Frame()
	if !tt.HasText("看图与系统默认应用") {
		t.Fatalf("expected settings popover text, got %q", tt.Texts())
	}
	assertNoFrameworkLeaks(t, tt.Texts())
}

func TestViewerNavigationZoomOneToOneAndPinToggle(t *testing.T) {
	dir := t.TempDir()
	p1 := writeSolidPNG(t, dir, "shot2.png", 1600, 900, color.RGBA{R: 40, G: 120, B: 220, A: 255})
	_ = writeSolidPNG(t, dir, "shot10.png", 800, 600, color.RGBA{R: 220, G: 80, B: 40, A: 255})

	ctrl := NewController(Deps{InitialPaths: []string{p1}})
	defer ctrl.Cleanup()

	tt := ui.NewTester(ctrl.Render, 1120, 760)
	tt.Frame()

	// Titlebar metadata: filename, natural index badge (1 / 2), dimensions (1600×900)
	for _, want := range []string{"shot2.png", "1 / 2", "1600×900", "PNG", "置顶"} {
		if !tt.HasText(want) {
			t.Fatalf("expected titlebar text %q; got %q", want, tt.Texts())
		}
	}
	assertNoFrameworkLeaks(t, tt.Texts())

	// Initial state is Fit mode (for 1600x900 inside ~1120x680, zoom < 1.0)
	fitZoom := ctrl.effectiveZoom(ctrl.canvasRect, ctrl.currentImage())
	if fitZoom >= 0.99 || !ctrl.fitMode {
		t.Fatalf("expected initial fitMode zoom < 1.0, got fit=%v zoom=%v", ctrl.fitMode, fitZoom)
	}

	// Plain mouse wheel zooms around cursor without Ctrl!
	tt.Scroll(560, 380, 0, -120)
	tt.Frame()
	afterWheelZoom := ctrl.effectiveZoom(ctrl.canvasRect, ctrl.currentImage())
	if ctrl.fitMode || afterWheelZoom <= fitZoom {
		t.Fatalf("expected wheel zoom in from %v, got fit=%v zoom=%v", fitZoom, ctrl.fitMode, afterWheelZoom)
	}

	// Toggle 1:1 via '1' key -> fit -> 1:1 (100%)
	ctrl.setFitMode()
	tt.Frame()
	if !ctrl.fitMode {
		t.Fatal("expected fitMode true")
	}
	ctrl.toggleFitOrActual()
	tt.Frame()
	if ctrl.fitMode || math.Abs(float64(ctrl.zoom-1.0)) > 1e-4 {
		t.Fatalf("expected 1:1 actual pixel mode (1.0), got fit=%v zoom=%v", ctrl.fitMode, ctrl.zoom)
	}
	if !tt.HasText("100%") {
		t.Fatalf("expected 100%% badge in 1:1 mode, got %q", tt.Texts())
	}

	// Toggle back to Fit via double-click on canvas
	ctrl.handleCanvasInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Clicks: 2, X: 500, Y: 320})
	tt.Frame()
	if !ctrl.fitMode {
		t.Fatal("expected double-click to toggle back to fitMode")
	}

	// Pin Always-On-Top toggle
	if ctrl.alwaysOnTop {
		t.Fatal("expected alwaysOnTop false initially")
	}
	if err := tt.Click("置顶"); err != nil {
		t.Fatalf("click pin button: %v", err)
	}
	tt.Frame()
	if !ctrl.alwaysOnTop || !tt.HasText("已置顶") {
		t.Fatalf("expected alwaysOnTop true and '已置顶' label, got pin=%v texts=%q", ctrl.alwaysOnTop, tt.Texts())
	}

	// Switch to next sibling (shot10.png)
	ctrl.stepSibling(1)
	tt.Frame()
	if !tt.HasText("shot10.png") || !tt.HasText("2 / 2") || !tt.HasText("800×600") {
		t.Fatalf("expected shot10.png (2 / 2, 800×600), got %q", tt.Texts())
	}
}

func TestViewerAnnotationModeUndoAndClipboardCopy(t *testing.T) {
	dir := t.TempDir()
	p := writeSolidPNG(t, dir, "canvas.png", 400, 300, color.RGBA{R: 30, G: 40, B: 50, A: 255})

	var copiedImg image.Image
	ctrl := NewController(Deps{
		InitialPaths: []string{p},
		CopyImage: func(img image.Image) error {
			copiedImg = img
			return nil
		},
	})
	defer ctrl.Cleanup()

	tt := ui.NewTester(ctrl.Render, 1120, 760)
	tt.Frame()

	// Enter Annotate mode
	if err := tt.Click("标注"); err != nil {
		t.Fatalf("click annotate: %v", err)
	}
	tt.Frame()
	if !ctrl.annotateMode || !tt.HasText("马赛克") || !tt.HasText("箭头") {
		t.Fatalf("expected annotation toolbar open, got mode=%v texts=%q", ctrl.annotateMode, tt.Texts())
	}
	assertNoFrameworkLeaks(t, tt.Texts())

	// Draw a Rect annotation on the canvas
	ctrl.activeTool = imageviewer.ToolRect
	ctrl.activeColor = imageviewer.PaletteColors[0] // Red
	ctrl.handleCanvasInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Clicks: 1, X: 400, Y: 250})
	ctrl.handleCanvasInput(ui.InputEvent{Kind: ui.InputPointerMove, Button: 0, X: 620, Y: 420})
	ctrl.handleCanvasInput(ui.InputEvent{Kind: ui.InputPointerUp, Button: 0, X: 620, Y: 420})
	tt.Frame()

	if ctrl.annotations.Len() != 1 {
		t.Fatalf("expected 1 committed annotation, got %d", ctrl.annotations.Len())
	}

	// Copy composited annotated image -> must be original 400x300 resolution!
	ctrl.copyCurrentImage()
	if copiedImg == nil {
		t.Fatal("expected CopyImage callback to receive composited image")
	}
	if b := copiedImg.Bounds(); b.Dx() != 400 || b.Dy() != 300 {
		t.Fatalf("expected full-resolution 400x300 copied image, got %v", b)
	}

	// Undo removes the annotation
	if !ctrl.annotations.Undo() || ctrl.annotations.Len() != 0 {
		t.Fatalf("expected Undo to clear annotation, got len=%d", ctrl.annotations.Len())
	}
}

func TestViewerDualImageCurtainCompareAndDropTwoFiles(t *testing.T) {
	dir := t.TempDir()
	imgA := writeSolidPNG(t, dir, "before.png", 320, 240, color.RGBA{R: 20, G: 160, B: 90, A: 255})
	imgB := writeSolidPNG(t, dir, "after.png", 320, 240, color.RGBA{R: 220, G: 60, B: 60, A: 255})
	imgC := writeSolidPNG(t, dir, "third.png", 320, 240, color.RGBA{R: 80, G: 80, B: 220, A: 255})

	ctrl := NewController(Deps{})
	defer ctrl.Cleanup()

	tt := ui.NewTester(ctrl.Render, 1120, 760)
	tt.Frame()

	// Drop 2 files directly onto the viewer -> automatically enters Dual-Image Curtain Compare mode!
	taken := tt.DropFiles(560, 380, imgA, imgB)
	if !taken {
		t.Fatal("expected viewer to accept dropped files")
	}
	tt.Frame()

	if !ctrl.compareMode {
		t.Fatal("expected dropping 2 images to enter compareMode")
	}
	if ctrl.currentImage() == nil || filepath.Base(ctrl.currentImage().Path) != "before.png" {
		t.Fatalf("expected Image A before.png, got %v", ctrl.currentImage())
	}
	if ctrl.compareImage() == nil || filepath.Base(ctrl.compareImage().Path) != "after.png" {
		t.Fatalf("expected Image B after.png, got %v", ctrl.compareImage())
	}
	assertNoFrameworkLeaks(t, tt.Texts())

	// Hover near center divider -> CursorResizeEW
	divScreenX := ctrl.canvasRect.X + ctrl.canvasRect.W*ctrl.compareSplit
	tt.Move(divScreenX, ctrl.canvasRect.Y+ctrl.canvasRect.H*0.5)
	tt.Frame()
	if got := tt.Cursor(); got != ui.CursorResizeEW {
		t.Fatalf("expected CursorResizeEW over curtain divider, got %v", got)
	}

	// Drag curtain divider to 75%
	targetLocalX := ctrl.canvasRect.W * 0.75
	ctrl.handleCanvasInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Clicks: 1, X: ctrl.canvasRect.W * 0.5, Y: 200})
	ctrl.handleCanvasInput(ui.InputEvent{Kind: ui.InputPointerMove, Button: 0, X: targetLocalX, Y: 200})
	ctrl.handleCanvasInput(ui.InputEvent{Kind: ui.InputPointerUp, Button: 0, X: targetLocalX, Y: 200})
	tt.Frame()
	if math.Abs(float64(ctrl.compareSplit-0.75)) > 0.02 {
		t.Fatalf("expected compareSplit ~0.75 after drag, got %v", ctrl.compareSplit)
	}

	// Dropping 1 file while already in Compare mode replaces Image B!
	tt.DropFiles(560, 380, imgC)
	tt.Frame()
	if !ctrl.compareMode || ctrl.compareImage() == nil || filepath.Base(ctrl.compareImage().Path) != "third.png" {
		t.Fatalf("expected single drop in compare mode to set Image B to third.png, got %v", ctrl.compareImage())
	}
}

func TestViewerSVGAndAnimatedGIFRendering(t *testing.T) {
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "vector.svg")
	_ = os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="200" height="100" viewBox="0 0 200 100"><circle cx="100" cy="50" r="40" fill="#2F81F7"/></svg>`), 0o644)
	gifPath := writeAnimatedGIFFile(t, dir, "loop.gif")

	ctrl := NewController(Deps{InitialPaths: []string{svgPath}})
	defer ctrl.Cleanup()

	tt := ui.NewTester(ctrl.Render, 1120, 760)
	tt.Frame()
	if !tt.HasText("vector.svg") || !tt.HasText("SVG") || !tt.HasText("200×100") {
		t.Fatalf("expected SVG metadata rendered, got %q", tt.Texts())
	}

	// Switch to animated GIF and verify frame renders & schedules animation tick
	ctrl.OpenPaths([]string{gifPath})
	tt.Frame()
	if !tt.HasText("loop.gif") || !tt.HasText("GIF") {
		t.Fatalf("expected GIF metadata rendered, got %q", tt.Texts())
	}
	if !ctrl.currentImage().IsAnimated() {
		t.Fatal("expected animated GIF")
	}
}

func TestViewerFilmstripNavigationToggleAndWheelScroll(t *testing.T) {
	dir := t.TempDir()
	// Create 20 images so the filmstrip overflows 1120px and becomes horizontally scrollable.
	names := []string{
		"01-alpha-wallhaven-5g6g33.png",
		"02-bravo-wallhaven-9k2m11.png",
		"03-charlie-landscape-view.png",
		"04-th.png",
	}
	for i := 5; i <= 20; i++ {
		names = append(names, filepath.Base(
			strings.ReplaceAll("NN-extra-gallery-wallpaper-item.png", "NN", string([]byte{'0' + byte(i/10), '0' + byte(i%10)})),
		))
	}
	paths := make([]string, len(names))
	for i, n := range names {
		paths[i] = writeSolidPNG(t, dir, n, 1600, 900, color.RGBA{
			R: uint8((i * 19) % 255),
			G: uint8((i*37 + 40) % 255),
			B: uint8((i*53 + 80) % 255),
			A: 255,
		})
	}

	ctrl := NewController(Deps{InitialPaths: []string{paths[0]}})
	defer ctrl.Cleanup()

	tt := ui.NewTester(ctrl.Render, 1120, 760)
	tt.Frame()
	tt.Frame() // second frame after thumbStripRect bounds are recorded

	if !ctrl.showThumbnails || !ctrl.filmstripVisible() {
		t.Fatalf("expected filmstrip enabled by default for multi-image directory")
	}

	label0 := imageviewer.MiddleTruncateFilename(names[0], 10)
	label1 := imageviewer.MiddleTruncateFilename(names[1], 10)
	labelShort := imageviewer.MiddleTruncateFilename(names[3], 10) // "04-th.png" (9 runes, untouched)
	for _, want := range []string{label0, label1, labelShort, "缩略图"} {
		if !tt.HasText(want) {
			t.Fatalf("expected filmstrip label %q in UI texts; got %q", want, tt.Texts())
		}
	}
	assertNoFrameworkLeaks(t, tt.Texts())

	// Wait briefly for async thumbnail decode of first tile and verify rendering stays clean.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := ctrl.thumbs.Peek(paths[0]); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := ctrl.thumbs.Peek(paths[0]); !ok {
		t.Fatal("expected async thumbnail for active image to finish decoding")
	}
	tt.Frame()

	// Clicking the second thumbnail tile switches immediately to that image.
	if err := tt.Click(label1); err != nil {
		t.Fatalf("click second thumbnail tile %q: %v", label1, err)
	}
	tt.Frame()
	if ctrl.currentImage() == nil || filepath.Base(ctrl.currentImage().Path) != names[1] {
		t.Fatalf("expected active image %q after clicking thumbnail, got %v", names[1], ctrl.currentImage())
	}
	if !tt.HasText("2 / 20") {
		t.Fatalf("expected index badge '2 / 20', got %q", tt.Texts())
	}

	// Vertical mouse wheel over the filmstrip scrolls thumbScroll.X horizontally
	// and MUST NOT zoom the main canvas!
	if ctrl.thumbStripRect.W <= 0 || ctrl.thumbStripRect.H <= 0 {
		t.Fatalf("expected non-empty thumbStripRect, got %+v", ctrl.thumbStripRect)
	}
	if ctrl.thumbScroll.MaxX <= 0 {
		t.Fatalf("expected overflowing filmstrip MaxX > 0, got %v", ctrl.thumbScroll.MaxX)
	}
	beforeScrollX := ctrl.thumbScroll.X
	beforeZoom := ctrl.effectiveZoom(ctrl.canvasRect, ctrl.currentImage())
	stripMidX := ctrl.thumbStripRect.X + ctrl.thumbStripRect.W*0.5
	stripMidY := ctrl.thumbStripRect.Y + ctrl.thumbStripRect.H*0.5

	tt.Scroll(stripMidX, stripMidY, 0, 220)
	tt.Frame()

	if ctrl.thumbScroll.X <= beforeScrollX {
		t.Fatalf("expected vertical wheel over filmstrip to scroll horizontally: before=%v after=%v maxX=%v", beforeScrollX, ctrl.thumbScroll.X, ctrl.thumbScroll.MaxX)
	}
	afterZoom := ctrl.effectiveZoom(ctrl.canvasRect, ctrl.currentImage())
	if !ctrl.fitMode || math.Abs(float64(afterZoom-beforeZoom)) > 1e-4 {
		t.Fatalf("expected wheel over filmstrip NOT to zoom canvas: fit=%v beforeZoom=%v afterZoom=%v", ctrl.fitMode, beforeZoom, afterZoom)
	}

	// Hotkey B toggles filmstrip off and back on.
	tt.Key(0, ui.KeyB)
	tt.Frame()
	if ctrl.showThumbnails || ctrl.filmstripVisible() {
		t.Fatal("expected hotkey B to hide filmstrip")
	}
	if tt.HasText(label0) {
		t.Fatalf("expected filmstrip labels hidden when toggled off, got %q", tt.Texts())
	}

	tt.Key(0, ui.KeyB)
	tt.Frame()
	if !ctrl.showThumbnails || !ctrl.filmstripVisible() {
		t.Fatal("expected second hotkey B to show filmstrip again")
	}
	if !tt.HasText(label1) {
		t.Fatalf("expected active filmstrip label %q visible after re-enabling, got %q", label1, tt.Texts())
	}
}

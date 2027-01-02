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

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func assertZeroReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked signal reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", got)
	}
	if got := tt.DisposedMemos(); len(got) > 0 {
		t.Fatalf("unexpected DisposedMemos: %v", got)
	}
}

func waitLoaded(t *testing.T, ctrl *Controller, tt *ui.Tester, wantBase string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		cur := ctrl.currentImage()
		if cur != nil && !ctrl.loadingSig.Peek() && (wantBase == "" || filepath.Base(cur.Path) == wantBase) {
			tt.Frame()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q to finish async load (current=%v loading=%v err=%q)", wantBase, ctrl.currentImage(), ctrl.loadingSig.Peek(), ctrl.loadErrSig.Peek())
}

func waitCompareB(t *testing.T, ctrl *Controller, tt *ui.Tester, wantBase string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		b := ctrl.compareImage()
		if b != nil && filepath.Base(b.Path) == wantBase {
			tt.Frame()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for compare image B %q (got=%v)", wantBase, ctrl.compareImage())
}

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
	ui.TakeTurn(t)
	ctrl := NewController(Deps{})
	defer ctrl.Cleanup()

	tt := ui.NewTester(ctrl.Render, 1120, 760)
	defer tt.Close()
	tt.Frame()

	if !tt.HasText("Fancun 看图") || !tt.HasText("拖放图片到此处，或点击打开") {
		t.Fatalf("expected empty viewer prompt, got %q", tt.Texts())
	}
	assertNoFrameworkLeaks(t, tt.Texts())

	// Open settings popover and verify no leaks there either
	ctrl.settingsOpenSig.Set(true)
	tt.Frame()
	if !tt.HasText("看图与系统默认应用") {
		t.Fatalf("expected settings popover text, got %q", tt.Texts())
	}
	assertNoFrameworkLeaks(t, tt.Texts())
	assertZeroReactiveIssues(t, tt)
}

func TestViewerNavigationZoomPinchPrecisePanInfoTrashAndPinToggle(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	p1 := writeSolidPNG(t, dir, "shot2.png", 1600, 900, color.RGBA{R: 40, G: 120, B: 220, A: 255})
	_ = writeSolidPNG(t, dir, "shot10.png", 800, 600, color.RGBA{R: 220, G: 80, B: 40, A: 255})

	var trashed []string
	ctrl := NewController(Deps{
		InitialPaths: []string{p1},
		TrashItem: func(path string) error {
			trashed = append(trashed, path)
			return os.Remove(path)
		},
	})
	defer ctrl.Cleanup()

	tt := ui.NewTester(ctrl.Render, 1120, 760)
	defer tt.Close()
	waitLoaded(t, ctrl, tt, "shot2.png")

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

	// Plain discrete mouse wheel zooms around cursor without Ctrl!
	tt.Wheel(ui.Point{X: 560, Y: 380}, 0, -120, false, 0)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	afterWheelZoom := ctrl.effectiveZoom(ctrl.canvasRect, ctrl.currentImage())
	if ctrl.fitMode || afterWheelZoom <= fitZoom {
		t.Fatalf("expected wheel zoom in from %v, got fit=%v zoom=%v", fitZoom, ctrl.fitMode, afterWheelZoom)
	}

	// Native Pinch gesture zooms smoothly too!
	tt.Pinch(ui.Point{X: 560, Y: 380}, 1.2)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if ctrl.zoom <= afterWheelZoom {
		t.Fatalf("expected pinch zoom > %v, got %v", afterWheelZoom, ctrl.zoom)
	}

	// Precision trackpad scroll pans smoothly instead of zooming!
	panBeforeX, panBeforeY := ctrl.panX, ctrl.panY
	tt.Wheel(ui.Point{X: 560, Y: 380}, 24, -18, true, 0)
	tt.Frame()
	if ctrl.panX != panBeforeX+24 || ctrl.panY != panBeforeY-18 {
		t.Fatalf("expected precise trackpad scroll to pan by (+24,-18), got (%v,%v) -> (%v,%v)", panBeforeX, panBeforeY, ctrl.panX, ctrl.panY)
	}

	// Toggle 1:1 via setFitMode + toggleFitOrActual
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

	// Double-click on canvas toggles back to Fit
	ctrl.handleCanvasPointer(ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Clicks: 2, X: 500, Y: 320})
	tt.Frame()
	if !ctrl.fitMode {
		t.Fatal("expected double-click to toggle back to fitMode")
	}

	// Open Info/EXIF popover via 'I' key
	tt.Key(0, ui.KeyI)
	tt.Frame()
	if !tt.HasText("图片信息与 EXIF") || !tt.HasText("16:9") {
		t.Fatalf("expected EXIF/metadata info popover, got %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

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

	// Right-click context menu on viewport
	tt.RightClickAt(ui.Point{X: 560, Y: 340})
	tt.Frame()
	if menu := tt.Menu(); len(menu) == 0 {
		t.Fatal("expected right-click context menu on viewport")
	}
	tt.CloseMenu()
	tt.Frame()

	// Delete to Trash removes shot2.png and advances cleanly to shot10.png (1 / 1)!
	ctrl.deleteCurrentToTrash()
	waitLoaded(t, ctrl, tt, "shot10.png")
	if len(trashed) != 1 || filepath.Base(trashed[0]) != "shot2.png" {
		t.Fatalf("expected shot2.png trashed, got %v", trashed)
	}
	if !tt.HasText("shot10.png") || !tt.HasText("1 / 1") || !tt.HasText("800×600") {
		t.Fatalf("expected shot10.png (1 / 1, 800×600) after trash, got %q", tt.Texts())
	}

	assertZeroReactiveIssues(t, tt)
}

func TestViewerAnnotationToolsUndoRedoAndClipboardCopy(t *testing.T) {
	ui.TakeTurn(t)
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
	defer tt.Close()
	waitLoaded(t, ctrl, tt, "canvas.png")

	// Enter Annotate mode
	if err := tt.Click("标注"); err != nil {
		t.Fatalf("click annotate: %v", err)
	}
	tt.Frame()
	if !ctrl.annotateMode || !tt.HasText("马赛克") || !tt.HasText("箭头") || !tt.HasText("椭圆") || !tt.HasText("模糊") {
		t.Fatalf("expected full annotation toolbar open (rect/ellipse/arrow/mosaic/blur), got mode=%v texts=%q", ctrl.annotateMode, tt.Texts())
	}
	assertNoFrameworkLeaks(t, tt.Texts())

	// Draw a Rect, Arrow, and Blur annotation on the canvas
	for _, tool := range []imageviewer.AnnotationTool{imageviewer.ToolRect, imageviewer.ToolArrow, imageviewer.ToolBlur} {
		ctrl.activeTool = tool
		ctrl.activeToolSig.Set(tool)
		ctrl.handleCanvasPointer(ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Clicks: 1, X: 400, Y: 250})
		ctrl.handleCanvasPointer(ui.PointerEvent{Kind: ui.PointerMove, Button: 0, X: 620, Y: 420})
		ctrl.handleCanvasPointer(ui.PointerEvent{Kind: ui.PointerRelease, Button: 0, X: 620, Y: 420})
		tt.Frame()
	}

	if ctrl.annotations.Len() != 3 {
		t.Fatalf("expected 3 committed annotations, got %d", ctrl.annotations.Len())
	}

	// Copy composited annotated image -> must be original 400x300 resolution!
	ctrl.copyCurrentImage()
	if copiedImg == nil {
		t.Fatal("expected CopyImage callback to receive composited image")
	}
	if b := copiedImg.Bounds(); b.Dx() != 400 || b.Dy() != 300 {
		t.Fatalf("expected full-resolution 400x300 copied image, got %v", b)
	}

	// Undo & Redo via Cmd+Z / Cmd+Shift+Z
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if ctrl.annotations.Len() != 2 || ctrl.annotations.RedoLen() != 1 {
		t.Fatalf("expected Undo to leave 2 items and 1 redo, got %d/%d", ctrl.annotations.Len(), ctrl.annotations.RedoLen())
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyZ)
	tt.Frame()
	if ctrl.annotations.Len() != 3 || ctrl.annotations.RedoLen() != 0 {
		t.Fatalf("expected Redo to restore 3 items, got %d/%d", ctrl.annotations.Len(), ctrl.annotations.RedoLen())
	}

	assertZeroReactiveIssues(t, tt)
}

func TestViewerDualImageCurtainCompareAndDropTwoFiles(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	imgA := writeSolidPNG(t, dir, "before.png", 320, 240, color.RGBA{R: 20, G: 160, B: 90, A: 255})
	imgB := writeSolidPNG(t, dir, "after.png", 320, 240, color.RGBA{R: 220, G: 60, B: 60, A: 255})
	imgC := writeSolidPNG(t, dir, "third.png", 320, 240, color.RGBA{R: 80, G: 80, B: 220, A: 255})

	ctrl := NewController(Deps{})
	defer ctrl.Cleanup()

	tt := ui.NewTester(ctrl.Render, 1120, 760)
	defer tt.Close()
	tt.Frame()

	// Drop 2 files directly onto the viewer -> automatically enters Dual-Image Curtain Compare mode!
	taken := tt.DropFiles(ui.Point{X: 560, Y: 380}, imgA, imgB)
	if !taken {
		t.Fatal("expected viewer to accept dropped files")
	}
	waitLoaded(t, ctrl, tt, "before.png")
	waitCompareB(t, ctrl, tt, "after.png")

	if !ctrl.compareMode {
		t.Fatal("expected dropping 2 images to enter compareMode")
	}
	assertNoFrameworkLeaks(t, tt.Texts())

	// Hover near center divider -> CursorResizeEW
	divScreenX := ctrl.canvasRect.X + ctrl.canvasRect.W*ctrl.compareSplit
	tt.MoveTo(ui.Point{X: divScreenX, Y: ctrl.canvasRect.Y + ctrl.canvasRect.H*0.5})
	tt.Frame()
	if got := tt.Cursor(); got != s.CursorResizeEW {
		t.Fatalf("expected CursorResizeEW over curtain divider, got %v", got)
	}

	// Drag curtain divider to 75%
	targetLocalX := ctrl.canvasRect.W * 0.75
	ctrl.handleCanvasPointer(ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Clicks: 1, X: ctrl.canvasRect.W * 0.5, Y: 200})
	ctrl.handleCanvasPointer(ui.PointerEvent{Kind: ui.PointerMove, Button: 0, X: targetLocalX, Y: 200})
	ctrl.handleCanvasPointer(ui.PointerEvent{Kind: ui.PointerRelease, Button: 0, X: targetLocalX, Y: 200})
	tt.Frame()
	if math.Abs(float64(ctrl.compareSplit-0.75)) > 0.02 {
		t.Fatalf("expected compareSplit ~0.75 after drag, got %v", ctrl.compareSplit)
	}

	// Dropping 1 file while already in Compare mode replaces Image B!
	tt.DropFiles(ui.Point{X: 560, Y: 380}, imgC)
	waitCompareB(t, ctrl, tt, "third.png")

	assertZeroReactiveIssues(t, tt)
}

func TestViewerSVGExportAndAnimatedGIFRendering(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "vector.svg")
	_ = os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="200" height="100" viewBox="0 0 200 100"><circle cx="100" cy="50" r="40" fill="#2F81F7"/></svg>`), 0o644)
	gifPath := writeAnimatedGIFFile(t, dir, "loop.gif")

	var copiedSVG image.Image
	ctrl := NewController(Deps{
		InitialPaths: []string{svgPath},
		CopyImage: func(img image.Image) error {
			copiedSVG = img
			return nil
		},
	})
	defer ctrl.Cleanup()

	tt := ui.NewTester(ctrl.Render, 1120, 760)
	defer tt.Close()
	waitLoaded(t, ctrl, tt, "vector.svg")
	if !tt.HasText("vector.svg") || !tt.HasText("SVG") || !tt.HasText("200×100") {
		t.Fatalf("expected SVG metadata rendered, got %q", tt.Texts())
	}

	// Verify SVG raster export via SVG.Image works for Copy / Save As!
	ctrl.copyCurrentImage()
	if copiedSVG == nil || copiedSVG.Bounds().Dx() != 200 || copiedSVG.Bounds().Dy() != 100 {
		t.Fatalf("expected SVG.Image rasterization (200x100) for copy/export, got %v", copiedSVG)
	}

	// Switch to animated GIF and verify frame renders & advances cleanly
	ctrl.OpenPaths([]string{gifPath})
	waitLoaded(t, ctrl, tt, "loop.gif")
	if !tt.HasText("loop.gif") || !tt.HasText("GIF") {
		t.Fatalf("expected GIF metadata rendered, got %q", tt.Texts())
	}
	if !ctrl.currentImage().IsAnimated() {
		t.Fatal("expected animated GIF")
	}
	tt.Advance(150 * time.Millisecond)
	tt.Frame()

	assertZeroReactiveIssues(t, tt)
}

func TestViewerFilmstripNavigationToggleAndWheelScroll(t *testing.T) {
	ui.TakeTurn(t)
	dir := t.TempDir()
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
	defer tt.Close()
	waitLoaded(t, ctrl, tt, names[0])

	if !ctrl.showThumbnails || !ctrl.filmstripVisible() {
		t.Fatalf("expected filmstrip enabled by default for multi-image directory")
	}

	label0 := imageviewer.MiddleTruncateFilename(names[0], 10)
	label1 := imageviewer.MiddleTruncateFilename(names[1], 10)
	labelShort := imageviewer.MiddleTruncateFilename(names[3], 10)
	for _, want := range []string{label0, label1, labelShort, "缩略图"} {
		if !tt.HasText(want) {
			t.Fatalf("expected filmstrip label %q in UI texts; got %q", want, tt.Texts())
		}
	}
	assertNoFrameworkLeaks(t, tt.Texts())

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

	// Clicking the second thumbnail tile switches to that image.
	if err := tt.Click(label1); err != nil {
		t.Fatalf("click second thumbnail tile %q: %v", label1, err)
	}
	waitLoaded(t, ctrl, tt, names[1])
	if !tt.HasText("2 / 20") {
		t.Fatalf("expected index badge '2 / 20', got %q", tt.Texts())
	}

	// Vertical mouse wheel over the filmstrip scrolls horizontally and MUST NOT zoom the main canvas!
	if b := ctrl.thumbStripEl.Bounds(); b.W > 0 {
		ctrl.thumbStripRect = b
	}
	if ctrl.thumbStripRect.W <= 0 || ctrl.thumbStripRect.H <= 0 {
		t.Fatalf("expected non-empty thumbStripRect, got %+v", ctrl.thumbStripRect)
	}
	if ctrl.thumbScroll.MaxX() <= 0 {
		t.Fatalf("expected overflowing filmstrip MaxX > 0, got %v", ctrl.thumbScroll.MaxX())
	}
	beforeScrollX := ctrl.thumbScroll.X()
	beforeZoom := ctrl.effectiveZoom(ctrl.canvasRect, ctrl.currentImage())
	stripMid := ui.Point{
		X: ctrl.thumbStripRect.X + ctrl.thumbStripRect.W*0.5,
		Y: ctrl.thumbStripRect.Y + ctrl.thumbStripRect.H*0.5,
	}

	tt.Scroll(stripMid, 0, 220)
	tt.Frame()

	if ctrl.thumbScroll.X() <= beforeScrollX {
		t.Fatalf("expected vertical wheel over filmstrip to scroll horizontally: before=%v after=%v maxX=%v", beforeScrollX, ctrl.thumbScroll.X(), ctrl.thumbScroll.MaxX())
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

	assertZeroReactiveIssues(t, tt)
}

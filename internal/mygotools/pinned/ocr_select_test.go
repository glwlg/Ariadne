package pinned

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fancun/internal/ocr"
	"fancun/internal/pinnedimage"

	"github.com/egoist/mygo/ui"
)

func makeSolidWhiteDataURL(t *testing.T, w, h int) (string, string) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	path := filepath.Join(t.TempDir(), "pin.png")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), path
}

func TestOCRLineLayoutSortingAndMultiLineSelection(t *testing.T) {
	// Intentionally pass lines out of reading order, including two segments on row 1.
	raw := []ocr.Line{
		{Text: "第二行内容", Rect: ocr.Rect{X: 20, Y: 100, Width: 200, Height: 30}},
		{Text: "World", Rect: ocr.Rect{X: 160, Y: 22, Width: 100, Height: 28}},
		{Text: "Hello", Rect: ocr.Rect{X: 20, Y: 20, Width: 100, Height: 30}},
	}
	layouts := buildOCRLineLayouts(raw, 400, 200)
	if len(layouts) != 3 {
		t.Fatalf("expected 3 layouts, got %d", len(layouts))
	}
	if layouts[0].Text != "Hello" || layouts[1].Text != "World" || !layouts[1].SameRow || layouts[2].Text != "第二行内容" || layouts[2].SameRow {
		t.Fatalf("unexpected reading order / SameRow flags: %+v", layouts)
	}

	// Select across same-row segments ("llo World") -> joined by space.
	sameRowSel := ocrSelection{Active: true, AnchorLine: 0, AnchorChar: 2, FocusLine: 1, FocusChar: 5}
	if got := sameRowSel.selectedText(layouts); got != "llo World" {
		t.Fatalf("expected %q, got %q", "llo World", got)
	}

	// Backward drag across row boundary (row 2 -> row 0) -> joined by newline between rows.
	backSel := ocrSelection{Active: true, AnchorLine: 2, AnchorChar: 3, FocusLine: 0, FocusChar: 0}
	if got := backSel.selectedText(layouts); got != "Hello World\n第二行" {
		t.Fatalf("expected %q, got %q", "Hello World\n第二行", got)
	}

	rects := backSel.highlightRects(layouts)
	if len(rects) != 3 {
		t.Fatalf("expected 3 highlight rects, got %d", len(rects))
	}
	// Last line has 5 CJK runes of equal weight, so first 3 runes span 60% of line width.
	wantW := layouts[2].Rect.W * 0.6
	if diff := rects[2].W - wantW; diff < -0.01 || diff > 0.01 {
		t.Fatalf("expected 60%% width %.4f for 3/5 CJK chars, got %.4f", wantW, rects[2].W)
	}
}

func TestPinnedInPlaceOCRSelectionInteractionAndRendering(t *testing.T) {
	dataURL, imgPath := makeSolidWhiteDataURL(t, 400, 200)
	pin := pinnedimage.PinnedImage{
		ID:        "pin-ocr-select",
		ImagePath: imgPath,
		DataURL:   dataURL,
		Width:     400,
		Height:    200,
		CanOCR:    true,
	}

	var copied []string
	ocrSvc := ocr.NewService(nil, nil)
	ocr.RegisterAIClient(ocrSvc, fakePinOCRClient{
		res: ocr.AIResult{
			Provider: "vision:ppocrv6-medium-ocr",
			Text:     "Fancun 贴图\n直接划选文字",
			Lines: []ocr.Line{
				{Text: "Fancun 贴图", Rect: ocr.Rect{X: 100, Y: 50, Width: 200, Height: 40}},
				{Text: "直接划选文字", Rect: ocr.Rect{X: 100, Y: 120, Width: 200, Height: 40}},
			},
		},
	})
	ocrSvc.ApplyAIOCRPolicy(ocr.AIOCRPolicy{
		Enabled:  true,
		Provider: "openai-compatible",
		BaseURL:  "http://127.0.0.1:18000/v1",
		Model:    "ppocrv6-medium-ocr",
	})

	metrics := monitorMetrics{
		Scale:   1.0,
		Monitor: physRect{Width: 1920, Height: 1080},
		Work:    physRect{Width: 1920, Height: 1040},
	}
	c := newControllerWithMetrics(Deps{
		OCR: ocrSvc,
		CopyText: func(s string) bool {
			copied = append(copied, s)
			return true
		},
	}, pin, metrics)
	c.shadowEnabled = false // 1:1 client coordinates = image coordinates (400x200)

	c.runOCR()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := c.menuState()
		if !st.OCRRunning && st.HasOCRLines {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	ms := c.menuState()
	if !ms.HasOCRLines || !ms.OCROverlayActive || ms.OCRDrawerOpen {
		t.Fatalf("expected in-place OCR overlay active without forcing drawer open, got %+v", ms)
	}

	// Hover detection: empty area vs line 0.
	if c.ocrHoverAt(10, 10, 400, 200) || c.isHoveringOCRLine() {
		t.Fatal("expected empty top-left corner not to hit any OCR line")
	}
	if !c.ocrHoverAt(150, 70, 400, 200) || !c.isHoveringOCRLine() {
		t.Fatal("expected hover on line 0 at (150,70)")
	}

	// Drag across line 1 ("直接划选文字") from left edge to center -> selects first 3 chars ("直接划").
	if !c.beginOCRSelect(102, 140, 400, 200) {
		t.Fatal("expected beginOCRSelect to succeed on line 1")
	}
	c.updateOCRSelect(200, 140, 400, 200)
	if got := c.selectedOCRText(); got != "直接划" {
		t.Fatalf("expected selected text %q, got %q", "直接划", got)
	}
	if !c.menuState().HasOCRSelection {
		t.Fatal("expected menuState().HasOCRSelection=true")
	}

	// Render frame via headless MyGo tester and verify the blue highlight actually paints
	// inside the selected half of line 1, while empty image background remains pure white.
	tt := ui.NewTester(c.render, 400, 200)
	tt.Frame()
	img := tt.Image()
	bgPx := img.RGBAAt(15, 15)
	if bgPx.R != 255 || bgPx.G != 255 || bgPx.B != 255 {
		t.Fatalf("expected untouched white background at (15,15), got %+v", bgPx)
	}
	selPx := img.RGBAAt(140, 140)
	if !(selPx.B > selPx.R+25) {
		t.Fatalf("expected visible blue selection highlight at (140,140), got %+v", selPx)
	}

	// Ctrl+C copies ONLY the selected substring, not the full OCR text or image!
	c.handleCopyShortcut()
	if len(copied) == 0 || copied[len(copied)-1] != "直接划" {
		t.Fatalf("expected Ctrl+C to copy selected substring %q, got %q", "直接划", copied)
	}

	// First Escape clears selection without closing the pin.
	if !c.handleEscapeShortcut() {
		t.Fatal("expected first Escape to clear selection and consume event")
	}
	if c.hasOCRSelection() || c.closed.Load() {
		t.Fatal("expected selection cleared and pin still open after first Escape")
	}

	// Double-click on line 0 selects entire line 0.
	if !c.selectOCRLineAt(180, 70, 400, 200) {
		t.Fatal("expected selectOCRLineAt to select line 0")
	}
	if got := c.selectedOCRText(); got != "Fancun 贴图" {
		t.Fatalf("expected full line 0 selected, got %q", got)
	}

	// Ctrl+A selects all OCR text across all lines.
	if !c.selectAllOCR() {
		t.Fatal("expected selectAllOCR to succeed")
	}
	if got := c.selectedOCRText(); got != "Fancun 贴图\n直接划选文字" {
		t.Fatalf("expected all OCR text selected, got %q", got)
	}

	// Toggling overlay OFF clears selection and disables line hit-testing.
	c.toggleOCROverlay()
	if c.menuState().OCROverlayActive || c.hasOCRSelection() || c.isPointOnOCRLine(150, 70, 400, 200) {
		t.Fatal("expected OCR overlay off to clear selection and disable line hit-testing")
	}
}

func TestPinnedOCRFallsBackToSelectableDrawerWithoutGeometry(t *testing.T) {
	dataURL, imgPath := makeSolidWhiteDataURL(t, 320, 180)
	pin := pinnedimage.PinnedImage{
		ID:        "pin-ocr-fallback",
		ImagePath: imgPath,
		DataURL:   dataURL,
		Width:     320,
		Height:    180,
		CanOCR:    true,
	}

	ocrSvc := ocr.NewService(nil, nil)
	ocr.RegisterAIClient(ocrSvc, fakePinOCRClient{
		res: ocr.AIResult{
			Provider: "vision:generic-vl",
			Text:     "纯文本无坐标结果",
			Lines:    []ocr.Line{{Text: "纯文本无坐标结果"}},
		},
	})
	ocrSvc.ApplyAIOCRPolicy(ocr.AIOCRPolicy{
		Enabled:  true,
		Provider: "openai-compatible",
		BaseURL:  "http://127.0.0.1:18000/v1",
		Model:    "generic-vl",
	})

	c := newController(Deps{
		OCR:      ocrSvc,
		CopyText: func(string) bool { return true },
	}, pin)
	host := &fakeNativeHost{scale: 1.0}
	c.host = host
	c.placeInitialNativeWindow()

	c.runOCR()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := c.menuState()
		if !st.OCRRunning && st.HasOCRText {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	ms := c.menuState()
	if ms.HasOCRLines || ms.OCROverlayActive {
		t.Fatalf("expected no in-place overlay when OCR has no bounding boxes, got %+v", ms)
	}
	if !ms.OCRDrawerOpen {
		t.Fatalf("expected selectable OCR drawer to auto-open when OCR has no bounding boxes, got %+v", ms)
	}
}

type fakePinOCRClient struct {
	res ocr.AIResult
	err error
}

func (f fakePinOCRClient) RecognizeImageOCR(_ context.Context, _ ocr.AIOCRJob) (ocr.AIResult, error) {
	return f.res, f.err
}

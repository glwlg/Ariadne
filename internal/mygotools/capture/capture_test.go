package captureui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"
	"time"

	"fancun/internal/capturehistory"

	"github.com/egoist/mygo/ui"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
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
	return buf.Bytes()
}

func newTestCaptureService(t *testing.T) *capturehistory.Service {
	t.Helper()
	dir := t.TempDir()
	return capturehistory.NewServiceWithPaths(
		filepath.Join(dir, "capture_history.json"),
		filepath.Join(dir, "images"),
	)
}

func TestNewViewReturnsContractAndCleanup(t *testing.T) {
	svc := newTestCaptureService(t)
	defer svc.Flush()

	content, bindWindow, refresh, cleanup := NewView(Deps{Capture: svc})
	if content == nil {
		t.Fatal("expected non-nil mygo.Content")
	}
	if bindWindow == nil {
		t.Fatal("expected non-nil bindWindow func")
	}
	if refresh == nil {
		t.Fatal("expected non-nil refresh func")
	}
	if cleanup == nil {
		t.Fatal("expected non-nil cleanup func")
	}
	bindWindow(nil)
	refresh()
	cleanup()
	// Idempotent second cleanup must not panic.
	cleanup()
}

func TestControllerFilterTagSourcePreviewAndTwoStepConfirm(t *testing.T) {
	svc := newTestCaptureService(t)
	defer svc.Flush()

	png1 := makeTestPNG(t, 40, 30)
	png2 := makeTestPNG(t, 80, 60)
	st1 := svc.AddPNG(png1, 40, 30, "manual", "", []string{"design"})
	if len(st1.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(st1.Entries))
	}
	id1 := st1.Entries[0].ID
	st2 := svc.AddPNG(png2, 80, 60, "region", "", []string{"bug"})
	if len(st2.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(st2.Entries))
	}
	svc.TogglePin(id1)

	var copied string
	var opened []string
	var overlayCalls int
	c := newController(Deps{
		Capture: svc,
		OpenCaptureOverlay: func() bool {
			overlayCalls++
			return true
		},
		CopyText: func(s string) bool {
			copied = s
			return true
		},
		OpenPath: func(p string) {
			opened = append(opened, p)
		},
	})
	defer c.cleanup()

	c.Refresh()
	snap := c.snapshot()
	if len(snap.entries) != 2 {
		t.Fatalf("expected 2 entries in all filter, got %d", len(snap.entries))
	}
	if snap.selected.ID == "" {
		t.Fatal("expected first entry auto-selected")
	}

	// Filter by pinned
	c.setFilter(filterPinned)
	snap = c.snapshot()
	if len(snap.entries) != 1 || snap.entries[0].ID != id1 {
		t.Fatalf("expected 1 pinned entry %q, got %+v", id1, snap.entries)
	}

	// Copy path, open file, and open directory callbacks
	c.copySelectedPath()
	if copied == "" {
		t.Fatal("expected CopyText to receive image path")
	}
	c.openSelectedPath()
	c.openSelectedDir()
	if len(opened) != 2 {
		t.Fatalf("expected 2 OpenPath calls (file + dir), got %d", len(opened))
	}
	if opened[1] != filepath.Dir(opened[0]) {
		t.Fatalf("expected second OpenPath call to be parent dir %q, got %q", filepath.Dir(opened[0]), opened[1])
	}

	// Filter by source & tag
	c.setFilter(filterAll)
	c.setTagSourceFilter("source:region")
	if got := len(c.snapshot().entries); got != 1 {
		t.Fatalf("expected 1 entry for source:region, got %d", got)
	}
	c.setTagSourceFilter("tag:40x30")
	if got := len(c.snapshot().entries); got != 1 || c.snapshot().entries[0].ID != id1 {
		t.Fatalf("expected 1 entry for tag:40x30, got %+v", c.snapshot().entries)
	}
	c.setTagSourceFilter("")

	// Trigger overlay callback
	c.triggerNewCapture()
	if overlayCalls != 1 {
		t.Fatalf("expected 1 overlay call, got %d", overlayCalls)
	}

	// Async preview load should populate bitmap and cache
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c.snapshot().previewBmp != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if c.snapshot().previewBmp == nil {
		t.Fatal("expected async preview bitmap to be decoded")
	}
	selID := c.snapshot().selected.ID
	if bmp, ok := c.bitmaps.Get(selID); !ok || bmp == nil {
		t.Fatalf("expected preview bitmap cached for %q", selID)
	}

	// Two-step confirm for ClearUnpinned
	c.handleClearUnpinnedClick()
	if !c.snapshot().clearArmed {
		t.Fatal("expected clearArmed after first click")
	}
	if len(svc.List("", 10)) != 2 {
		t.Fatal("first click must not delete entries")
	}
	c.handleClearUnpinnedClick()
	if len(svc.List("", 10)) != 1 {
		t.Fatalf("second click should remove unpinned entry, remaining=%d", len(svc.List("", 10)))
	}
	if c.snapshot().clearArmed {
		t.Fatal("expected clearArmed reset after confirmation")
	}

	// Two-step confirm for Delete selected entry
	c.handleDeleteSelectedClick()
	if c.snapshot().deleteArmedID == "" {
		t.Fatal("expected deleteArmedID set after first click")
	}
	if len(svc.List("", 10)) != 1 {
		t.Fatal("first delete click must not remove entry")
	}
	c.handleDeleteSelectedClick()
	if len(svc.List("", 10)) != 0 {
		t.Fatalf("second delete click should remove entry, remaining=%d", len(svc.List("", 10)))
	}

	// Cleanup must clear bitmap cache
	c.cleanup()
	if _, ok := c.bitmaps.Get(selID); ok {
		t.Fatal("expected cleanup() to clear BitmapCache")
	}
}

func TestHeadlessRenderEmptyAndPopulated(t *testing.T) {
	svc := newTestCaptureService(t)
	defer svc.Flush()

	var overlayCalls int
	c := newController(Deps{
		Capture: svc,
		OpenCaptureOverlay: func() bool {
			overlayCalls++
			return true
		},
		OpenPath: func(string) {},
	})
	defer c.cleanup()
	c.Refresh()

	// Empty state render
	tt := ui.NewTester(c.render, 980, 680)
	if !tt.HasText("截图历史") || !tt.HasText("新建截图") || !tt.HasText("没有匹配的截图记录") {
		t.Fatalf("expected empty capture view texts, got %q", tt.Texts())
	}

	// Click "新建截图" button via headless tester
	if err := tt.Click("新建截图"); err != nil {
		t.Fatalf("click 新建截图: %v", err)
	}
	tt.Frame()
	if overlayCalls != 1 {
		t.Fatalf("expected overlayCalls=1, got %d", overlayCalls)
	}
	if !tt.HasText("已启动区域截图") {
		t.Fatalf("expected floating toast text after capture click, got %q", tt.Texts())
	}

	// Add an entry and re-render populated detail pane + OCR/QR result boxes
	st := svc.AddPNG(makeTestPNG(t, 64, 48), 64, 48, "manual", "", []string{"doc"})
	if len(st.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(st.Entries))
	}
	c.Refresh()
	c.mu.Lock()
	c.showOCRPanel = true
	c.ocrMeta = "local · 12ms"
	c.ocrText = "Hello OCR"
	c.hasOCRText = true
	c.showQRPanel = true
	c.qrMeta = "QR_CODE"
	c.qrText = "https://example.com"
	c.hasQRText = true
	c.mu.Unlock()
	tt.Frame()

	for _, want := range []string{"截图总数", "1 张", "贴图", "复制图片", "OCR 识别", "二维码识别", "OCR 识别结果", "截图信息"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in rendered capture view, got %q", want, tt.Texts())
		}
	}

	// Verify right-pane action button has real visible area and responds to click
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除 in detail pane: %v", err)
	}
	tt.Frame()
	if !tt.HasText("确认删除") {
		t.Fatalf("expected two-step delete confirm button after click, got %q", tt.Texts())
	}
}

package capture

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"
	"time"

	"fancun/internal/capturehistory"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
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

func TestNewContentReturnsContentAndRefresh(t *testing.T) {
	svc := newTestCaptureService(t)
	defer svc.Flush()

	content, refresh := NewContent(Deps{Capture: svc})
	if content == nil {
		t.Fatal("expected non-nil application.Content")
	}
	if refresh == nil {
		t.Fatal("expected non-nil refresh func")
	}
	refresh()
}

func TestControllerFilterPinAndTwoStepClear(t *testing.T) {
	svc := newTestCaptureService(t)
	defer svc.Flush()

	png1 := makeTestPNG(t, 40, 30)
	png2 := makeTestPNG(t, 80, 60)
	st1 := svc.AddPNG(png1, 40, 30, "manual", "", nil)
	if len(st1.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(st1.Entries))
	}
	id1 := st1.Entries[0].ID
	st2 := svc.AddPNG(png2, 80, 60, "region", "", nil)
	if len(st2.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(st2.Entries))
	}
	svc.TogglePin(id1)

	var copied string
	var opened string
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
			opened = p
		},
	})
	defer c.close()

	// Build widget tree to ensure no panics and valid root element.
	root := c.buildTree()
	if root.Widget == nil {
		t.Fatal("expected non-nil root widget")
	}

	c.Refresh()
	if got := len(c.entriesProp.Get()); got != 2 {
		t.Fatalf("expected 2 entries in all filter, got %d", got)
	}
	if !c.hasSelectedProp.Get() {
		t.Fatal("expected first entry auto-selected")
	}

	// Switch to pinned filter
	c.setFilter(filterPinned)
	if got := len(c.entriesProp.Get()); got != 1 {
		t.Fatalf("expected 1 pinned entry, got %d", got)
	}
	if c.filterPinnedVarProp.Get() != fluidui.Default || c.filterAllVarProp.Get() != fluidui.Outline {
		t.Fatalf("unexpected filter variants: all=%s pinned=%s", c.filterAllVarProp.Get(), c.filterPinnedVarProp.Get())
	}

	// Copy path & open path callbacks
	c.copySelectedPath()
	if copied == "" {
		t.Fatal("expected CopyText to receive image path")
	}
	c.openSelectedPath()
	if opened == "" {
		t.Fatal("expected OpenPath to receive image path")
	}

	// Trigger overlay callback
	c.triggerNewCapture()
	if overlayCalls != 1 {
		t.Fatalf("expected 1 overlay call, got %d", overlayCalls)
	}

	// Async preview load should populate bitmap
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c.previewBmpProp.Get() != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if c.previewBmpProp.Get() == nil {
		t.Fatal("expected async preview bitmap to be decoded")
	}

	// 2-step confirm for ClearUnpinned
	c.setFilter(filterAll)
	c.handleClearUnpinnedClick()
	if c.clearBtnLabelProp.Get() != "确认清理" || c.clearBtnVariantProp.Get() != fluidui.Destructive {
		t.Fatalf("expected clear button armed, got label=%q variant=%q", c.clearBtnLabelProp.Get(), c.clearBtnVariantProp.Get())
	}
	if len(svc.List("", 10)) != 2 {
		t.Fatal("first click must not delete entries")
	}

	c.handleClearUnpinnedClick()
	if len(svc.List("", 10)) != 1 {
		t.Fatalf("second click should remove unpinned entry, remaining=%d", len(svc.List("", 10)))
	}
	if c.clearBtnLabelProp.Get() != "清理未置顶" || c.clearBtnVariantProp.Get() != fluidui.Outline {
		t.Fatalf("expected clear button reset, got label=%q variant=%q", c.clearBtnLabelProp.Get(), c.clearBtnVariantProp.Get())
	}
}

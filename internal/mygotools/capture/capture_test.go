package captureui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fancun/internal/capturehistory"
	"fancun/internal/imageindex"
	"fancun/internal/ocr"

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

type fakeOCRForIndex struct {
	textByID map[string]string
}

func (f fakeOCRForIndex) RecognizeCapture(captureID string) ocr.Result {
	return ocr.Result{OK: true, Provider: "test-ocr", Text: f.textByID[captureID]}
}

func (f fakeOCRForIndex) RecognizeClipboardImage(string) ocr.Result {
	return ocr.Result{OK: false}
}

func (f fakeOCRForIndex) Status() ocr.Status {
	return ocr.Status{Available: true, Provider: "test-ocr"}
}

func TestNewViewReturnsContractAndObserverCleanup(t *testing.T) {
	ui.TakeTurn(t)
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
	// Idempotent second cleanup must not panic, and subsequent capture adds must not panic.
	cleanup()
	svc.AddPNG(makeTestPNG(t, 16, 16), 16, 16, "after-cleanup", "", nil)
}

func TestControllerFilterTagSourcePreviewOCRSearchAndBatchExport(t *testing.T) {
	ui.TakeTurn(t)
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
	id2 := st2.Entries[0].ID
	svc.TogglePin(id1)

	// Index OCR text for entry 2 to verify Capture History OCR search integration.
	idxPath := filepath.Join(t.TempDir(), "image_index.json")
	imgIdx := imageindex.NewServiceWithPath(idxPath, svc, nil, fakeOCRForIndex{
		textByID: map[string]string{
			id2: "季度财务报表汇总 QuarterlyRevenue",
		},
	})
	idxEntry := imgIdx.IndexCapture(id2, true)
	if !idxEntry.OK {
		t.Fatalf("expected IndexCapture to succeed, got %+v", idxEntry)
	}

	var copied string
	var opened []string
	var overlayCalls int
	c := newController(Deps{
		Capture:    svc,
		ImageIndex: imgIdx,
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

	// Search by OCR text inside screenshot via ImageIndex!
	c.setQuery("QuarterlyRevenue")
	snap = c.snapshot()
	if len(snap.entries) != 1 || snap.entries[0].ID != id2 {
		t.Fatalf("expected OCR search to match entry %q, got %+v", id2, snap.entries)
	}
	if !c.isOCRMatched(id2) {
		t.Fatalf("expected isOCRMatched(%q)=true", id2)
	}
	c.setQuery("")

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

	// Batch export to temp directory
	exportDir := filepath.Join(t.TempDir(), "exported")
	exported, failed := c.exportEntriesToDir([]string{id1, id2}, exportDir)
	if exported != 2 || failed != 0 {
		t.Fatalf("expected 2 exported 0 failed, got %d/%d", exported, failed)
	}
	dirEntries, err := os.ReadDir(exportDir)
	if err != nil || len(dirEntries) != 2 {
		t.Fatalf("expected 2 exported files on disk, err=%v count=%d", err, len(dirEntries))
	}

	// Trigger overlay callback
	c.triggerNewCapture()
	if overlayCalls != 1 {
		t.Fatalf("expected 1 overlay call, got %d", overlayCalls)
	}

	// Async direct-disk preview load should populate bitmap and cache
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

	// Cleanup must clear bitmap caches
	c.cleanup()
	if _, ok := c.bitmaps.Get(selID); ok {
		t.Fatal("expected cleanup() to clear BitmapCache")
	}
}

func TestHeadlessRenderGridListMultiSelectAndZeroReactiveIssues(t *testing.T) {
	ui.TakeTurn(t)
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
	tt := ui.NewTester(c.buildView, 1080, 720)
	defer tt.Close()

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

	// Add an entry and re-render populated GridView + detail pane + OCR/QR result boxes
	st := svc.AddPNG(makeTestPNG(t, 64, 48), 64, 48, "manual", "", []string{"doc"})
	if len(st.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(st.Entries))
	}
	c.Refresh()
	tt.Frame()

	c.runOnUI(func() {
		c.showOCRPanelSig.Set(true)
		c.ocrMetaSig.Set("local · 12ms")
		c.ocrTextSig.Set("Hello OCR")
		c.hasOCRTextSig.Set(true)
		c.showQRPanelSig.Set(true)
		c.qrMetaSig.Set("QR_CODE")
		c.qrTextSig.Set("https://example.com")
		c.hasQRTextSig.Set(true)
	})
	tt.Frame()

	for _, want := range []string{"截图总数", "1 张", "贴图", "复制图片", "OCR 识别", "二维码识别", "OCR 识别结果", "截图信息"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in rendered capture view, got %q", want, tt.Texts())
		}
	}

	// Toggle to List view and Multi-Select mode
	if err := tt.Click("列表"); err != nil {
		t.Fatalf("click 列表: %v", err)
	}
	tt.Frame()
	if err := tt.Click("多选"); err != nil {
		t.Fatalf("click 多选: %v", err)
	}
	tt.Frame()
	if !tt.HasText("批量删除") || !tt.HasText("全选") {
		t.Fatalf("expected multi-select batch action bar, got %q", tt.Texts())
	}

	// Select all and exit multi-select
	if err := tt.Click("全选"); err != nil {
		t.Fatalf("click 全选: %v", err)
	}
	tt.Frame()
	if c.checkedIDs.PeekLen() != 1 {
		t.Fatalf("expected 1 checked ID after 全选, got %d", c.checkedIDs.PeekLen())
	}
	if err := tt.Click("完成"); err != nil {
		t.Fatalf("click 完成: %v", err)
	}
	tt.Frame()

	// Verify right-pane action button responds to two-step delete click
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click 删除 in detail pane: %v", err)
	}
	tt.Frame()
	if !tt.HasText("确认删除") {
		t.Fatalf("expected two-step delete confirm button after click, got %q", tt.Texts())
	}

	assertZeroReactiveIssues(t, tt)
}

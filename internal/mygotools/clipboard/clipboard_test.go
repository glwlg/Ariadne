package clipboardui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"
	"time"

	"fancun/internal/clipboardhistory"

	"github.com/egoist/mygo/ui"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 15, G: 23, B: 42, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func newTestClipboardService(t *testing.T) *clipboardhistory.Service {
	t.Helper()
	dir := t.TempDir()
	return clipboardhistory.NewServiceWithPaths(
		filepath.Join(dir, "clipboard_history.json"),
		filepath.Join(dir, "images"),
	)
}

func TestNewViewReturnsContractAndCleanup(t *testing.T) {
	svc := newTestClipboardService(t)
	defer svc.StopWatcher()

	content, bindWindow, refresh, cleanup := NewView(Deps{Clipboard: svc})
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

func TestControllerKindFiltersCopyPreviewAndTwoStepConfirm(t *testing.T) {
	svc := newTestClipboardService(t)
	defer svc.StopWatcher()

	stText := svc.AddText("{\n  \"hello\": \"world\"\n}", "manual")
	if len(stText.Entries) != 1 {
		t.Fatalf("expected 1 text entry, got %d", len(stText.Entries))
	}
	textID := stText.Entries[0].ID

	stImg := svc.AddPNG(makeTestPNG(t, 48, 32), "manual")
	if len(stImg.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(stImg.Entries))
	}
	imgID := stImg.Entries[0].ID
	if imgID == textID {
		imgID = stImg.Entries[1].ID
	}
	svc.TogglePin(textID)

	var copiedText string
	c := newController(Deps{
		Clipboard: svc,
		CopyText: func(s string) bool {
			copiedText = s
			return true
		},
	})
	defer c.cleanup()

	c.Refresh()
	if got := len(c.snapshot().entries); got != 2 {
		t.Fatalf("expected 2 entries in all filter, got %d", got)
	}

	// Single-line collapsed title check for multiline text
	for _, e := range c.snapshot().entries {
		if e.ID == textID {
			title := entryTitle(e)
			if title == "" || title == e.Text {
				t.Fatalf("expected single-line collapsed title, got %q", title)
			}
		}
	}

	// Filter: text
	c.setKindFilter(kindText)
	snap := c.snapshot()
	if len(snap.entries) != 1 || snap.selected.ID != textID {
		t.Fatalf("expected 1 text entry %q, got %+v", textID, snap.entries)
	}
	if snap.selected.Text != "{\n  \"hello\": \"world\"\n}" {
		t.Fatalf("unexpected selected text: %q", snap.selected.Text)
	}

	c.copySelected()
	if copiedText != "{\n  \"hello\": \"world\"\n}" {
		t.Fatalf("expected copied text, got %q", copiedText)
	}

	// Filter: image + async bitmap preview
	c.setKindFilter(kindImage)
	snap = c.snapshot()
	if len(snap.entries) != 1 || snap.selected.Type != clipboardhistory.EntryImage {
		t.Fatalf("expected 1 image entry, got %+v", snap.entries)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c.snapshot().previewBmp != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if c.snapshot().previewBmp == nil {
		t.Fatal("expected async image preview bitmap to load")
	}
	if bmp, ok := c.bitmaps.Get(snap.selected.ID); !ok || bmp == nil {
		t.Fatalf("expected image preview cached in BitmapCache for %q", snap.selected.ID)
	}

	// Filter: pinned
	c.setKindFilter(kindPinned)
	snap = c.snapshot()
	if len(snap.entries) != 1 || snap.entries[0].ID != textID {
		t.Fatalf("expected pinned entry %q, got %+v", textID, snap.entries)
	}

	// Two-step confirm for ClearUnpinned ("清空历史")
	c.setKindFilter(kindAll)
	c.handleClearUnpinnedClick()
	if !c.snapshot().clearArmed {
		t.Fatal("expected clearArmed after first click")
	}
	if len(svc.List("", 10)) != 2 {
		t.Fatal("first click must not delete entries")
	}
	c.handleClearUnpinnedClick()
	if len(svc.List("", 10)) != 1 {
		t.Fatalf("second click should keep only pinned entry, got %d", len(svc.List("", 10)))
	}
	if c.snapshot().clearArmed {
		t.Fatal("expected clearArmed reset after second click")
	}

	// Two-step confirm for Delete selected entry
	c.handleDeleteSelectedClick()
	if c.snapshot().deleteArmedID == "" {
		t.Fatal("expected deleteArmedID set after first click")
	}
	c.handleDeleteSelectedClick()
	if len(svc.List("", 10)) != 0 {
		t.Fatalf("second delete click should remove remaining entry, got %d", len(svc.List("", 10)))
	}

	// Cleanup must clear bitmap cache
	c.cleanup()
	if _, ok := c.bitmaps.Get(imgID); ok {
		t.Fatal("expected cleanup() to clear BitmapCache")
	}
}

func TestHeadlessRenderAndInteractions(t *testing.T) {
	svc := newTestClipboardService(t)
	defer svc.StopWatcher()

	stText := svc.AddText("line one\nline two", "manual")
	textID := stText.Entries[0].ID
	svc.TogglePin(textID)
	svc.AddPNG(makeTestPNG(t, 64, 48), "manual")

	var copied string
	c := newController(Deps{
		Clipboard: svc,
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	})
	defer c.cleanup()
	c.Refresh()

	tt := ui.NewTester(c.render, 980, 680)
	for _, want := range []string{"剪贴板历史", "采集当前剪贴板", "清空历史", "刷新", "记录总数", "2 条", "全部", "文本", "图片", "置顶"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in rendered clipboard view, got %q", want, tt.Texts())
		}
	}

	// Click "文本" segmented filter
	if err := tt.Click("文本"); err != nil {
		t.Fatalf("click 文本 filter: %v", err)
	}
	tt.Frame()
	if got := c.snapshot().kindFilter; got != kindText {
		t.Fatalf("expected kindFilter=%q after clicking 文本, got %q", kindText, got)
	}
	if !tt.HasText("完整文本内容") || !tt.HasText("复制文本") {
		t.Fatalf("expected text detail pane, got %q", tt.Texts())
	}

	// Click "复制文本"
	if err := tt.Click("复制文本"); err != nil {
		t.Fatalf("click 复制文本: %v", err)
	}
	tt.Frame()
	if copied != "line one\nline two" {
		t.Fatalf("expected copied text, got %q", copied)
	}
	if !tt.HasText("文本已复制到剪贴板") {
		t.Fatalf("expected floating toast after copy, got %q", tt.Texts())
	}

	// Click "图片" segmented filter
	if err := tt.Click("图片"); err != nil {
		t.Fatalf("click 图片 filter: %v", err)
	}
	tt.Frame()
	if got := c.snapshot().kindFilter; got != kindImage {
		t.Fatalf("expected kindFilter=%q after clicking 图片, got %q", kindImage, got)
	}
	for _, want := range []string{"复制图片", "贴图", "OCR 识别", "二维码识别", "记录信息"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in image detail pane, got %q", want, tt.Texts())
		}
	}
}

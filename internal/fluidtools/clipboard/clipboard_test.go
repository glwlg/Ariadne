package clipboard

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"
	"time"

	"fancun/internal/clipboardhistory"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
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

func TestNewContentReturnsContentAndRefresh(t *testing.T) {
	svc := newTestClipboardService(t)
	defer svc.StopWatcher()

	content, refresh := NewContent(Deps{Clipboard: svc})
	if content == nil {
		t.Fatal("expected non-nil application.Content")
	}
	if refresh == nil {
		t.Fatal("expected non-nil refresh func")
	}
	refresh()
}

func TestControllerKindFiltersCopyAndTwoStepClear(t *testing.T) {
	svc := newTestClipboardService(t)
	defer svc.StopWatcher()

	stText := svc.AddText(`{"hello":"world"}`, "manual")
	if len(stText.Entries) != 1 {
		t.Fatalf("expected 1 text entry, got %d", len(stText.Entries))
	}
	textID := stText.Entries[0].ID

	stImg := svc.AddPNG(makeTestPNG(t, 48, 32), "manual")
	if len(stImg.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(stImg.Entries))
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
	defer c.close()

	root := c.buildTree()
	if root.Widget == nil {
		t.Fatal("expected non-nil root widget")
	}

	c.Refresh()
	if got := len(c.entriesProp.Get()); got != 2 {
		t.Fatalf("expected 2 entries in all filter, got %d", got)
	}

	// Filter: text
	c.setKindFilter(kindText)
	if got := len(c.entriesProp.Get()); got != 1 {
		t.Fatalf("expected 1 text entry, got %d", got)
	}
	if !c.isTextProp.Get() || c.isImageProp.Get() {
		t.Fatalf("expected text detail active, got isText=%v isImage=%v", c.isTextProp.Get(), c.isImageProp.Get())
	}
	if c.detailTextProp.Get() != `{"hello":"world"}` {
		t.Fatalf("unexpected detail text: %q", c.detailTextProp.Get())
	}

	c.copySelected()
	if copiedText != `{"hello":"world"}` {
		t.Fatalf("expected copied text, got %q", copiedText)
	}

	// Filter: image
	c.setKindFilter(kindImage)
	if got := len(c.entriesProp.Get()); got != 1 {
		t.Fatalf("expected 1 image entry, got %d", got)
	}
	if !c.isImageProp.Get() || c.isTextProp.Get() {
		t.Fatalf("expected image detail active, got isImage=%v isText=%v", c.isImageProp.Get(), c.isTextProp.Get())
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c.previewBmpProp.Get() != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if c.previewBmpProp.Get() == nil {
		t.Fatal("expected async image preview bitmap to load")
	}

	// Filter: pinned
	c.setKindFilter(kindPinned)
	if got := len(c.entriesProp.Get()); got != 1 || c.entriesProp.Get()[0].ID != textID {
		t.Fatalf("expected pinned entry %q, got %+v", textID, c.entriesProp.Get())
	}

	// 2-step confirm for ClearUnpinned
	c.setKindFilter(kindAll)
	c.handleClearUnpinnedClick()
	if c.clearBtnLabelProp.Get() != "确认清理" || c.clearBtnVariantProp.Get() != fluidui.Destructive {
		t.Fatalf("expected clear armed, got label=%q variant=%q", c.clearBtnLabelProp.Get(), c.clearBtnVariantProp.Get())
	}
	if len(svc.List("", 10)) != 2 {
		t.Fatal("first click must not delete entries")
	}
	c.handleClearUnpinnedClick()
	if len(svc.List("", 10)) != 1 {
		t.Fatalf("second click should keep only pinned entry, got %d", len(svc.List("", 10)))
	}
}

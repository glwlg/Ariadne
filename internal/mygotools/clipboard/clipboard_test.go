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

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if issues := tt.Untracked(); len(issues) > 0 {
		t.Fatalf("unexpected untracked reads: %v", issues)
	}
	if issues := tt.OwnedWrites(); len(issues) > 0 {
		t.Fatalf("unexpected owned writes: %v", issues)
	}
	if issues := tt.DisposedMemos(); len(issues) > 0 {
		t.Fatalf("unexpected disposed memos: %v", issues)
	}
}

func TestNewViewReturnsContractAndCleanupUnregistersHandler(t *testing.T) {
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
	// Mutations after cleanup must not panic or resurrect handler.
	svc.AddText("after cleanup", "test")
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
	if c.previewBuf.Language() == nil || c.previewBuf.Language().Name != "JSON" {
		t.Fatalf("expected JSON syntax language in preview editor, got %#v", c.previewBuf.Language())
	}

	c.copySelected()
	if copiedText != "{\n  \"hello\": \"world\"\n}" {
		t.Fatalf("expected copied text, got %q", copiedText)
	}

	// Filter: image + direct PNG byte bitmap preview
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
		t.Fatal("expected async image preview bitmap to load directly from PNG bytes")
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

	// Cleanup must clear bitmap caches
	c.cleanup()
	if _, ok := c.bitmaps.Get(imgID); ok {
		t.Fatal("expected cleanup() to clear BitmapCache")
	}
}

func TestSyntaxLanguageDetection(t *testing.T) {
	cases := []struct {
		name     string
		entry    clipboardhistory.Entry
		wantName string
	}{
		{"json", clipboardhistory.Entry{ContentType: "json", Text: `{"a":1}`}, "JSON"},
		{"sql", clipboardhistory.Entry{ContentType: "sql", Text: "SELECT * FROM users WHERE id = 1"}, "SQL"},
		{"url", clipboardhistory.Entry{ContentType: "url", Text: "https://example.com/path?k=1#sec"}, "URL"},
		{"go-code", clipboardhistory.Entry{ContentType: "code", Text: "func main() {\n\tprintln(1)\n}"}, "Go"},
		{"command", clipboardhistory.Entry{ContentType: "command", Text: "git status"}, "Shell"},
	}
	for _, tc := range cases {
		lang := syntaxLangForEntry(tc.entry)
		if lang == nil || lang.Name != tc.wantName {
			t.Fatalf("%s: expected language %q, got %#v", tc.name, tc.wantName, lang)
		}
	}
}

func TestHeadlessRenderAndInteractions(t *testing.T) {
	ui.TakeTurn(t)

	svc := newTestClipboardService(t)
	defer svc.StopWatcher()

	stText := svc.AddText("# 标题示例\n\n- **高亮列表项**\n- 第二行内容", "manual")
	textID := stText.Entries[0].ID
	svc.TogglePin(textID)
	stImg := svc.AddPNG(makeTestPNG(t, 64, 48), "manual")
	var imgID string
	for _, e := range stImg.Entries {
		if e.Type == clipboardhistory.EntryImage {
			imgID = e.ID
		}
	}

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

	tt := ui.NewTester(c.buildView, 1020, 700)
	t.Cleanup(tt.Close)
	tt.Frame()

	for _, want := range []string{"剪贴板历史", "采集当前剪贴板", "清空历史", "刷新", "记录总数", "2 条", "全部", "文本", "图片", "置顶"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in rendered clipboard view, got %q", want, tt.Texts())
		}
	}

	// Wait briefly for virtualized list row thumbnail to decode directly from PNG bytes.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := c.thumbCache.Get(imgID); ok {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	tt.Frame()
	if _, ok := c.thumbCache.Get(imgID); !ok {
		t.Fatalf("expected image list thumbnail cached for %q", imgID)
	}

	// Click "文本" segmented filter
	if err := tt.Click("文本"); err != nil {
		t.Fatalf("click 文本 filter: %v", err)
	}
	tt.Frame()
	if got := c.snapshot().kindFilter; got != kindText {
		t.Fatalf("expected kindFilter=%q after clicking 文本, got %q", kindText, got)
	}
	if !tt.HasText("完整文本内容") || !tt.HasText("复制文本") || !tt.HasText("源码") || !tt.HasText("Markdown") {
		t.Fatalf("expected text detail pane with Markdown toggle, got %q", tt.Texts())
	}

	// Toggle Markdown preview mode (ui/markdown.View)
	if err := tt.Click("Markdown"); err != nil {
		t.Fatalf("click Markdown toggle: %v", err)
	}
	tt.Frame()
	if c.previewModeSig.Peek() != previewModeMarkdown {
		t.Fatalf("expected previewModeMarkdown, got %d", c.previewModeSig.Peek())
	}
	if !tt.HasText("标题示例") || !tt.HasText("高亮列表项") {
		t.Fatalf("expected rendered markdown content, got %q", tt.Texts())
	}

	// Switch back to source mode (ui/editor.View)
	if err := tt.Click("源码"); err != nil {
		t.Fatalf("click 源码 toggle: %v", err)
	}
	tt.Frame()

	// Click "复制文本"
	if err := tt.Click("复制文本"); err != nil {
		t.Fatalf("click 复制文本: %v", err)
	}
	tt.Frame()
	if copied != "# 标题示例\n\n- **高亮列表项**\n- 第二行内容" {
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

	// Dark mode & animation advance check
	tt.SetDark(true)
	tt.Advance(50 * time.Millisecond)
	tt.Frame()

	assertNoReactiveIssues(t, tt)
}

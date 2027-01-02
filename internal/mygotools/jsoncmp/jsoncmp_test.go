package jsoncmp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fancun/internal/jsoncompare"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func assertCleanTester(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("expected zero Untracked reads, got: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("expected zero OwnedWrites, got: %v", w)
	}
	if d := tt.DisposedMemos(); len(d) > 0 {
		t.Fatalf("expected zero DisposedMemos, got: %v", d)
	}
}

func TestClassifyKindAndBuildDiffRows(t *testing.T) {
	diffs := []jsoncompare.Difference{
		{Kind: "added", Path: "$.extra", Right: true},
		{Kind: "removed", Path: "$.old", Left: "legacy"},
		{Kind: "changed", Path: "$.name", Left: "a", Right: "b"},
		{Kind: "changed", Path: "$.version", Left: "1.0", Right: json.Number("2")},
	}

	rows := buildDiffRows(diffs)
	if len(rows) != 4 {
		t.Fatalf("expected 4 diff rows, got %d", len(rows))
	}
	if rows[0].Kind != "added" || rows[0].LeftValue != "-" || rows[0].RightValue != "true" {
		t.Fatalf("unexpected added row: %+v", rows[0])
	}
	if rows[1].Kind != "removed" || rows[1].LeftValue != `"legacy"` || rows[1].RightValue != "-" {
		t.Fatalf("unexpected removed row: %+v", rows[1])
	}
	if rows[2].Kind != "changed" || rows[2].LeftValue != `"a"` || rows[2].RightValue != `"b"` {
		t.Fatalf("unexpected changed row: %+v", rows[2])
	}
	if rows[3].Kind != "type" || kindLabel(rows[3].Kind) != "类型" {
		t.Fatalf("expected type diff row, got %+v", rows[3])
	}
}

func TestNewViewAndControllerActions(t *testing.T) {
	ui.TakeTurn(t)

	var copied string
	deps := Deps{
		Compare: jsoncompare.NewService(),
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	}

	content, bindWindow, refresh, cleanup := NewView(deps)
	if content == nil || bindWindow == nil || refresh == nil || cleanup == nil {
		t.Fatal("NewView returned nil callback or content")
	}
	bindWindow(nil)
	refresh()
	cleanup()
	cleanup() // idempotent

	ctrl := newController(deps)
	defer ctrl.cleanup()

	ctrl.setLeftText(`{"b":1,"a":"hello","arr":[2,1]}`, "")
	ctrl.setRightText(`{"a":"world","c":true,"arr":[1,2]}`, "")

	ctrl.compare(true)
	if len(ctrl.diffRowsSig.Peek()) != 5 {
		t.Fatalf("expected 5 differences, got %d: %+v", len(ctrl.diffRowsSig.Peek()), ctrl.diffRowsSig.Peek())
	}

	ctrl.ignoreArrayOrderSig.Set(true)
	ctrl.compare(false)
	if len(ctrl.diffRowsSig.Peek()) != 3 {
		t.Fatalf("expected 3 differences when ignoring array order, got %d: %+v", len(ctrl.diffRowsSig.Peek()), ctrl.diffRowsSig.Peek())
	}

	// Undoable format and minify
	beforeFormat := ctrl.leftText()
	ctrl.formatBoth()
	if !strings.Contains(ctrl.leftText(), "\n") || !strings.Contains(ctrl.rightText(), "\n") {
		t.Fatalf("expected formatted multiline JSON on both sides, got left=%q right=%q", ctrl.leftText(), ctrl.rightText())
	}
	if !ctrl.oldBuf.Undo() {
		t.Fatal("expected formatBoth to be undoable on left buffer")
	}
	if ctrl.leftText() != beforeFormat {
		t.Fatalf("expected undo to restore pre-format left text, got %q want %q", ctrl.leftText(), beforeFormat)
	}
	ctrl.oldBuf.Redo()

	ctrl.minifySide(true)
	if strings.Contains(ctrl.leftText(), "\n") {
		t.Fatalf("expected minified single-line JSON, got %q", ctrl.leftText())
	}

	// Swap
	prevLeft := ctrl.leftText()
	prevRight := ctrl.rightText()
	ctrl.swapSides()
	if ctrl.leftText() != prevRight || ctrl.rightText() != prevLeft {
		t.Fatal("swapSides did not swap left and right JSON")
	}

	// Copy RFC 6902 JSON Patch
	ctrl.copyJSONPatch()
	var ops []map[string]any
	if err := json.Unmarshal([]byte(copied), &ops); err != nil || len(ops) == 0 {
		t.Fatalf("expected valid RFC 6902 JSON Patch copied, got %q (err=%v)", copied, err)
	}

	// Copy summary
	ctrl.copySummary()
	if !strings.Contains(copied, "发现") {
		t.Fatalf("expected diff summary copied, got %q", copied)
	}

	// Clear & loadSample
	ctrl.clearAll()
	if ctrl.leftText() != "" || ctrl.rightText() != "" || len(ctrl.diffRowsSig.Peek()) != 0 {
		t.Fatal("clearAll did not reset state")
	}

	ctrl.loadSample()
	if ctrl.leftText() == "" || len(ctrl.diffRowsSig.Peek()) == 0 {
		t.Fatal("loadSample did not restore sample comparison")
	}

	// Parse error -> gutter marks + persistent error banner
	ctrl.setLeftText("\n\n  {invalid", "")
	ctrl.setRightText(`{}`, "")
	ctrl.compare(true)
	if ctrl.statusBadgeSig.Peek() != "解析失败" {
		t.Fatalf("expected parse failure badge, got %q", ctrl.statusBadgeSig.Peek())
	}
	if !strings.Contains(ctrl.errorBannerSig.Peek(), "第 3 行") {
		t.Fatalf("expected untrimmed line 3 in error banner, got %q", ctrl.errorBannerSig.Peek())
	}
	if len(ctrl.diffState.GutterMarks) == 0 || ctrl.diffState.GutterMarks[0].Line != 2 {
		t.Fatalf("expected gutter mark at 0-based line 2, got %+v", ctrl.diffState.GutterMarks)
	}

	// Duplicate key warning -> warning banner + warning gutter mark
	ctrl.setLeftText("{\n  \"k\": 1,\n  \"k\": 2\n}", "")
	ctrl.setRightText(`{"k": 2}`, "")
	ctrl.compare(false)
	if ctrl.warningCountSig.Peek() != 1 || !strings.Contains(ctrl.warningBannerSig.Peek(), "$.k") {
		t.Fatalf("expected duplicate key warning, count=%d banner=%q", ctrl.warningCountSig.Peek(), ctrl.warningBannerSig.Peek())
	}
	if len(ctrl.diffState.GutterMarks) != 1 || ctrl.diffState.GutterMarks[0].Icon != editor.GutterWarning {
		t.Fatalf("expected warning gutter mark, got %+v", ctrl.diffState.GutterMarks)
	}
}

func TestTruncationTotalCountsUseFullCounters(t *testing.T) {
	ui.TakeTurn(t)

	ctrl := newController(Deps{Compare: jsoncompare.NewService()})
	defer ctrl.cleanup()

	const n = 2150
	leftItems := make([]string, n)
	rightItems := make([]string, n)
	for i := range leftItems {
		leftItems[i] = fmt.Sprintf("%d", i)
		rightItems[i] = fmt.Sprintf("%d", i+100000)
	}
	ctrl.setLeftText("["+strings.Join(leftItems, ",")+"]", "")
	ctrl.setRightText("["+strings.Join(rightItems, ",")+"]", "")
	ctrl.compare(false)

	if ctrl.statusBadgeSig.Peek() != fmt.Sprintf("%d 处差异", n) {
		t.Fatalf("expected full un-truncated total badge %d, got %q", n, ctrl.statusBadgeSig.Peek())
	}
	if !strings.Contains(ctrl.footerInfoSig.Peek(), fmt.Sprintf("共 %d 处差异", n)) {
		t.Fatalf("expected full un-truncated footer count %d, got %q", n, ctrl.footerInfoSig.Peek())
	}
}

func TestFileDropLoadsOneOrTwoFiles(t *testing.T) {
	ui.TakeTurn(t)

	dir := t.TempDir()
	f1 := filepath.Join(dir, "left.json")
	f2 := filepath.Join(dir, "right.json")
	if err := os.WriteFile(f1, []byte(`{"a":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte(`{"a":2}`), 0o644); err != nil {
		t.Fatal(err)
	}

	ctrl := newController(Deps{Compare: jsoncompare.NewService()})
	defer ctrl.cleanup()

	ctrl.handleFileDrop([]string{f1, f2})
	if ctrl.leftText() != `{"a":1}` || ctrl.rightText() != `{"a":2}` {
		t.Fatalf("expected two dropped files loaded into left and right, got %q / %q", ctrl.leftText(), ctrl.rightText())
	}
}

func TestHeadlessRenderAndInteractions(t *testing.T) {
	ui.TakeTurn(t)

	var copied string
	ctrl := newController(Deps{
		Compare: jsoncompare.NewService(),
		CopyText: func(s string) bool {
			copied = s
			return true
		},
	})
	defer ctrl.cleanup()

	tt := ui.NewTester(ctrl.render, 1240, 820)
	defer tt.Close()
	tt.Frame()

	for _, want := range []string{"JSON 对比与格式化", "格式化两侧", "复制 Patch", "忽略数组顺序", "左侧 JSON", "右侧 JSON", "语义差异"} {
		if !tt.HasText(want) {
			t.Fatalf("expected rendered text %q; got %q", want, tt.Texts())
		}
	}

	// Toggle unified diff layout via segmented control
	if err := tt.Click("统一 Diff"); err != nil {
		t.Fatalf("failed to click unified layout: %v", err)
	}
	tt.Frame()
	if ctrl.diffState.Layout != editor.DiffUnified {
		t.Fatalf("expected DiffUnified layout after click, got %v", ctrl.diffState.Layout)
	}

	// Switch back to split diff
	if err := tt.Click("分栏 Diff"); err != nil {
		t.Fatalf("failed to click split layout: %v", err)
	}
	tt.Frame()
	if ctrl.diffState.Layout != editor.DiffSplit {
		t.Fatalf("expected DiffSplit layout after click, got %v", ctrl.diffState.Layout)
	}

	// Copy RFC 6902 Patch
	if err := tt.Click("复制 Patch"); err != nil {
		t.Fatalf("failed to click copy patch: %v", err)
	}
	tt.Frame()
	if !strings.Contains(copied, `"op"`) || !strings.Contains(copied, `"path"`) {
		t.Fatalf("expected RFC 6902 JSON Patch copied, got %q", copied)
	}

	// Copy diff summary
	if err := tt.Click("复制差异摘要"); err != nil {
		t.Fatalf("failed to click copy summary: %v", err)
	}
	tt.Frame()
	if !strings.Contains(copied, "发现") {
		t.Fatalf("expected copied summary, got %q", copied)
	}

	// Select a semantic diff row and verify DiffView jumps/highlights its line
	rows := ctrl.diffRowsSig.Peek()
	if len(rows) == 0 {
		t.Fatal("expected sample diff rows")
	}
	ctrl.selectedRowSig.Set(rows[0].Key)
	tt.Frame()
	if _, ok := ctrl.diffState.SelectedLines(); !ok {
		t.Fatal("expected selecting a semantic diff row to highlight target line in DiffView")
	}

	// Ctrl+Enter shortcut triggers compare
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()

	// Clear & restore sample
	if err := tt.Click("清空"); err != nil {
		t.Fatalf("failed to click clear: %v", err)
	}
	tt.Frame()
	if ctrl.leftText() != "" || ctrl.rightText() != "" {
		t.Fatal("expected clear button to empty both editors")
	}

	if err := tt.Click("示例"); err != nil {
		t.Fatalf("failed to click sample: %v", err)
	}
	tt.Frame()
	if ctrl.leftText() == "" || len(ctrl.diffRowsSig.Peek()) == 0 {
		t.Fatal("expected sample button to restore sample JSON and diff rows")
	}

	// Live edit directly on buffer triggers live error banner & gutter marks, then clears when fixed
	ctrl.oldBuf.Edit(editor.Edit{Start: 0, End: 0, Text: "\n\n{"})
	tt.Frame()
	if ctrl.errorBannerSig.Peek() == "" || len(ctrl.diffState.GutterMarks) == 0 {
		t.Fatalf("expected live syntax error banner and gutter marks on invalid buffer edit, banner=%q marks=%+v", ctrl.errorBannerSig.Peek(), ctrl.diffState.GutterMarks)
	}
	if !ctrl.oldBuf.Undo() {
		t.Fatal("expected live edit undo to succeed")
	}
	tt.Frame()
	if ctrl.errorBannerSig.Peek() != "" {
		t.Fatalf("expected error banner cleared after undo, got %q", ctrl.errorBannerSig.Peek())
	}

	// Filter & sort semantic diffs table
	ctrl.kindFilterSig.Set("added")
	tt.Frame()
	ctrl.pathQuerySig.Set("window")
	tt.Frame()
	ctrl.sortOrderSig.Set(ui.SortOrder{Column: "path", Descending: true})
	tt.Frame()
	ctrl.kindFilterSig.Set("all")
	ctrl.pathQuerySig.Set("")
	tt.Frame()

	// Dark theme toggle check
	tt.SetDark(true)
	tt.Frame()

	assertCleanTester(t, tt)
}
